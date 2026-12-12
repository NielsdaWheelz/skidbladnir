package sessions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

var (
	ErrConversationActionNotFound  = errors.New("no saved conversation change with this id is recorded here")
	ErrConversationActionInvalid   = errors.New("invalid saved conversation action")
	ErrConversationActionConflict  = errors.New("this action id already belongs to a different saved conversation action")
	errAccountOperationUnqualified = errors.New("the saved conversation operation is unqualified")
)

type conversationActionRecord struct {
	NativeThread string                             `json:"nativeThread,omitempty"`
	Request      api.AgentConversationAction        `json:"request"`
	Receipt      api.AgentConversationActionReceipt `json:"receipt"`
}

// A lost reply can read the native state again. Only the first durable claim
// can send a change, including after a process restart or a later manual edit.
func (manager *Manager) ConversationAction(ctx context.Context, id string, request *api.AgentConversationAction, delegating map[string]bool) (api.AgentConversationActionReceipt, error) {
	result := api.AgentConversationActionReceipt{ActionID: id, State: "refused"}
	if !api.ValidUUID(id) {
		return result, ErrConversationActionInvalid
	}
	if err := manager.acquire(ctx); err != nil {
		return result, err
	}
	defer manager.release()
	path := filepath.Join(filepath.Dir(manager.recovery.path), "agent-conversation-actions", id+".json")
	existing, err := privatefile.Read(path, 1<<16)
	first := errors.Is(err, os.ErrNotExist)
	var record conversationActionRecord
	switch {
	case first && request == nil:
		return result, ErrConversationActionNotFound
	case first:
		record = conversationActionRecord{Request: *request, Receipt: result}
	case err != nil:
		return result, err
	default:
		if err := strictjson.Decode(existing, &record); err != nil {
			return result, err
		}
		if record.Receipt.ActionID != id || request != nil && record.Request != *request {
			return result, ErrConversationActionConflict
		}
		if record.Receipt.State != "unknown" {
			return record.Receipt, nil
		}
	}
	input := record.Request
	appOp, appAction := strings.CutPrefix(input.Operation, "app.")
	read := input.Operation == "thread.read"
	deleteArchivedTree := input.Operation == "thread.delete_archived_tree"
	if !api.ValidUUID(input.Conversation.Thread) || !api.ValidSHA256(input.Conversation.Account) ||
		input.Profile == "" ||
		(appAction && (appOp != "pin" && appOp != "unpin" && appOp != "archive")) ||
		(!appAction && input.Conversation.Provider != "Codex") ||
		(!appAction && !read && !deleteArchivedTree && input.Operation != "thread.pin" && input.Operation != "thread.unpin") ||
		input.Confirm != deleteArchivedTree ||
		deleteArchivedTree && !api.ValidUUID(input.ArchivedDeleteRoot) || !deleteArchivedTree && input.ArchivedDeleteRoot != "" ||
		read != (input.Revision != "") || len(input.Revision) > 256 || strings.ContainsFunc(input.Revision, displaytext.IsControl) ||
		!filepath.IsAbs(input.CWD) || filepath.Clean(input.CWD) != input.CWD || len(input.CWD) > 4096 || strings.ContainsFunc(input.CWD, displaytext.IsControl) {
		if !first {
			return result, ErrRetainedUnavailable
		}
		return result, ErrConversationActionInvalid
	}
	if !first && deleteArchivedTree && record.NativeThread != input.ArchivedDeleteRoot {
		return result, ErrRetainedUnavailable
	}
	store := func() error {
		data, err := api.EncodeJSON(record)
		if err != nil {
			return err
		}
		return privatefile.WriteFile(path, data)
	}
	// After writing a claim, finish that one dispatch even if the viewer leaves.
	// Preflight and all reads still use the caller's cancellation.
	admit := func() (context.Context, context.CancelFunc, error) {
		record.Receipt.State = "unknown"
		if err := store(); err != nil {
			return nil, nil, err
		}
		run, stop := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		return run, stop, nil
	}
	profile, found := manager.Profile(agentruntime.ProfileKey(input.Profile))
	if appAction {
		var change *api.AppLifecycleChange
		if first {
			if !found || profile.Provider.String() != input.Conversation.Provider {
				return result, store()
			}
			var stop context.CancelFunc
			ctx, stop, err = admit()
			if err != nil {
				return result, err
			}
			defer stop()
			change = &api.AppLifecycleChange{Operation: appOp, Selection: &api.SavedConversationScope{
				Profile: input.Profile, Account: input.Conversation.Account, CWD: input.CWD,
			}}
		}
		receipt, err := manager.appLifecycleAction(ctx, input.Conversation.Thread, id, change, delegating, nil)
		if first && errors.Is(err, ErrAppLifecycleWriterLive) {
			record.Receipt.State = "refused"
			return record.Receipt, store()
		}
		if !first && errors.Is(err, os.ErrNotExist) {
			return record.Receipt, nil
		}
		if err != nil {
			return record.Receipt, err
		}
		record.Receipt.State, record.Receipt.Conversation = receipt.State, &input.Conversation
		record.Receipt.SideChats = receipt.SideChats
		if !first {
			return record.Receipt, nil
		}
		return record.Receipt, store()
	}
	if !found || profile.Provider != agentruntime.ProviderCodex {
		if first {
			return result, store()
		}
		return record.Receipt, nil
	}
	account := profile
	if profile.AuthHome != "" {
		account.Home = profile.AuthHome
	}
	scope, err := agentruntime.AccountScope(account)
	if err != nil {
		return record.Receipt, ErrRetainedUnavailable
	}
	if scope != input.Conversation.Account {
		if first {
			return result, store()
		}
		return record.Receipt, nil
	}
	selected := input.Conversation
	native := record.NativeThread
	if first {
		app, resolved, err := manager.conversationIDs(ctx, input.Conversation.Provider, scope, input.CWD, selected.Thread, false)
		if err != nil {
			return result, err
		}
		if deleteArchivedTree && (app != selected.Thread || resolved != input.ArchivedDeleteRoot) {
			return result, store()
		}
		selected.Thread, native = app, resolved
		record.NativeThread = native
		if deleteArchivedTree {
			if err := manager.requireRetiredAppWriter(ctx, selected.Thread); errors.Is(err, ErrAppLifecycleWriterLive) {
				return result, store()
			} else if err != nil {
				return result, err
			}
			// Reserve only a currently offered exact archive. A retry may
			// subsequently observe its absence without issuing a second delete.
			page, err := manager.readAgentConversations(ctx, profile, input.CWD, "", selected.Thread)
			if err != nil || page.Truncated {
				return result, ErrRetainedUnavailable
			}
			if len(page.Conversations) != 1 || page.Conversations[0].Conversation != selected ||
				page.Conversations[0].ArchivedDeleteRoot != input.ArchivedDeleteRoot {
				return result, store()
			}
			dormant, err := manager.conversationDormancy(ctx, selected)
			if err != nil {
				return result, ErrRetainedUnavailable
			}
			if !dormant {
				return result, store()
			}
		}
		record.Receipt.Conversation = &selected
		var stop context.CancelFunc
		ctx, stop, err = admit()
		if err != nil {
			return result, err
		}
		defer stop()
	} else if record.Receipt.Conversation != nil {
		selected = *record.Receipt.Conversation
	}
	if !api.ValidUUID(native) {
		return record.Receipt, nil
	}
	args := []string{"--cwd", input.CWD, "--thread", native, "--operation", input.Operation, "--revision", input.Revision}
	if deleteArchivedTree {
		args = append(args, "--confirm")
	}
	if !first {
		args = append(args, "--observe")
	}
	var effect struct {
		State    string `json:"state"`
		NativeID string `json:"nativeId"`
	}
	if err := manager.retainedCommand(ctx, profile, input.Operation, scope, args, &effect); err != nil {
		if !first || !errors.Is(err, errAccountOperationUnqualified) {
			return record.Receipt, nil
		}
		effect.State = "refused"
	}
	switch effect.State {
	case "applied", "observed":
		if effect.NativeID == "" || len(effect.NativeID) > 256 || strings.ContainsFunc(effect.NativeID, displaytext.IsControl) ||
			!read && effect.NativeID != native || !first && effect.State == "applied" {
			return record.Receipt, nil
		}
	case "refused", "conflict":
		if !first {
			return record.Receipt, nil
		}
	case "unknown":
		return record.Receipt, nil
	default:
		return record.Receipt, nil
	}
	record.Receipt.Conversation = &selected
	record.Receipt.State, record.Receipt.NativeID = effect.State, effect.NativeID
	if !first {
		return record.Receipt, nil
	}
	return record.Receipt, store()
}

// Held under the same host gate as launch and recovery. Do not create a writer
// claim for an operation that must never open or restore the conversation.
func (manager *Manager) dormantConversation(ctx context.Context, c api.AgentConversation) bool {
	dormant, _ := manager.conversationDormancy(ctx, c)
	return dormant
}

func (manager *Manager) conversationDormancy(ctx context.Context, c api.AgentConversation) (bool, error) {
	held, err := manager.readWriter(c)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err == nil {
		boot, err := processinfo.BootIdentity()
		if err != nil || !manager.previousWriterExited(held, boot) {
			return false, err
		}
	}
	if _, present, err := manager.tmux.InspectServer(ctx); err != nil || !present {
		return err == nil, err
	}
	live, err := manager.liveConversation(ctx, c, nil, "")
	return err == nil && live == nil, err
}
