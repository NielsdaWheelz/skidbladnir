// Package quota reads provider usage and redeems a selected Codex grant on its configured local daemon.
package quota

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"golang.org/x/sync/singleflight"
)

const (
	readTimeout          = 5 * time.Second
	claudeFailureBackoff = 5 * time.Minute
)

type BindingState string

const (
	BindingVerified     BindingState = "verified"
	BindingSignedOut    BindingState = "signed_out"
	BindingChanged      BindingState = "changed"
	BindingInconclusive BindingState = "inconclusive"
)

func ProfileScope(profile agentruntime.Profile) (string, error) {
	scope, err := agentruntime.AccountScope(profile)
	if profile.Provider == agentruntime.ProviderClaude && profile.ClaudeConfigDir == "" && errors.Is(err, os.ErrNotExist) {
		// The default global Claude login is outside the Claude directory.
		return agentruntime.ConfiguredAccountScope(profile), nil
	}
	return scope, err
}

// Usage carries the observation for one configured provider profile.
type Usage struct {
	Profile      agentruntime.Profile
	Scope        string
	Report       *api.QuotaReport
	Antigravity  agynative.HomeUsage
	Claude       ClaudeSample
	BindingState BindingState
	BindingAt    time.Time
	Principal    string
}

type Observation struct {
	Profiles         []Usage
	SettingsRevision uint64
}

// Observer owns the gateway's quota reads and any native work they start.
type Observer struct {
	manager *sessions.Manager
	logger  *slog.Logger
	ctx     context.Context
	cancel  context.CancelFunc

	mu      sync.Mutex
	pending sync.WaitGroup
	next    map[string]time.Time // zero means an attempt is running
	detail  singleflight.Group
}

func NewObserver(parent context.Context, manager *sessions.Manager, logger *slog.Logger) *Observer {
	ctx, cancel := context.WithCancel(parent)
	return &Observer{manager: manager, logger: logger, ctx: ctx, cancel: cancel, next: make(map[string]time.Time)}
}

func (observer *Observer) Close() {
	observer.mu.Lock()
	observer.cancel()
	observer.mu.Unlock()
	observer.pending.Wait()
}

func (observer *Observer) Observe(parent context.Context) (Observation, error) {
	return observer.observe(parent, "")
}

func (observer *Observer) Detail(ctx context.Context, key agentruntime.ProfileKey) (Observation, error) {
	return observer.observe(ctx, key)
}

func (observer *Observer) observe(parent context.Context, key agentruntime.ProfileKey) (Observation, error) {
	ctx, cancel := context.WithTimeout(parent, readTimeout)
	defer cancel()
	revision := observer.manager.SettingsRevision()
	observed := Observation{SettingsRevision: revision}
	for _, profile := range observer.manager.Profiles() {
		if (key == "" || key == profile.Key) && profile.Provider != "" {
			scope, err := ProfileScope(profile)
			usage := Usage{Profile: profile, Scope: scope, BindingState: BindingInconclusive, BindingAt: time.Now().UTC()}
			if errors.Is(err, os.ErrNotExist) {
				usage.BindingState = BindingChanged
			}
			observed.Profiles = append(observed.Profiles, usage)
		}
	}
	var pending sync.WaitGroup
	for index := range observed.Profiles {
		usage := &observed.Profiles[index]
		if usage.Profile.Provider != agentruntime.ProviderCodex || usage.Scope == "" {
			continue
		}
		pending.Go(func() {
			if key == "" {
				usage.applyCodex(observeCodex(ctx, usage.Profile, false))
				return
			}
			flight := observer.detail.DoChan(strconv.FormatUint(revision, 10)+"/"+usage.Scope, func() (any, error) {
				ctx, cancel := context.WithTimeout(observer.ctx, readTimeout)
				defer cancel()
				return observeCodex(ctx, usage.Profile, true), nil
			})
			select {
			case result := <-flight:
				usage.applyCodex(result.Val.(codexObservation))
			case <-ctx.Done():
				usage.BindingAt = time.Now().UTC()
			}
		})
	}
	// Date each local cache read without waiting for the concurrent Codex reads.
	observer.mu.Lock()
	for index := range observed.Profiles {
		usage := &observed.Profiles[index]
		if usage.Profile.Provider == agentruntime.ProviderAntigravity && usage.Scope != "" {
			sample, err := agynative.Usage(usage.Profile.Home)
			if err == nil && sample.Reading.Valid() {
				if sample.Login != "" {
					usage.Principal = fmt.Sprintf("%x", sha256.Sum256([]byte("antigravity-account\x00"+strings.ToLower(sample.Login))))
				}
				usage.BindingAt = sample.Reading.SnapshotAt
				if usage.Principal != "" && strings.EqualFold(sample.Login, usage.Profile.AccountEmail) {
					usage.Antigravity, usage.BindingState = sample, BindingVerified
				} else if sample.Login == "" {
					usage.BindingState = BindingSignedOut
				} else {
					usage.BindingState = BindingChanged
				}
			}
		}
		if usage.Profile.Provider == agentruntime.ProviderClaude && usage.Scope != "" {
			usage.Claude = ReadClaudeProfile(usage.Profile)
			usage.BindingAt = time.Now().UTC()
			usage.Principal = usage.Claude.Reading.Account
			switch usage.Claude.ReadState {
			case "ok":
				usage.BindingState = BindingVerified
			case "no_login":
				usage.BindingState = BindingSignedOut
			}
		}
	}
	observer.mu.Unlock()
	pending.Wait()
	for index := range observed.Profiles {
		usage := &observed.Profiles[index]
		scope, err := ProfileScope(usage.Profile)
		if scope != usage.Scope {
			state := BindingInconclusive
			if scope != "" || errors.Is(err, os.ErrNotExist) {
				state = BindingChanged
			}
			*usage = Usage{Profile: usage.Profile, Scope: scope, BindingState: state, BindingAt: time.Now().UTC()}
		}
	}
	if observer.manager.SettingsRevision() != revision {
		return Observation{}, errors.New("quota configuration changed")
	}
	observer.demand(observed, revision)
	return observed, nil
}

