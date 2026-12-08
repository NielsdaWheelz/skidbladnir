package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

var ErrAppLifecycleUnknown = errors.New("conversation change unconfirmed")

var ErrAppLifecycleWriterLive = errors.New("close this session and wait for confirmed retirement first")

// SetAppHistoryWriterGuard binds indexed custody before the gateway serves requests.
func (m *Manager) SetAppHistoryWriterGuard(check func(context.Context, string) error) {
	m.appHistoryCustody = check
}

func (m *Manager) requireRetiredAppWriter(ctx context.Context, thread string) error {
	if m.appHistoryCustody == nil {
		return ErrRetainedUnavailable
	}
	return m.appHistoryCustody(ctx, thread)
}

func (m *Manager) lifecycleCatalog(ctx context.Context, target map[string]any, out any) error {
	data, err := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "lifecycle": target})
	if err != nil {
		return err
	}
	return m.readConversationCatalog(ctx, data, out)
}

// An app settlement can commit immediately before the retired worker's JSON
// ledger is updated. Its durable cancellation names the exact ledger and input.
type ArchiveInput struct{ Reason, Digest, Epoch, Root string }

func (m *Manager) ArchivedOrSettledInput(ctx context.Context, thread, socket, id string) (ArchiveInput, error) {
	var out ArchiveInput
	err := m.lifecycleCatalog(ctx, map[string]any{"thread": thread, "ledger": "managed-" + filepath.Base(socket) + ".json", "cancelled": id}, &out)
	return out, err
}

func (m *Manager) ReadAppLifecycle(ctx context.Context, thread string) (api.AppLifecycle, error) {
	var state api.AppLifecycle
	owner, err := m.describeConversation(ctx, thread, true)
	if err != nil {
		return state, err
	}
	err = m.lifecycleCatalog(ctx, map[string]any{"thread": thread, "owner": owner}, &state)
	return state, err
}

func (m *Manager) AppLifecycleAction(ctx context.Context, thread, id string, request *api.AppLifecycleChange, delegating map[string]bool) (api.AppLifecycleReceipt, error) {
	var out api.AppLifecycleReceipt
	if !api.ValidUUID(id) || !api.ValidUUID(thread) || request != nil && !request.Valid() {
		return out, ErrConversationActionInvalid
	}
	if request != nil {
		if err := m.acquire(ctx); err != nil {
			return out, err
		}
		defer m.release()
	}
	return m.appLifecycleAction(ctx, thread, id, request, delegating, nil)
}

// Mutations run under the host gate, including automatic settlement and the saved picker.
func (m *Manager) appLifecycleAction(ctx context.Context, thread, id string, request *api.AppLifecycleChange, delegating map[string]bool, auto *api.SettlementSnapshot) (api.AppLifecycleReceipt, error) {
	out, err := m.applyAppLifecycle(ctx, thread, id, request, delegating, auto)
	if err == nil && request != nil && request.Operation == "settle" && out.State == "applied" && out.Lifecycle != nil && out.Lifecycle.SettledAt != "" {
		owner, e := m.CurrentConversation(ctx, thread)
		if e == nil {
			var outcome map[string]any
			e = m.projectActionCommand(ctx, owner, "settled", map[string]string{"id": id, "settledAt": out.Lifecycle.SettledAt, "environment": m.recovery.machine.String()}, &outcome)
		}
		if e != nil {
			return out, errors.Join(ErrAppLifecycleUnknown, e)
		}
	}
	return out, err
}

