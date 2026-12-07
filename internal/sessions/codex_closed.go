package sessions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

type codexOccupancy struct {
	native            codexLocks
	public, uncertain map[string]bool // held and unresolved public ids
}

// Aggregate both identity namespaces before classifying a candidate. A proven
// holder is enough to exclude it, even if another claim is unresolved.
func (s codexOccupancy) status(public, native string) string {
	if s.native.held[native] || s.public[public] {
		return "held"
	}
	if !s.native.complete || s.native.unknown[native] || s.uncertain[public] {
		return "unknown"
	}
	return "free"
}

func (m *Manager) codexOccupancy(ctx context.Context, home, scope string) codexOccupancy {
	state := codexOccupancy{native: probeCodexLocks(ctx, home), public: make(map[string]bool), uncertain: make(map[string]bool)}
	if !state.native.complete || !m.codexWriterCoverage(ctx, home) {
		state.native.complete = false
		return state
	}
	writers, err := m.savedWriters()
	if err != nil {
		state.native.complete = false
		return state
	}
	boot, err := processinfo.BootIdentity()
	if err != nil {
		state.native.complete = false
		return state
	}
	for _, w := range writers {
		if !w.Conversation.MatchesAccount("Codex", scope) || m.previousWriterExited(w, boot) {
			continue
		}
		id := w.Conversation.Thread
		if w.NativeGeneration != "" && w.NativeThread != "" && state.native.held[w.NativeThread] {
			state.public[id] = true
		} else if w.Socket != "" && w.PID > 0 && w.Target != nil && w.Target.ConversationID == id {
			if live, e := m.detachedWriter(ctx, w, w.LaunchID); e == nil && live.Conversation == w.Conversation {
				state.public[id] = true
				continue
			}
			state.uncertain[id] = true
		} else {
			state.uncertain[id] = true
		}
	}
	paths, err := os.ReadDir(m.handoffDirectory())
	if errors.Is(err, os.ErrNotExist) {
		return state
	}
	if err != nil {
		state.native.complete = false
		return state
	}
	for _, entry := range paths {
		name := entry.Name()
		if !strings.HasPrefix(name, "conversation-") || !strings.HasSuffix(name, ".handoff") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(name, "conversation-"), ".handoff")
		h, e := m.threadHandoff(id)
		if e != nil {
			state.uncertain[id] = true
			continue
		}
		if h.Phase == "committed" || h.Phase == "failed" || h.Phase == "blocked" {
			continue
		}
		for _, visit := range []ConversationDescriptor{h.Source, h.Destination} {
			if visit.Provider == "Codex" && visit.Account == scope {
				state.uncertain[id] = true
				if api.ValidUUID(visit.Native) {
					state.native.unknown[visit.Native] = true
				}
			}
		}
	}
	return state
}

func addOccupancyReason(page *api.AgentConversationPage) {
	if !slices.Contains(page.PartialReasons, api.CatalogWriterStateUnknown) {
		page.PartialReasons = append(page.PartialReasons, api.CatalogWriterStateUnknown)
	}
}

// Only keep rows observed free in every snapshot used for this response.
func withholdOccupied(page *api.AgentConversationPage, native map[string]string, observation codexOccupancy) {
	page.Conversations = slices.DeleteFunc(page.Conversations, func(row api.AgentConversationRow) bool {
		public := row.Conversation.Thread
		return observation.status(public, native[public]) != "free"
	})
}

