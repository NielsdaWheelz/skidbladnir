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
	move, err := json.Marshal(h.Request.Worktree)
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
	selection := api.AgentLaunchRequest{SessionProtocol: api.ManagedSessionProtocol, Profile: h.Destination.Profile, CWD: checkout.CWD, AdditionalDirectories: checkout.Directories, Model: h.Request.Model, Effort: h.Request.Effort}
	if _, err = m.launchCommand(ctx, dest, checkout.CWD, selection, ""); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		h.Phase, h.Reason = "blocked", err.Error()
	}
	h.Destination.CWD, h.Directories = checkout.CWD, checkout.Directories
	return m.saveHandoff(*h)
}
