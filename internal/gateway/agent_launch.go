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
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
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
	raw, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	var input api.AgentLaunchRequest
	err := strictjson.Decode(raw, &input)
	if len(raw) > api.RequestBodyLimit {
		if input.Assignment == nil || !input.Assignment.FitsInput() {
			writeError(w, errorRequestTooLarge)
			return
		}
		options := input
		metadata := *input.Assignment
		metadata.Brief, metadata.Files = "", nil
		options.Assignment = &metadata
		if data, err := api.EncodeJSON(options); err != nil || len(data) > api.RequestBodyLimit {
			writeError(w, errorRequestTooLarge)
			return
		}
	}
	if err != nil || !input.ValidInterface() {
		writeError(w, errorInvalidRequest)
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
	if c := input.Conversation; c != nil && ((c.Provider != "Claude" && c.Provider != "Codex" && c.Provider != "Antigravity") || !api.ValidSHA256(c.Account) || !api.ValidAgentThread(c.Thread)) {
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

func writeAgentLaunch(w http.ResponseWriter, receipt api.AgentLaunchReceipt) {
	if receipt.State == "unknown" && receipt.NativeArchiveRestored {
		receipt.Message = "Native archive restored. Writer acquisition is unconfirmed."
	}
	if receipt.State == "refused" {
		receipt.Attention = api.AttentionForReason(receipt.Reason)
		receipt.Message = cmp.Or(receipt.Message, receipt.Attention.Text(), api.ProfileUnavailableText(receipt.Reason))
		switch receipt.Reason {
		case api.AdditionalDirectoryTrustRequired:
			receipt.Message = "Claude needs a fresh trust decision for the selected additional directories before starting this session."
		case "new_thread_defaults_changed":
			receipt.Message = "New-thread defaults changed. Review the current selection."
		case "provider_unavailable":
			receipt.Message = "provider account check unavailable"
		case "restored_already_open":
			receipt.Message = "The conversation is already open."
		case "restored_resume_not_sent":
			receipt.Message = "This launch did not start a writer."
		case "native_writer_active":
			receipt.Message = "This conversation already has an active writer"
		case "native_writer_busy":
			receipt.Message = "Claude account is starting another session or handling a supervisor operation. Try again when it finishes."
		case "native_writer_unverified":
			receipt.Message = "Could not verify that this conversation is free to resume."
		case "native_profile_unverified":
			receipt.Message = "The host could not verify the selected native profile."
		case "original_native_permissions_changed":
			receipt.Message = "The native permissions changed since the original launch."
		case "restore_unverified":
			receipt.Message = "This native executable and profile have not been qualified for archive restore."
		}
		if receipt.NativeArchiveRestored {
			receipt.Message = "Native archive restored. " + cmp.Or(receipt.Message, receipt.Reason)
		}
	}
	writeJSON(w, http.StatusOK, receipt, nil)
}
