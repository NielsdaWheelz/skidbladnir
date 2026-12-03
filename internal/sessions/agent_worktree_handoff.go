package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type handoffCheckout struct {
	State       string
	Reason      string
	CWD         string
	Directories []string
}

func (m *Manager) handoffCheckout(ctx context.Context, h conversationHandoff, discard bool) (handoffCheckout, error) {
	var result handoffCheckout
	source, ok := m.Profile(agentruntime.ProfileKey(h.Source.Profile))
	if !ok {
		return result, ErrRetainedUnavailable
	}
	// The checkout helper needs the selection alone. A full continuation can exceed argv's size limit.
	selection := *h.Request.Worktree
	selection.ContinuationPrompt = nil
	move, err := json.Marshal(selection)
	if err != nil {
		return result, err
	}
	args := []string{"--id", h.ID, "--socket", filepath.Base(m.AgentLaunchSocket(h.ID)), "--thread", h.Source.Thread, "--cwd", h.Source.CWD, "--move", string(move)}
	for _, path := range h.SourceDirectories {
		args = append(args, "--track", path)
	}
	if discard {
		args = append(args, "--discard")
	}
	err = m.retainedCommand(ctx, source, "worktree.handoff", h.Source.Account, args, &result)
	return result, err
}

// Allocate under the recorded request id. Keep the original writer until the
// receiver's project, account, directories and native trust have been checked.
func (m *Manager) prepareWorktreeHandoff(ctx context.Context, h *conversationHandoff) error {
	checkout, err := m.handoffCheckout(ctx, *h, false)
	if err != nil {
		return err
	}
	if checkout.State == "refused" {
		h.Phase, h.Reason = "blocked", checkout.Reason
		return m.saveHandoff(*h)
	}
	if checkout.State != "allocated" || !validWorkspacePath(checkout.CWD) || checkout.CWD == h.Source.CWD || !validAdditionalDirectories(checkout.Directories) {
		return errors.New("the requested worktree could not be verified")
	}
	dest, ok := m.Profile(agentruntime.ProfileKey(h.Destination.Profile))
	if !ok {
		return ErrRetainedUnavailable
	}
	selection := api.AgentLaunchRequest{SessionProtocol: api.ManagedSessionProtocol, Profile: h.Destination.Profile, CWD: checkout.CWD, Model: h.Model, Effort: h.Effort}
	selection.Conversation = &api.AgentConversation{Provider: h.Source.Provider, Account: h.Source.Account, Thread: h.Source.Thread}
	if _, err = m.launchCommand(ctx, dest, checkout.CWD, selection, ""); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		h.Phase, h.Reason = "blocked", err.Error()
	}
	h.Destination.CWD, h.Directories = checkout.CWD, checkout.Directories
	return m.saveHandoff(*h)
}

// The ordinary live page already verified the foreground. Require the committed
// destination pane and generation before pointing it at another pane's draft.
func (m *Manager) WorktreeHandoffOrigin(target api.ReviewTarget, socket string) *api.WorktreeHandoffOrigin {
	h, err := m.threadHandoff(target.Thread)
	if err != nil || !api.ValidUUID(h.SourceEditorID) || h.Phase != "committed" || h.Request.Worktree == nil || h.Target == nil ||
		h.Environment != target.Session.Machine || h.Destination.Provider != target.Foreground.Provider ||
		h.Destination.Account != target.Account || h.Destination.Profile != target.Profile ||
		h.Target.TmuxID != target.Session.TmuxID || h.Target.IdentityToken != target.Session.IdentityToken || h.Target.PaneID != target.PaneID ||
		m.AgentLaunchSocket(h.ID) != socket {
		return nil
	}
	return &api.WorktreeHandoffOrigin{ID: h.ID, From: h.Request.From, Epoch: h.Request.Epoch, EditorID: h.SourceEditorID}
}
