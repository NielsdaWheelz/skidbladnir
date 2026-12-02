// Package quota reads provider usage and redeems a selected Codex grant on its configured local daemon.
package quota

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/claudeusage"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

const (
	readTimeout          = 5 * time.Second
	claudeFailureBackoff = 5 * time.Minute
)

// Usage carries the observation for one configured provider profile.
type Usage struct {
	Profile        agentruntime.Profile
	Report         *api.QuotaReport
	CodexSignedOut bool
	Claude         ClaudeSample
}

type Observation struct {
	ObservedAt         time.Time
	Profiles           []Usage
	ClaudeAccounts     []api.ClaudeUsage
	HistoryUnavailable bool
}

// Observer owns the gateway's quota reads and any native work they start.
type Observer struct {
	manager  *sessions.Manager
	stateDir string
	logger   *slog.Logger
	ctx      context.Context
	cancel   context.CancelFunc

	mu      sync.Mutex
	pending sync.WaitGroup
	next    map[string]time.Time // zero means an attempt is running
}

func NewObserver(parent context.Context, manager *sessions.Manager, stateDir string, logger *slog.Logger) *Observer {
	ctx, cancel := context.WithCancel(parent)
	return &Observer{manager: manager, stateDir: stateDir, logger: logger, ctx: ctx, cancel: cancel, next: make(map[string]time.Time)}
}

func (observer *Observer) Close() {
	observer.mu.Lock()
	observer.cancel()
	observer.mu.Unlock()
	observer.pending.Wait()
}

// Observe reads Codex profiles concurrently. Passive reads do no native work and
// also publish retained accounts with no bound profile.
func (observer *Observer) Observe(parent context.Context, passive bool) (Observation, error) {
	return observer.observe(parent, passive, "")
}

func (observer *Observer) Detail(ctx context.Context, key agentruntime.ProfileKey) (Observation, error) {
	return observer.observe(ctx, false, key)
}

func (observer *Observer) observe(parent context.Context, passive bool, key agentruntime.ProfileKey) (Observation, error) {
	ctx, cancel := context.WithTimeout(parent, readTimeout)
	defer cancel()
	revision := observer.manager.SettingsRevision()
	observed := Observation{Profiles: []Usage{}, ClaudeAccounts: []api.ClaudeUsage{}}
	for _, profile := range observer.manager.Profiles() {
		if key != "" && key != profile.Key {
			continue
		}
		if profile.Provider == agentruntime.ProviderClaude || !passive && profile.Provider == agentruntime.ProviderCodex {
			observed.Profiles = append(observed.Profiles, Usage{Profile: profile})
		}
	}
	var pending sync.WaitGroup
	for index := range observed.Profiles {
		usage := &observed.Profiles[index]
		if usage.Profile.Provider == agentruntime.ProviderCodex {
			pending.Go(func() {
				connection := openCodex(ctx, usage.Profile)
				if connection != nil {
					defer connection.CloseNow()
					usage.Report, usage.CodexSignedOut = readCodex(ctx, connection, key != "")
				}
			})
		}
	}
	pending.Wait()
	// Date Claude bindings when they are read. A full read waiting on Codex
	// must not give an earlier login a later timestamp than a passive sign-out.
	observer.mu.Lock()
	for index := range observed.Profiles {
		usage := &observed.Profiles[index]
		if usage.Profile.Provider == agentruntime.ProviderClaude {
			usage.Claude = ReadClaudeProfile(usage.Profile)
		}
	}
	observed.ObservedAt = time.Now().UTC()
	observer.mu.Unlock()
	positions := make(map[string]int)
	for index := range observed.Profiles {
		usage := &observed.Profiles[index]
		if reading := usage.Claude.Reading; reading.Account != "" {
			if position, ok := positions[reading.Account]; ok {
				observed.ClaudeAccounts[position].Merge(reading)
			} else {
				positions[reading.Account] = len(observed.ClaudeAccounts)
				observed.ClaudeAccounts = append(observed.ClaudeAccounts, reading)
			}
		}
		// only a wall-clock step dates a report after the sample; clients refuse the whole host for one.
		if report := usage.Report; report != nil && report.ReportedAt.After(observed.ObservedAt) {
			usage.Report = nil
		}
	}
	for index, reading := range observed.ClaudeAccounts {
		saved, err := claudeusage.Remember(ctx, observer.stateDir, reading)
		observed.HistoryUnavailable = observed.HistoryUnavailable || err != nil
		observed.ClaudeAccounts[index] = saved
	}
	if passive {
		represented := make(map[string]bool, len(positions))
		for account := range positions {
			represented[account] = true
		}
		other, err := claudeusage.Others(observer.stateDir, represented)
		observed.HistoryUnavailable = observed.HistoryUnavailable || err != nil
		observed.ClaudeAccounts = append(observed.ClaudeAccounts, other...)
	}
	if observer.manager.SettingsRevision() != revision {
		return Observation{}, errors.New("quota configuration changed")
	}
	if !passive {
		observer.demand(observed, revision)
	}
	return observed, nil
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
