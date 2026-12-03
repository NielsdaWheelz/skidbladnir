package sessions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

var (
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
func (manager *Manager) ConversationAction(ctx context.Context, id string, input api.AgentConversationAction, delegating map[string]bool) (api.AgentConversationActionReceipt, error) {
	result := api.AgentConversationActionReceipt{ActionID: id, State: "refused"}
	appOp, appAction := strings.CutPrefix(input.Operation, "app.")
	read := input.Operation == "thread.read"
	deleteArchived := input.Operation == "thread.delete_archived"
	if !api.ValidUUID(id) || !api.ValidUUID(input.Conversation.Thread) || !api.ValidSHA256(input.Conversation.Account) ||
		input.Profile == "" ||
		(appAction && (appOp != "pin" && appOp != "unpin" && appOp != "archive")) ||
		(!appAction && input.Conversation.Provider != "Codex") ||
		(!appAction && !read && !deleteArchived && input.Operation != "thread.pin" && input.Operation != "thread.unpin") ||
		input.Confirm != deleteArchived ||
		read != (input.Revision != "") || len(input.Revision) > 256 || strings.ContainsFunc(input.Revision, displaytext.IsControl) ||
		!filepath.IsAbs(input.CWD) || filepath.Clean(input.CWD) != input.CWD || len(input.CWD) > 4096 || strings.ContainsFunc(input.CWD, displaytext.IsControl) {
		return result, ErrConversationActionInvalid
	}
	if err := manager.acquire(ctx); err != nil {
		return result, err
	}
	defer manager.release()
	path := filepath.Join(filepath.Dir(manager.recovery.path), "agent-conversation-actions", id+".json")
	existing, err := privatefile.Read(path, 1<<16)
	first := errors.Is(err, os.ErrNotExist)
	record := conversationActionRecord{Request: input, Receipt: result}
	if !first {
		if err != nil {
			return result, err
		}
		if err := strictjson.Decode(existing, &record); err != nil {
			return result, err
		}
		if record.Request != input || record.Receipt.ActionID != id {
			return result, ErrConversationActionConflict
		}
		if record.Receipt.State != "unknown" {
			return record.Receipt, nil
		}
	}
	store := func() error {
		data, err := api.EncodeJSON(record)
		if err != nil {
			return err
		}
		return privatefile.WriteFile(path, data)
	}
	profile, found := manager.Profile(agentruntime.ProfileKey(input.Profile))
	if appAction {
		if !found || profile.Provider.String() != input.Conversation.Provider {
			return result, ErrConversationActionInvalid
		}
		if first {
			record.Receipt.State = "unknown"
			if err := store(); err != nil {
				return result, err
			}
		}
		scope := &api.SavedConversationScope{Profile: input.Profile, Account: input.Conversation.Account, CWD: input.CWD}
		receipt, err := manager.appLifecycleAction(ctx, input.Conversation.Thread, id, &api.AppLifecycleChange{Operation: appOp, Selection: scope}, delegating, nil)
		if err != nil {
			return record.Receipt, err
		}
		record.Receipt.State, record.Receipt.Conversation = receipt.State, &input.Conversation
		record.Receipt.SideChats = receipt.SideChats
		return record.Receipt, store()
	}
	if !found || profile.Provider != agentruntime.ProviderCodex {
		if first && deleteArchived {
			return result, store()
		}
		return record.Receipt, nil
	}
	account := profile
	if profile.AuthHome != "" {
		account.Home = profile.AuthHome
	}
	scope, err := agentruntime.AccountScope(account)
	if err != nil || scope != input.Conversation.Account {
		if first && deleteArchived {
			return result, store()
		}
		return record.Receipt, nil
	}
	app, native, err := manager.conversationIDs(ctx, input.Conversation.Provider, scope, input.CWD, input.Conversation.Thread, false)
	if err != nil || !first && record.NativeThread != native {
		return record.Receipt, nil
	}
	record.NativeThread = native
	selected := input.Conversation
	selected.Thread = app
	if first {
		if deleteArchived {
			// Reserve only a currently offered exact archive. A retry may
			// subsequently observe its absence without issuing a second delete.
			page, err := manager.readAgentConversations(ctx, profile, input.CWD, "", app)
			if err != nil || page.Truncated || len(page.Conversations) != 1 ||
				page.Conversations[0].Conversation != selected || !page.Conversations[0].DeleteArchived ||
				!manager.dormantConversation(ctx, selected) {
				return result, store()
			}
		}
		record.Receipt.State = "unknown"
		if err := store(); err != nil {
			return result, err
		}
	}
	args := []string{"--cwd", input.CWD, "--thread", native, "--operation", input.Operation, "--revision", input.Revision}
	if deleteArchived {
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
	return record.Receipt, store()
}

// Held under the same host gate as launch and recovery. Do not create a writer
// claim for an operation that must never open or restore the conversation.
func (manager *Manager) dormantConversation(ctx context.Context, c api.AgentConversation) bool {
	held, err := manager.readWriter(c)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err == nil {
		boot, err := processinfo.BootIdentity()
		if err != nil || !manager.previousWriterExited(held, boot) {
			return false
		}
	}
	if _, present, err := manager.tmux.InspectServer(ctx); err != nil || !present {
		return err == nil
	}
	live, err := manager.liveConversation(ctx, c, nil, "")
	return err == nil && live == nil
}