func (usage *Usage) applyCodex(sample codexObservation) {
	usage.Report, usage.BindingState, usage.BindingAt, usage.Principal = sample.report, sample.state, sample.bindingAt, sample.principal
}

func (observer *Observer) demand(observed Observation, revision uint64) {
	configs := make(map[string]string)
	ambiguous := make(map[string]bool)
	for _, profile := range observer.manager.Profiles() {
		if profile.Provider == agentruntime.ProviderClaude {
			if previous, seen := configs[profile.Home]; seen && previous != profile.ClaudeConfigDir {
				ambiguous[profile.Home] = true
			}
			configs[profile.Home] = profile.ClaudeConfigDir
		}
	}
	fresh := make(map[string]bool)
	byAccount := make(map[string][]Usage)
	now := time.Now()
	for _, usage := range observed.Profiles {
		account := usage.Claude.Reading.Account
		if account == "" {
			continue
		}
		if usage.Claude.freshAt(now) {
			fresh[account] = true
		}
		if !ambiguous[usage.Profile.Home] {
			byAccount[account] = append(byAccount[account], usage)
		}
	}
	observer.mu.Lock()
	defer observer.mu.Unlock()
	if observer.ctx.Err() != nil {
		return
	}
	for account, candidates := range byAccount {
		next, seen := observer.next[account]
		if fresh[account] || seen && (next.IsZero() || now.Before(next)) {
			continue
		}
		observer.next[account] = time.Time{}
		observer.pending.Go(func() { observer.refresh(account, candidates, revision) })
	}
}

func (observer *Observer) refresh(account string, candidates []Usage, revision uint64) {
	var next time.Time
	defer func() {
		observer.mu.Lock()
		defer observer.mu.Unlock()
		if next.IsZero() {
			delete(observer.next, account)
		} else {
			observer.next[account] = next
		}
	}()
	current := func() bool {
		return observer.ctx.Err() == nil && observer.manager.SettingsRevision() == revision
	}
	authFailed := false
	for _, usage := range candidates {
		if !current() {
			return
		}
		started, fresh, err := refreshClaude(observer.ctx, usage.Profile, usage.Claude, current)
		if err != nil && observer.ctx.Err() == nil {
			observer.logger.Warn("Quota.ClaudeRefreshFailed", "reason", err.Error())
		}
		if started.IsZero() {
			if fresh {
				return // a matching native write made this account fresh during preflight
			}
			authFailed = authFailed || errors.Is(err, errClaudeAuth)
			continue
		}
		if err != nil || !current() {
			next = time.Now().Add(claudeFailureBackoff)
			return
		}
		next = started.Add(claudeFreshFor)
		// The ordinary snapshot reads the current login and publishes its cache.
		return
	}
	if authFailed {
		next = time.Now().Add(claudeFailureBackoff)
	}
}
