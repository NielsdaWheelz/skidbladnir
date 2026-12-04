//go:build darwin && cgo

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/macnotifications"
)

// app is the notification app's state. Only loop touches its fields, except
// hints and hinted, which the event stream signals.
type app struct {
	configPath, skidPath string
	client               *fleetclient.Client // nil: setup required
	alerted              map[string]int64    // slot -> episode audibly posted by this process
	authorizationFailed  bool
	hints                chan struct{} // cap 1
	hinted               atomic.Uint64 // bumped by the stream on every event
}

// run is the notification app. Its caller stays on the original main thread,
// which AppKit owns until the app quits or ctx ends.
func run(ctx context.Context, configPath, skidPath string) error {
	if !filepath.IsAbs(configPath) || !filepath.IsAbs(skidPath) {
		return errors.New("notification app paths must be absolute")
	}
	return macnotifications.Own(configPath, func(name string) error {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		app := &app{configPath: configPath, skidPath: skidPath, alerted: make(map[string]int64), hints: make(chan struct{}, 1)}
		var workers sync.WaitGroup
		workers.Go(func() { app.loop(ctx, cancel) })
		stop := context.AfterFunc(ctx, nativeStop)
		err := nativeLoop(name)
		stop()
		cancel()
		bridge.close()
		workers.Wait()
		return err
	})
}

// loop is the app's single owner: it syncs after every hint and native event,
// one sync at a time, and owns the event stream and click launches.
func (app *app) loop(ctx context.Context, quit context.CancelFunc) {
	var workers sync.WaitGroup
	defer workers.Wait()
	pendingClicks := make(map[attention.Handled]bool)
	finishedClick := make(chan attention.Handled)
	stopStream := func() {}
	open := func() {
		stopStream()
		app.client, _ = fleetclient.Open(app.configPath)
		if app.client == nil {
			return
		}
		streamCtx, cancel := context.WithCancel(ctx)
		stopStream = cancel
		client := app.client
		workers.Go(func() { app.stream(streamCtx, client) })
	}
	for {
		due := false
		select {
		case <-ctx.Done():
			return
		case click := <-finishedClick:
			delete(pendingClicks, click)
		case <-app.hints:
			due = true
		case <-bridge.wake:
			for _, event := range bridge.drain() {
				switch event.Kind {
				case "permission":
					var result struct {
						ErrorDomain string `json:"errorDomain"`
						ErrorCode   int    `json:"errorCode"`
					}
					app.authorizationFailed = json.Unmarshal(event.Value, &result) != nil || result.ErrorDomain != ""
					if app.authorizationFailed {
						fmt.Fprintf(os.Stderr, "notification authorization failed: %s (%d)\n", result.ErrorDomain, result.ErrorCode)
					}
				case "ready", "wake", "setup":
					open()
				case "dismiss", "click":
					click := attention.Handled{Slot: event.Slot, Episode: event.Episode}
					// A consumed notice never beeps twice, even if the window failed.
					app.alerted[event.Slot] = max(app.alerted[event.Slot], event.Episode)
					client := app.client
					if event.Kind == "dismiss" {
						acknowledge(ctx, client, click)
					} else if !pendingClicks[click] {
						pendingClicks[click] = true
						workers.Go(func() {
							result := app.openSession(ctx, event.Ref)
							if result.outcome == "opened" || result.outcome == "unfocused" {
								acknowledge(ctx, client, click)
							}
							if ctx.Err() == nil && result.message != "" {
								app.explain(ctx, result.message, result.command)
							}
							select {
							case finishedClick <- click:
							case <-ctx.Done():
							}
						})
					}
				case "quit":
					quit()
				default:
					panic("unsupported native notification callback")
				}
				due = true
			}
		}
		if due {
			app.sync(ctx)
		}
	}
}

// sync reconciles the notification center with one hub state read and
// refreshes the setup window's health line. It inspects the notification
// center before reading the hub: a notice dismissed during the read is then
// still a same-episode copy, never an absent one that would post again.
func (app *app) sync(ctx context.Context) {
	var delivered []notice
	inspectErr := bridge.call(ctx, "inspect", struct{}{}, &delivered)
	var permission struct {
		Allowed      bool `json:"allowed"`
		Undetermined bool `json:"undetermined"`
	}
	permissionErr := bridge.call(ctx, "permission", struct{}{}, &permission)
	var state attention.State
	var fetchErr error
	if app.client != nil {
		hinted := app.hinted.Load()
		state, fetchErr = app.client.NotificationState(ctx)
		if fetchErr == nil && app.hinted.Load() != hinted {
			return // overtaken by a hint, whose pending token syncs again
		}
	}
	if app.client != nil && fetchErr == nil && inspectErr == nil && permissionErr == nil {
		for _, effect := range reconcile(state, delivered, app.alerted, permission.Allowed) {
			if effect.cancel {
				if bridge.call(ctx, "cancel", struct {
					Slot string `json:"slot"`
				}{effect.notice.Slot}, nil) == nil {
					delete(app.alerted, effect.notice.Slot)
				}
				continue
			}
			if bridge.call(ctx, "post", struct {
				notice
				Silent bool `json:"silent"`
			}{effect.notice, !effect.audible}, nil) == nil && effect.audible {
				app.alerted[effect.notice.Slot] = effect.notice.Episode
			}
		}
	}
	if permissionErr == nil && permission.Allowed {
		app.authorizationFailed = false
	}
	health := "allow notifications for needs input."
	switch {
	case permissionErr != nil || app.authorizationFailed:
		health = "notification delivery unavailable."
	case permission.Undetermined: // the allow button is the next step
	case !permission.Allowed:
		health = "notifications are blocked in system settings."
	case app.client == nil:
		health = "notification setup required."
	case fetchErr != nil || inspectErr != nil:
		health = "notification delivery unavailable."
	}
	_ = bridge.call(ctx, "health", struct {
		Text string `json:"text"`
	}{health}, nil)
}

// stream holds the hub's notification event stream open, so a changed state
// syncs within one round trip. It reconnects after 1 s, doubling to 30 s and
// resetting after a stream that lasted 30 s, and stops with ctx.
func (app *app) stream(ctx context.Context, client *fleetclient.Client) {
	const maximumDelay = 30 * time.Second
	backoff := time.Second
	for {
		started := time.Now()
		_ = client.NotificationEvents(ctx, func() {
			app.hinted.Add(1)
			select {
			case app.hints <- struct{}{}:
			default:
			}
		})
		if time.Since(started) >= maximumDelay {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, maximumDelay)
	}
}

func acknowledge(ctx context.Context, client *fleetclient.Client, click attention.Handled) {
	if client != nil && client.NotificationHandled(ctx, click) != nil {
		fmt.Fprintln(os.Stderr, "notification acknowledgement unavailable")
	}
}
