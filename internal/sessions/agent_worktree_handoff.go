package sessions

import (
	"errors"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// The ordinary live page already verified the foreground. Require the committed
// destination address and generation before attributing the original draft.
func (m *Manager) WorktreeHandoffOrigin(target api.ReviewTarget, socket string) *api.WorktreeHandoffOrigin {
	h, err := m.threadHandoff(target.Thread)
	if err != nil || !api.ValidUUID(h.SourceEditorID) || h.Phase != "committed" || h.Request.Worktree == nil || h.Target == nil ||
		h.Environment != target.Session.Machine || h.Destination.Provider != target.Foreground.Provider ||
		h.Destination.Account != target.Account || h.Destination.Profile != target.Profile ||
		*h.Target != target.Address() ||
		m.AgentLaunchSocket(h.ID) != socket {
		return nil
	}
	return &api.WorktreeHandoffOrigin{ID: h.ID, From: h.Request.From, Epoch: h.Request.Epoch, EditorID: h.SourceEditorID}
}

// A committed move may leave a regular shell in its pane after the receiver
// exits. The released generation lease distinguishes that from a busy worker.
func (m *Manager) WorktreeReceiverExited(id string) bool {
	if !api.ValidUUID(id) {
		return false
	}
	generation, err := m.releasedWorkerGeneration(m.AgentLaunchSocket(id))
	return err == nil && generation == id
}

// WorktreeMoveResult captures the bound checkout's chosen values. Rechecking
// the moving source branch here would report today's base for yesterday's move.
func (m *Manager) WorktreeMoveResult(out api.AgentSwitchReceipt) (map[string]any, error) {
	p, err := readCheckoutProgress(m.checkoutProgressPath(out.ID), out.ID)
	if err != nil {
		return nil, err
	}
	if out.State != "created" || out.Request.Worktree == nil || (p.State != "bound" && p.State != "removed") || p.Thread != out.Thread ||
		p.CWD != out.Workspace || p.Account != out.Request.From.Account || p.Provider != strings.ToLower(out.Request.From.Foreground.Provider) {
		return nil, errors.New("the checkout does not match the committed worktree handoff")
	}
	result := map[string]any{"worktreePath": p.CWD, "projectWorkspaceRoot": p.Project, "sourceCwd": p.Source, "branch": p.Branch, "laidOutByProject": p.LaidOutByProject}
	if p.ChosenBaseRef != "" {
		result["baseRef"], result["startedFromOrigin"] = p.ChosenBaseRef, p.StartedFromOrigin
	}
	// A plain project can contain several independent repository bases.
	for _, member := range p.Repositories {
		if member.Source == p.Project {
			result["baseOid"] = member.Base
			break
		}
	}
	setup := "no-script"
	if enabled := out.Request.Worktree.RunSetupScript; enabled != nil && !*enabled {
		setup = "skipped"
	}
	result["setupScript"] = worktreeSetupResult{Status: setup}
	if p.SetupScript != nil {
		result["setupScript"] = p.SetupScript
	}
	continuation := "skipped"
	if out.ContinuationID != "" {
		continuation = "pending"
	}
	result["continuation"] = map[string]string{"status": continuation}
	return result, nil
}
