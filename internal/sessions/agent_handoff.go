package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

type conversationHandoff struct {
	ID              string                 `json:"id"`
	Environment     string                 `json:"environment"`
	Phase           string                 `json:"phase"`
	Reason          string                 `json:"reason,omitempty"`
	Source          ConversationDescriptor `json:"source"`
	Destination     ConversationDescriptor `json:"destination"`
	Request         api.AgentSwitchRequest `json:"request"`
	Owner           agentWriter            `json:"owner"`
	CheckoutCleanup string                 `json:"checkoutCleanup,omitempty"`
	SourceEditorID  string                 `json:"sourceEditorId,omitempty"`
	Target          *api.Target            `json:"target,omitempty"`
}

func (m *Manager) handoffDirectory() string {
	return managedworker.ResultDirectory(filepath.Dir(m.recovery.path))
}

func (m *Manager) OrchestrationHistory(ctx context.Context, q api.OrchestrationReadRequest, scope string) api.OrchestrationPage {
	identity := q.Conversation.Conversation
	binding, err := m.describeConversation(ctx, identity.Thread, true)
	if err != nil || !identity.MatchesAccount(binding.Provider, binding.Account) {
		return api.GapPage("saved_conversation_unavailable", "")
	}
	request := struct {
		api.OrchestrationReadRequest
		Scope string `json:"scope"`
	}{q, scope}
	data, err := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "orchestrationRead": request})
	var page api.OrchestrationPage
	if err != nil || m.readConversationCatalog(ctx, data, &page) != nil {
		return api.GapPage("saved_projection_unavailable", "")
	}
	return page
}

func (m *Manager) AppHistory(ctx context.Context, q api.AppHistoryRequest) (api.ThreadReferencePage, error) {
	var out api.ThreadReferencePage
	if !api.ValidUUID(q.Thread) || (q.Item != "" && !api.ValidUUID(q.Item)) || len(q.After) > 4096 {
		return out, ErrRetainedUnavailable
	}
	if scope := q.Selection; scope != nil {
		profile, ok := m.Profile(agentruntime.ProfileKey(scope.Profile))
		if !ok || !api.ValidSHA256(scope.Account) || !validWorkspacePath(scope.CWD) {
			return out, ErrRetainedUnavailable
		}
		args := []string{"--saved-page", "--cwd", scope.CWD, "--thread", q.Thread, "--after", q.After}
		if q.Item != "" {
			args = append(args, "--item", q.Item)
		}
		if link := q.LinkedFile; link != nil {
			if q.Item == "" || q.After != "" || !link.Valid() {
				return out, ErrRetainedUnavailable
			}
			args = append(args, "--link-index", strconv.Itoa(link.LinkIndex))
		}
		if err := m.retainedCommand(ctx, profile, "", scope.Account, args, &out); err != nil ||
			out.Messages == nil || out.Thread.EnvironmentID != m.recovery.machine.String() || out.Thread.ThreadID != q.Thread ||
			out.Source != "app" && out.Source != "native" {
			return api.ThreadReferencePage{}, ErrRetainedUnavailable
		}
		return out, nil
	}
	if _, err := m.describeConversation(ctx, q.Thread, true); err != nil {
		return out, err
	}
	history := map[string]any{"thread": q.Thread, "item": q.Item, "after": q.After}
	if link := q.LinkedFile; link != nil {
		if q.Item == "" || q.After != "" || !link.Valid() {
			return out, ErrRetainedUnavailable
		}
		history["linkIndex"] = link.LinkIndex // Resolve this entry in the original host-owned item.
	}
	data, err := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "history": history})
	if err != nil || m.readConversationCatalog(ctx, data, &out) != nil || out.Source != "app" || out.Messages == nil {
		return api.ThreadReferencePage{}, ErrRetainedUnavailable
	}
	return out, nil
}

func (m *Manager) handoffByID(id string) (conversationHandoff, error) {
	var h conversationHandoff
	if !api.ValidUUID(id) {
		return h, ErrRetainedUnavailable
	}
	data, err := privatefile.Read(filepath.Join(m.handoffDirectory(), "handoff-"+id+".json"), api.WorktreeContinuationWireLimit)
	if err != nil {
		return h, err
	}
	if json.Unmarshal(data, &h) != nil || h.ID != id || !api.ValidUUID(h.Source.Thread) || h.Destination.Thread != h.Source.Thread || h.Environment != m.recovery.machine.String() {
		return conversationHandoff{}, ErrRetainedUnavailable
	}
	return h, nil
}

