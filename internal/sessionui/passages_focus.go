package sessionui

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type reviewFocusTarget struct {
	target api.ReviewTarget
	epoch  string
}

func (p *passageView) displayedFocusTarget() reviewFocusTarget {
	page := &p.window
	target, conversation := page.Target, page.Conversation
	if !p.rootPainted || !api.ValidUUID(page.Epoch) || target == nil || conversation == nil ||
		!slices.Contains(page.Capabilities, api.ManagedSessionProtocol) ||
		page.Session != p.ref.SessionRef() || target.Session != page.Session || target.PaneID != p.ref.PaneID ||
		target.Foreground.Provider != "Codex" || conversation.Provider != "Codex" ||
		target.Account != conversation.Account || target.Thread != conversation.Thread {
		return reviewFocusTarget{}
	}
	return reviewFocusTarget{target: *target, epoch: page.Epoch}
}

type reviewFocusDisplay struct {
	reviewFocusTarget
	lifetime uint64
	event    uint64
	focused  bool
}

// desktopReviewFocus transfers the rendered scope and terminal observation to one
// sender. The lifetime changes even if a hidden root is quickly shown again.
type desktopReviewFocus struct {
	event   uint64 // UI thread only; zero until the terminal reports focus
	focused bool

	mu      sync.Mutex
	display reviewFocusDisplay
	changed chan struct{}
	done    chan struct{}
}

func startDesktopReviewFocus(ctx context.Context, client *fleetclient.Client) *desktopReviewFocus {
	r := &desktopReviewFocus{changed: make(chan struct{}, 1), done: make(chan struct{})}
	go r.send(context.WithoutCancel(ctx), client)
	return r
}

func (r *desktopReviewFocus) show(target reviewFocusTarget) {
	r.mu.Lock()
	next := r.display
	if next.reviewFocusTarget != target {
		next.lifetime++
		next.reviewFocusTarget = target
	}
	next.event, next.focused = r.event, r.focused
	changed := r.display != next
	r.display = next
	r.mu.Unlock()
	if changed {
		select {
		case r.changed <- struct{}{}:
		default:
		}
	}
}

func (r *desktopReviewFocus) close() {
	r.show(reviewFocusTarget{})
	close(r.changed)
	<-r.done
}

func (r *desktopReviewFocus) send(ctx context.Context, client *fleetclient.Client) {
	defer close(r.done)
	const heartbeat = 30 * time.Second // the worker leases a report for 150 seconds
	const retry = 5 * time.Second
	wake := time.NewTicker(retry)
	defer wake.Stop()

	post := func(ctx context.Context, report api.ReviewFocusReport) string {
		bounded, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		err := client.ReportReviewFocus(bounded, report)
		if err == nil {
			return ""
		}
		if failure, ok := err.(*fleetclient.Failure); ok {
			return failure.Code
		}
		return "unavailable"
	}

	closeReport := func(report api.ReviewFocusReport) api.ReviewFocusReport {
		if report.Focus != "closed" {
			report.Sequence++
			report.Focus = "closed"
		}
		return report
	}

	var sent api.ReviewFocusReport
	var closing []api.ReviewFocusReport
	tryCloses := func(ctx context.Context) {
		remaining := closing[:0]
		for _, report := range closing {
			switch post(ctx, report) {
			case "", "ReviewNotFound", "ReviewStale":
			default:
				remaining = append(remaining, report)
			}
		}
		closing = remaining
	}

	var lifetime, staleEvent, reportedEvent uint64
	var nextReport time.Time
	var unsupported, mayBeRegistered bool
	for {
		tick, exiting := false, false
		select {
		case _, open := <-r.changed:
			exiting = !open
		case <-wake.C:
			tick = true
		}

		r.mu.Lock()
		display := r.display
		r.mu.Unlock()
		replaced := display.lifetime != lifetime
		if exiting || replaced {
			if mayBeRegistered {
				closing = append(closing, closeReport(sent))
			}
			sent = api.ReviewFocusReport{}
			lifetime, staleEvent, reportedEvent = display.lifetime, 0, 0
			unsupported, mayBeRegistered = false, false
		}
		if exiting {
			shutdown, cancel := context.WithTimeout(ctx, 4*time.Second)
			for len(closing) != 0 && shutdown.Err() == nil {
				tryCloses(shutdown)
				if len(closing) != 0 {
					select {
					case <-shutdown.Done():
					case <-time.After(300 * time.Millisecond):
					}
				}
			}
			cancel()
			return
		}
		if (tick || replaced) && len(closing) != 0 {
			tryCloses(ctx)
			r.mu.Lock()
			changed := r.display != display
			r.mu.Unlock()
			if changed {
				continue
			}
		}
		if unsupported || display.epoch == "" || display.event == 0 {
			continue
		}

		if sent.Focus == "closed" {
			if time.Now().Before(nextReport) {
				continue
			}
			switch post(ctx, sent) {
			case "", "ReviewStale":
				sent, mayBeRegistered = api.ReviewFocusReport{}, false
				continue // re-read the display after the close reply
			case "ReviewNotFound":
				sent, mayBeRegistered, unsupported = api.ReviewFocusReport{}, false, true
				continue
			default:
				nextReport = time.Now().Add(retry)
				continue
			}
		}

		state := "blurred"
		if display.focused {
			state = "focused"
		}
		if sent.Viewer == "" {
			if !display.focused || display.event <= staleEvent {
				continue
			}
			sent = api.ReviewFocusReport{Target: display.target, Epoch: display.epoch, Viewer: newUUID(), Focus: state}
		} else if sent.Focus != state {
			sent.Sequence++
			sent.Focus = state
		} else if time.Now().Before(nextReport) {
			continue
		}

		code := post(ctx, sent)
		nextReport = time.Now().Add(retry)
		switch code {
		case "":
			mayBeRegistered = true
			nextReport = time.Now().Add(heartbeat)
		case "ReviewStale":
			// Expiry can follow suspension. A newer terminal focus-in
			// can start a fresh view once the previous id is closed.
			staleEvent = display.event
			if mayBeRegistered {
				if display.focused && display.event > reportedEvent {
					staleEvent = reportedEvent
				}
				sent = closeReport(sent)
			} else {
				sent = api.ReviewFocusReport{}
			}
		case "ReviewNotFound":
			// Older workers may return this after recording a heartbeat.
			unsupported = !mayBeRegistered
		default:
			mayBeRegistered = true // the acknowledgement can be lost after the write
		}
		reportedEvent = display.event
	}
}