func (m *Manager) applyAppLifecycle(ctx context.Context, thread, id string, request *api.AppLifecycleChange, delegating map[string]bool, auto *api.SettlementSnapshot) (api.AppLifecycleReceipt, error) {
	var out api.AppLifecycleReceipt
	query := map[string]any{"thread": thread, "id": id}
	if request != nil {
		query["match"] = request
	}
	if err := m.lifecycleCatalog(ctx, query, &out); err != nil {
		return out, err
	}
	if out.State == "conflict" {
		return api.AppLifecycleReceipt{}, ErrConversationActionConflict
	}
	if out.State == "pending" && out.TitleOutcome == "pending" {
		claim, err := m.titleCatalog(ctx, thread, id, map[string]any{})
		return claim.Receipt, err
	}
	if out.State != "missing" {
		if out.ID != id || out.Thread != thread || out.Lifecycle == nil {
			return api.AppLifecycleReceipt{}, ErrRetainedUnavailable
		}
		return out, nil
	}
	if request == nil {
		return api.AppLifecycleReceipt{}, os.ErrNotExist
	}
	retires := request.Operation == "archive" || request.Operation == "delete" || request.Operation == "settle"
	if retires {
		if err := m.requireRetiredAppWriter(ctx, thread); err != nil {
			return out, err
		}
	}
	owner, err := m.CurrentConversation(ctx, thread)
	if err != nil && request.Selection != nil && (request.Operation == "pin" || request.Operation == "archive") {
		// A native-only picker selection first acquires an app record. Nothing opens the journal for writing.
		s := request.Selection
		p, ok := m.Profile(agentruntime.ProfileKey(s.Profile))
		if !ok {
			return out, ErrRetainedUnavailable
		}
		page, e := m.readAgentConversations(ctx, p, s.CWD, "", thread)
		if e != nil || page.Truncated || len(page.Conversations) != 1 {
			return out, ErrRetainedUnavailable
		}
		row := page.Conversations[0]
		if row.CWD != s.CWD || row.Conversation.Account != s.Account || row.Lifecycle != nil || row.Archived || !m.dormantConversation(ctx, row.Conversation) {
			return out, errRetainedChanged
		}
		input, _ := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "adopt": row, "profile": s.Profile})
		err = m.readConversationCatalog(ctx, input, &owner)
		if err != nil {
			return out, err
		}
		owner, err = m.CurrentConversation(ctx, thread)
	}
	if err != nil {
		return out, err
	}
	if request.Operation == "regenerate-title" {
		return m.regenerateTitle(ctx, owner, id, request)
	}
	query["command"], query["owner"] = request, owner
	if auto != nil {
		query["auto"] = auto
	}
	delete(query, "match")
	selected := api.AgentConversation{Provider: owner.Provider, Account: owner.Account, Thread: thread}
	var writer *agentWriter
	_, present, err := m.tmux.InspectServer(ctx)
	if err != nil {
		return out, err
	}
	if present {
		writer, err = m.liveConversation(ctx, selected, nil, "")
		if err != nil {
			return out, err
		}
	}
	if retires && writer != nil {
		return out, ErrAppLifecycleWriterLive
	}
	var sides []managedworker.ArchiveSide
	if request.Operation == "archive" || request.Operation == "delete" {
		if request.Operation == "archive" && delegating[thread] {
			query["blocked"] = "this conversation has running delegated tasks"
		}
		var children []string
		if err := m.lifecycleCatalog(ctx, map[string]any{"thread": thread, "sideChats": true}, &children); err != nil {
			return out, err
		}
		for _, child := range children {
			bound, err := m.CurrentConversation(ctx, child)
			if err != nil {
				return out, err
			}
			target := api.AgentConversation{Provider: bound.Provider, Account: bound.Account, Thread: child}
			side := managedworker.ArchiveSide{Delegating: delegating[child], Thread: child, Native: bound.Native, Account: bound.Account}
			if err := m.requireRetiredAppWriter(ctx, child); errors.Is(err, ErrAppLifecycleWriterLive) {
				side.Blocked = err.Error()
			} else if err != nil {
				return out, err
			}
			if present && side.Blocked == "" {
				live, err := m.liveConversation(ctx, target, nil, "")
				if err != nil {
					return out, err
				}
				if live != nil {
					side.Blocked = ErrAppLifecycleWriterLive.Error()
				}
			}
			if side.Blocked == "" && !m.dormantConversation(ctx, target) {
				return out, errors.New("an attached side chat has an unresolved writer")
			}
			sides = append(sides, side)
		}
		query["archiveSides"] = sides
		if len(sides) > 0 {
			if m.recovery.owner == nil {
				return out, ErrRetainedUnavailable
			}
			if err := ctx.Err(); err != nil {
				return out, err
			}
			// The host owns this admitted group mutation through its durable receipt.
			// A disappearing caller observes the same id when it returns.
			ctx = m.recovery.owner
		}
	}
	if writer != nil {
		reply, err := managedworker.Call(ctx, writer.Socket, managedworker.Request{Op: "app-lifecycle", SessionProtocol: api.ManagedSessionProtocol, Thread: thread, Account: owner.Account, ID: id, Lifecycle: request})
		if err != nil {
			// A writer can lose its reply after durably recording the change.
			var prior api.AppLifecycleReceipt
			if m.lifecycleCatalog(ctx, map[string]any{"thread": thread, "id": id}, &prior) == nil && prior.ID == id && prior.Thread == thread {
				return prior, nil
			}
			return api.AppLifecycleReceipt{}, errors.Join(ErrAppLifecycleUnknown, err)
		}
		if reply.State == "conflict" {
			return api.AppLifecycleReceipt{}, ErrConversationActionConflict
		}
		if reply.ID != id || reply.Thread != thread || reply.Lifecycle == nil {
			return api.AppLifecycleReceipt{}, ErrRetainedUnavailable
		}
		return api.AppLifecycleReceipt{ID: id, Thread: thread, State: reply.State, Reason: reply.Reason, Lifecycle: reply.Lifecycle, SideChats: reply.SideChats}, nil
	}
	if !m.dormantConversation(ctx, selected) {
		return out, errors.New("the previous conversation writer has not exited")
	}
	p, ok := m.Profile(agentruntime.ProfileKey(owner.Profile))
	if !ok {
		return out, ErrRetainedUnavailable
	}
	page, err := m.readAgentConversations(ctx, p, owner.CWD, "", thread)
	if err != nil || page.Truncated || len(page.Conversations) > 1 {
		return out, ErrRetainedUnavailable
	}
	if len(page.Conversations) == 0 {
		// An unopened conversation can have an app shell before its provider
		// saves a rollout. Only that empty case may lack a native catalog row.
		query["requireEmpty"] = true
	} else if row := page.Conversations[0]; row.Conversation != selected {
		return out, ErrRetainedUnavailable
	} else if auto != nil && row.Pinned != nil && *row.Pinned {
		return out, errRetainedChanged
	} else if row.NativeArchived && request.Operation != "delete" {
		query["blocked"] = "reopen this native archive with restore"
	}
	if err = m.lifecycleCatalog(ctx, query, &out); err != nil {
		return out, err
	}
	if out.State == "conflict" {
		return api.AppLifecycleReceipt{}, ErrConversationActionConflict
	}
	if out.ID != id || out.Thread != thread || out.Lifecycle == nil {
		return api.AppLifecycleReceipt{}, ErrRetainedUnavailable
	}
	return out, nil
}