func (m *Manager) threadHandoff(thread string) (conversationHandoff, error) {
	if !api.ValidUUID(thread) {
		return conversationHandoff{}, os.ErrNotExist
	}
	buf, err := privatefile.Read(filepath.Join(m.handoffDirectory(), "conversation-"+thread+".handoff"), 37)
	if err != nil {
		return conversationHandoff{}, err
	}
	h, err := m.handoffByID(strings.TrimSpace(string(buf)))
	if err == nil && h.Source.Thread != thread {
		return conversationHandoff{}, ErrRetainedUnavailable
	}
	return h, err
}

func (h conversationHandoff) receipt() api.AgentSwitchReceipt {
	state := "unknown"
	switch h.Phase {
	case "committed":
		state = "created"
	case "blocked", "failed":
		state = "refused"
	}
	var cwd, continuation string
	if move := h.Request.Worktree; move != nil {
		if h.Phase == "committed" {
			cwd = h.Destination.CWD
		}
		if move.ContinuationPrompt != nil {
			continuation = localLaunchID("worktree-continuation", h.ID)
		}
	}
	return api.AgentSwitchReceipt{Workspace: cwd, ContinuationID: continuation, ID: h.ID, Thread: h.Source.Thread, State: state, Phase: h.Phase, Reason: h.Reason, Target: h.Target, Request: h.Request}
}

// TransferredDraft verifies that this exact prior writer released the same app
// conversation now held by the receiver. It grants no access to another app.
func (m *Manager) TransferredDraft(ctx context.Context, source api.ReviewTarget, epoch, socket string, destination api.ReviewTarget) bool {
	if source.Thread != destination.Thread || source.Session.Machine != destination.Session.Machine ||
		source.Session.Machine != m.recovery.machine.String() || !api.ValidUUID(epoch) {
		return false
	}
	current, err := m.CurrentConversation(ctx, destination.Thread)
	if err != nil || current.Profile != destination.Profile || current.Provider != destination.Foreground.Provider ||
		current.Account != destination.Account {
		return false
	}
	paths, err := os.ReadDir(m.handoffDirectory())
	if err != nil {
		return false
	}
	for _, path := range paths {
		name := path.Name()
		if !strings.HasPrefix(name, "handoff-") || !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(strings.TrimPrefix(name, "handoff-"), ".json")
		if !api.ValidUUID(id) {
			continue
		}
		record, err := m.handoffByID(id)
		if err == nil && record.Phase == "committed" && record.Source.Thread == destination.Thread &&
			record.Request.From == source && record.Request.Epoch == epoch && record.Owner.Socket == socket {
			return true
		}
	}
	return false
}

// Published gateways can read retained handoffs. A transition without a settled
// destination needs repair under the predecessor's authority before cutover.
func (m *Manager) CheckPredecessorHandoffs() error {
	paths, err := os.ReadDir(m.handoffDirectory())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, path := range paths {
		id, prefixed := strings.CutPrefix(path.Name(), "handoff-")
		id, ok := strings.CutSuffix(id, ".json")
		if !prefixed || !ok || !api.ValidUUID(id) {
			continue
		}
		h, err := m.handoffByID(id)
		if err != nil {
			return fmt.Errorf("handoff %s: %w", id, err)
		}
		switch h.Phase {
		case "committed":
		case "blocked", "failed":
			if h.Request.Worktree != nil && h.Destination.CWD != h.Source.CWD && h.CheckoutCleanup != "retained" && h.CheckoutCleanup != "removed" {
				return fmt.Errorf("handoff %s has an unsettled checkout at %q", id, h.Destination.CWD)
			}
		default:
			return fmt.Errorf("handoff %s for conversation %s is unsettled (%s)", id, h.Source.Thread, h.Phase)
		}
	}
	return nil
}

func (m *Manager) ObserveSwitch(id string) (api.AgentSwitchReceipt, error) {
	h, err := m.handoffByID(id)
	if err != nil {
		return api.AgentSwitchReceipt{}, err
	}
	return h.receipt(), nil
}
