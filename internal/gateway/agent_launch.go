package gateway

import (
	"cmp"
	"errors"
	"net/http"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) getAgentLaunch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("launchId")
	if !api.ValidUUID(id) {
		writeError(w, errorInvalidRequest)
		return
	}
	receipt, err := g.sessions.AgentLaunch(r.Context(), id)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, apiError{api.Error{Code: "AgentLaunchNotFound", Message: "no launch with that id is recorded here."}, http.StatusNotFound})
		return
	}
	if err != nil {
		writeError(w, errorInternal)
		return
	}
	writeAgentLaunch(w, receipt)
}

func (g *Gateway) putAgentLaunch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("launchId")
	if !api.ValidUUID(id) {
		writeError(w, errorInvalidRequest)
		return
	}
	input, ok := decodeJSON[api.AgentLaunchRequest](w, r)
	if !ok {
		return
	}
	if input.Assignment != nil {
		g.putAssignment(w, r, id, input)
		return
	}
	if input.ResumeFrom != "" && !input.ValidExactResume(id) ||
		input.ResumeFrom == "" && ((input.CWD == "") != input.Scratch || input.Profile == "" && (input.Conversation != nil || input.ForkFrom != nil || input.DelegationModes != nil)) ||
		input.Scratch && (input.Conversation != nil || input.ForkFrom != nil || input.NewWorktree || input.SelectedRetained || input.RestoreArchive) || (input.Parent == nil) != (input.Admission == "") ||
		input.Parent != nil && (!sessions.ValidSessionRef(*input.Parent) || !sessions.ValidBranchID(input.Admission)) {
		writeError(w, errorInvalidRequest)
		return
	}
	if c := input.Conversation; c != nil && ((c.Provider != "Claude" && c.Provider != "Codex") || !api.ValidSHA256(c.Account) || !api.ValidAgentThread(c.Thread)) {
		writeError(w, errorInvalidRequest)
		return
	}
	if input.DelegatedWorktree != nil && (!input.NewWorktree || input.DelegationModes == nil) ||
		!input.ValidGitRequirement() || !input.NewWorktree && (input.WorktreeRepositories != nil || input.WorktreeBranch != "" || input.WorktreeBaseRef != "") || input.NewWorktree && input.Conversation != nil ||
		input.ExpectedAccount != "" && !api.ValidSHA256(input.ExpectedAccount) ||
		input.SelectedRetained && (input.Conversation == nil || input.ExpectedAccount != input.Conversation.Account ||
			!api.ValidUUID(input.Conversation.Thread)) ||
		input.RestoreArchive && (input.Conversation == nil || !api.ValidUUID(input.Conversation.Thread)) {
		writeError(w, errorInvalidRequest)
		return
	}
	if input.DefaultsRevision != "" && (!api.ValidSHA256(input.DefaultsRevision) || input.Conversation != nil || input.ForkFrom != nil || input.DelegationModes != nil) {
		writeError(w, errorInvalidRequest)
		return
	}
	if input.OptionalTmuxName != nil && *input.OptionalTmuxName == "" {
		writeError(w, errorSessionNameInvalid)
		return
	}
	if input.Objective != nil && *input.Objective == "" {
		writeError(w, errorObjectiveInvalid)
		return
	}
	if input.DelegationModes != nil && !g.delegatedBirth(r.Context(), id, input) {
		reviewError(w, review.ErrStale)
		return
	}
	label, err := group.ParseDraft(valueOf(input.Group))
	if err != nil || input.Group != nil && label.IsUnassigned() {
		writeError(w, errorGroupInvalid)
		return
	}
	receipt, err := g.sessions.LaunchAgent(r.Context(), id, input, label)
	switch {
	case errors.Is(err, sessions.ErrAgentLaunchPreflightUnavailable):
		writeError(w, apiError{api.Error{Code: "AgentLaunchPreflightUnavailable", Message: err.Error(), Dispatch: "not_sent"}, http.StatusServiceUnavailable})
	case errors.Is(err, sessions.ErrAgentLaunchProtocol):
		writeError(w, apiError{api.Error{Code: "AgentSessionProtocolMismatch", Message: "update the client, gateway and managed worker to start an agent."}, http.StatusConflict})
	case errors.Is(err, sessions.ErrAgentLaunchConflict):
		writeError(w, apiError{api.Error{Code: "AgentLaunchConflict", Message: err.Error()}, http.StatusConflict})
	case err != nil:
		// An unreadable prior receipt cannot establish that this id never ran.
		failure := errorInternal
		failure.Dispatch = "unknown"
		writeError(w, failure)
	default:
		writeAgentLaunch(w, receipt)
	}
}

