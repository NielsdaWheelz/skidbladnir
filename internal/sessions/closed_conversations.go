package sessions

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

var ErrConversationCursor = errors.New("this saved-list cursor belongs to a different read; start again")

// The keyset uses the public thread after native/app identity resolution. A caller
// continuing a read never reuses its position under a different account or ordering.
func (manager *Manager) historyPage(ctx context.Context, profile agentruntime.Profile, in api.AgentConversationsRequest, native NativeSavedReader) (api.AgentConversationPage, error) {
	var empty api.AgentConversationPage
	account := profile
	if profile.AuthHome != "" {
		account.Home = profile.AuthHome
	}
	scope, err := retainedAccountScope(account)
	if err != nil {
		return empty, ErrRetainedUnavailable
	}
	// Shelf determines whether activity or settlement time orders the rows.
	binding, err := json.Marshal([]any{"saved-history-v2", manager.recovery.machine.String(), in.Profile, scope, in.CWD, in.Query, in.Shelf, in.View, in.ClosedOnly})
	if err != nil {
		return empty, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(binding))
	var after time.Time
	var afterThread string
	args := []string{"--history", "--cwd", in.CWD, "--query=" + in.Query, "--shelf", in.Shelf}
	if in.Cursor != "" {
		data, err := base64.RawURLEncoding.DecodeString(in.Cursor)
		var key []string
		if err != nil || json.Unmarshal(data, &key) != nil || len(key) != 3 || key[0] != digest || !api.ValidUUID(key[2]) {
			return empty, ErrConversationCursor
		}
		after, err = time.Parse(time.RFC3339Nano, key[1])
		if err != nil {
			return empty, ErrConversationCursor
		}
		afterThread = key[2]
		args = append(args, "--after-activity", key[1], "--after-thread", afterThread)
	}
	var page api.AgentConversationPage
	var live []string
	if !in.ClosedOnly {
		page, err = manager.retainedPage(ctx, profile, in.CWD, "", scope, args)
	} else if profile.Provider == agentruntime.ProviderCodex {
		page, err = manager.closedCodexPage(ctx, profile, scope, in.CWD, args)
	} else {
		live, err = manager.liveAccountThreads(ctx, profile.Provider, scope)
		if err != nil {
			return empty, ErrRetainedUnavailable
		}
		args = append(args, "--closed-only")
		for _, thread := range live {
			args = append(args, "--live-thread", thread)
		}
		page, err = manager.retainedPage(ctx, profile, in.CWD, "", scope, args)
	}
	if err != nil {
		return empty, err
	}
	page, err = includeNativeSaved(ctx, profile, in, after, afterThread, page, native)
	if err != nil {
		return empty, err
	}
	for i := range page.Conversations {
		row := &page.Conversations[i]
		at, err := time.Parse(time.RFC3339Nano, row.CatalogTimestamp(in.Shelf))
		thread := row.Conversation.Thread
		if err != nil || !after.IsZero() && (at.After(after) || at.Equal(after) && thread <= afterThread) || slices.Contains(live, thread) {
			return empty, ErrRetainedUnavailable
		}
		if row.Group == nil {
			row.Group = manager.savedConversationGroup(row.Conversation)
		}
		after, afterThread = at, thread
	}
	if page.Truncated {
		if len(page.Conversations) != 60 {
			return empty, ErrRetainedUnavailable
		}
		data, err := json.Marshal([]string{digest, page.Conversations[len(page.Conversations)-1].CatalogTimestamp(in.Shelf), afterThread})
		if err != nil {
			return empty, err
		}
		page.NextCursor = base64.RawURLEncoding.EncodeToString(data)
	}
	if in.ClosedOnly && profile.Provider != agentruntime.ProviderCodex {
		current, err := manager.liveAccountThreads(ctx, profile.Provider, scope)
		if err != nil || !slices.Equal(current, live) {
			return empty, ErrRetainedUnavailable
		}
	}
	return page, nil
}

// Direct managed sessions get their group from the bound launch settings,
// even after the writer exits. A tmux session's group could change independently.
func (manager *Manager) savedConversationGroup(c api.AgentConversation) *string {
	held, err := manager.readWriter(c)
	if err != nil || held.Target == nil || held.Target.ConversationID != c.Thread {
		return nil
	}
	birth, err := manager.readBirth(held.birthID())
	if err != nil || birth.Settings == nil || !birth.matchesConversation(c) {
		return nil
	}
	if _, err := group.Parse(birth.Settings.Group); err != nil {
		return nil
	}
	return &birth.Settings.Group
}

// Read every pane under the verified host lifetime. An unreadable holder of this
// account makes the page unavailable. Neither a title nor a writer receipt proves
// that the current foreground has the conversation open.
func (manager *Manager) liveAccountThreads(ctx context.Context, provider agentruntime.Provider, account string) ([]string, error) {
	if provider == agentruntime.ProviderAntigravity {
		writers, err := manager.savedWriters()
		if err != nil {
			return nil, err
		}
		boot, err := processinfo.BootIdentity()
		if err != nil {
			return nil, err
		}
		var live []string
		for _, writer := range writers {
			if writer.Conversation.MatchesAccount(provider.String(), account) && !manager.previousWriterExited(writer, boot) {
				live = append(live, writer.Conversation.Thread)
			}
		}
		slices.Sort(live)
		return live, nil
	}
	server, panes, err := manager.writerPanes(ctx)
	if err != nil {
		return nil, err
	}
	threads := make(map[string]bool)
	seen := make(map[string]bool)
	for _, pane := range panes {
		if seen[pane.PaneID] {
			continue
		}
		seen[pane.PaneID] = true
		pid := processinfo.PID(pane.PID)
		foreground, agent, env, err := paneWriter(pid)
		if err != nil {
			return nil, err
		}
		if foreground == nil || agent.Provider != provider {
			continue
		}
		scope, err := agentruntime.ObservedAccountScope(provider, env)
		if err != nil {
			return nil, err
		}
		if scope != account {
			continue
		}
		var thread string
		if socket := agent.WorkerSocket; socket != "" {
			if _, err := managedworker.SocketKey(filepath.Dir(manager.recovery.path), socket); err != nil {
				return nil, err
			}
			if err := managedworker.CheckSessionProtocol(ctx, socket); err != nil {
				return nil, err
			}
			thread, err = liveWorkerThread(ctx, socket)
			if err != nil {
				return nil, err
			}
		} else {
			thread = agentruntime.NativeProcessThread(ctx, provider, env, foreground.PID)
		}
		after, err := processinfo.ObserveForeground(pid)
		if !api.ValidAgentThread(thread) || err != nil || after != *foreground {
			return nil, ErrRetainedUnavailable
		}
		threads[thread] = true
	}
	after, err := manager.tmux.ReadPaneProcesses(ctx, server)
	if err != nil || !slices.Equal(after, panes) {
		return nil, ErrRetainedUnavailable
	}
	return slices.Sorted(maps.Keys(threads)), nil
}