// The alias map stays on this host. A race after two catalog reads may still
// leave verifiable rows; without a proved ranking it cannot produce a cursor.
func (m *Manager) closedCodexPage(ctx context.Context, profile agentruntime.Profile, scope, cwd string, args []string) (api.AgentConversationPage, error) {
	ctx, cancel := context.WithTimeout(ctx, catalogReadTimeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	home := profile.AuthHome
	if home == "" {
		home = profile.Home
	}
	home, err := filepath.EvalSymlinks(home)
	if err != nil || agentruntime.ConfiguredAccountScope(agentruntime.Profile{Provider: agentruntime.ProviderCodex, Home: home}) != scope {
		return api.AgentConversationPage{}, ErrRetainedUnavailable
	}
	state := m.codexOccupancy(ctx, home, scope)
	readCtx := ctx
	var fallback api.AgentConversationPage
	var fallbackNative map[string]string
	for attempt := 0; ; attempt++ {
		cmd := slices.Clone(args)
		cmd = append(cmd, "--closed-only")
		for _, exclusions := range []struct {
			flag string
			ids  map[string]bool
		}{
			{"--live-native", state.native.held}, {"--live-native", state.native.unknown}, {"--live-thread", state.public}, {"--live-thread", state.uncertain},
		} {
			for id := range exclusions.ids {
				cmd = append(cmd, exclusions.flag, id)
			}
		}
		var effect struct {
			api.AgentConversationPage
			NativeThreads    map[string]string `json:"nativeThreads"`
			WriterCandidates map[string]string `json:"writerCandidates"`
		}
		if err := m.retainedCommand(readCtx, profile, "", scope, cmd, &effect); err != nil {
			// A retry that runs out of time cannot revoke the first authenticated
			// read. A provider, protocol or account failure still invalidates it.
			timedOut := errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errAccountCommandNotStarted) && readCtx.Err() == context.DeadlineExceeded
			if fallbackNative != nil && timedOut && ctx.Err() != context.Canceled {
				after := m.codexOccupancy(ctx, home, scope)
				withholdOccupied(&fallback, fallbackNative, after)
				if !slices.Contains(fallback.PartialReasons, api.CatalogReadIncomplete) {
					fallback.PartialReasons = append(fallback.PartialReasons, api.CatalogReadIncomplete)
				}
				account := profile
				if profile.AuthHome != "" {
					account.Home = profile.AuthHome
				}
				current, ok := m.Profile(profile.Key)
				if observed, e := retainedAccountScope(account); e == nil && observed == scope && ok && current == profile {
					return fallback, nil
				}
			}
			return api.AgentConversationPage{}, ErrRetainedUnavailable
		}
		page, err := validateRetainedPage(effect.AgentConversationPage, profile, cwd, "", scope)
		if err != nil || effect.WriterCandidates == nil || effect.NativeThreads == nil || len(effect.NativeThreads) != len(page.Conversations) {
			return api.AgentConversationPage{}, ErrRetainedUnavailable
		}
		for _, row := range page.Conversations {
			public := row.Conversation.Thread
			native := effect.NativeThreads[public]
			if !api.ValidUUID(native) || effect.WriterCandidates[public] != native || state.native.complete && state.status(public, native) != "free" {
				return api.AgentConversationPage{}, ErrRetainedUnavailable
			}
		}
		checkStart := time.Now()
		after := m.codexOccupancy(ctx, home, scope)
		recheckCost := time.Since(checkStart)
		stable := state.native.complete && after.native.complete
		unknown := false
		for public, native := range effect.WriterCandidates {
			if !api.ValidAgentThread(public) || !api.ValidUUID(native) {
				return api.AgentConversationPage{}, ErrRetainedUnavailable
			}
			before, now := state.status(public, native), after.status(public, native)
			if before != now {
				stable = false
			}
			if now == "unknown" {
				unknown = true
			}
		}
		if stable {
			if unknown {
				addOccupancyReason(&page)
			}
			return page, nil
		}
		// The ranking changed. These rows are still individually proved free,
		// but the old lookahead no longer licenses a continuation.
		withholdOccupied(&page, effect.NativeThreads, state)
		withholdOccupied(&page, effect.NativeThreads, after)
		addOccupancyReason(&page)
		page.Truncated, page.NextCursor = false, ""
		if attempt == 0 && (state.native.complete || after.native.complete) {
			// Reserve the observed cost of a final ownership check if the second
			// worker stalls. Even on a warm small account allow for scheduling.
			retryDeadline := deadline.Add(-max(recheckCost*2, 100*time.Millisecond))
			if time.Now().Before(retryDeadline) {
				fallback, fallbackNative = page, effect.NativeThreads
				var stop context.CancelFunc
				readCtx, stop = context.WithDeadline(ctx, retryDeadline)
				defer stop()
				state = after
				if !state.native.complete {
					state = m.codexOccupancy(readCtx, home, scope)
				}
				continue
			}
		}
		return page, nil
	}
}