// The claiming member is part of the claim. No path here contacts a process,
// so even an unrecorded claim leaves nothing running.
func (g *Gateway) putAssignment(w http.ResponseWriter, r *http.Request, id string, input api.AgentLaunchRequest) {
	member, err := g.fleet.Authenticate(r)
	if err != nil {
		writeError(w, errorUnauthenticated)
		return
	}
	if !input.ValidAssignment(id) {
		writeError(w, errorInvalidRequest)
		return
	}
	receipt, err := g.sessions.LaunchAssignment(r.Context(), id, input, member.DeviceID)
	switch {
	case errors.Is(err, sessions.ErrAgentLaunchConflict):
		writeError(w, apiError{api.Error{Code: "AgentLaunchConflict", Message: err.Error()}, http.StatusConflict})
	case err != nil:
		writeError(w, errorInternal)
	default:
		writeAgentLaunch(w, receipt)
	}
}

// Stock agy offers only a terminal interrupt with no target turn, which a
// successor turn could receive. Refuse every assignment stop before sending.
func (g *Gateway) putAssignmentStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("launchId")
	if !api.ValidUUID(id) || !api.ValidUUID(r.PathValue("stopId")) {
		writeError(w, errorInvalidRequest)
		return
	}
	if _, ok := decodeJSON[struct{}](w, r); !ok {
		return
	}
	member, err := g.fleet.Authenticate(r)
	if err != nil {
		writeError(w, errorUnauthenticated)
		return
	}
	caller, err := g.sessions.AssignmentCaller(id)
	switch {
	case errors.Is(err, os.ErrNotExist):
		writeError(w, apiError{api.Error{Code: "AgentLaunchNotFound", Message: "no assignment with that id is recorded here."}, http.StatusNotFound})
	case err != nil:
		writeError(w, errorInternal)
	case caller != member.DeviceID:
		writeError(w, apiError{api.Error{Code: "AssignmentCallerMismatch", Message: "only the member that started this assignment can stop it."}, http.StatusForbidden})
	default:
		writeError(w, apiError{api.Error{Code: "AssignmentStopUnsupported", Message: "agy has no turn-scoped interrupt. nothing was sent.", Dispatch: "not_sent"}, http.StatusConflict})
	}
}

func writeAgentLaunch(w http.ResponseWriter, receipt api.AgentLaunchReceipt) {
	if receipt.State == "refused" {
		receipt.Attention = api.AttentionForReason(receipt.Reason)
		receipt.Message = cmp.Or(receipt.Message, receipt.Attention.Text())
		switch receipt.Reason {
		case api.AdditionalDirectoryTrustRequired:
			receipt.Message = "Claude needs a fresh trust decision for the selected additional directories before starting this session."
		case "new_thread_defaults_changed":
			receipt.Message = "New-thread defaults changed. Review the current selection."
		case "provider_unavailable":
			receipt.Message = "provider account check unavailable"
		case "native_writer_active":
			receipt.Message = "This conversation already has an active writer"
		case "native_writer_busy":
			receipt.Message = "Claude account is starting another session or handling a supervisor operation. Try again when it finishes."
		case "native_writer_unverified":
			receipt.Message = "Claude could not verify that this conversation is free to resume"
		}
	}
	writeJSON(w, http.StatusOK, receipt, nil)
}
