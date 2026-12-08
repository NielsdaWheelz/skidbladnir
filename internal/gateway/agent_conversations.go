package gateway

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

func (g *Gateway) agentConversations(w http.ResponseWriter, r *http.Request) {
	input, ok := decodeJSON[api.AgentConversationsRequest](w, r)
	if !ok {
		return
	}
	if input.View != "" && input.View != api.ConversationHistory || input.Profile == "" || len(input.Query) > 256 || strings.ContainsFunc(input.Query, displaytext.IsControl) {
		writeError(w, errorInvalidRequest)
		return
	}
	if input.View == api.ConversationHistory {
		if input.Move != nil || len(input.Cursor) > 512 || input.Shelf != "recent" && input.Shelf != "settled" && input.Shelf != "snoozed" && input.Shelf != "archived" {
			writeError(w, errorInvalidRequest)
			return
		}
	} else if input.ClosedOnly || input.Cursor != "" || input.Shelf != "" && input.Shelf != "active" && input.Shelf != "settled" && input.Shelf != "snoozed" && input.Shelf != "archived" {
		writeError(w, errorInvalidRequest)
		return
	}
	if move := input.Move; move != nil {
		if input.Shelf != "active" || !api.ValidUUID(move.Thread) || !api.ValidUUID(move.Neighbor) || len(move.Visible) > 60 || len(move.Visible) < 2 {
			writeError(w, errorInvalidRequest)
			return
		}
		for _, id := range move.Visible {
			if !api.ValidUUID(id) {
				writeError(w, errorInvalidRequest)
				return
			}
		}
	}
	var native sessions.NativeSavedReader
	if g.lifecycle != nil {
		native = g.lifecycle.NativeSavedConversations
	}
	page, err := g.sessions.AgentConversations(r.Context(), input, native)
	switch {
	case errors.Is(err, sessions.ErrConversationCursor):
		writeError(w, apiError{api.Error{Code: "ConversationCursorChanged", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, workdir.Invalid):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, sessions.ErrRetainedUnavailable), errors.Is(err, workdir.Unavailable):
		writeError(w, apiError{api.Error{Code: "AgentConversationsUnavailable", Message: err.Error()}, http.StatusServiceUnavailable})
	case err != nil || !page.ValidCatalog():
		writeError(w, errorInternal)
	default:
		page.CanObserveChanges = true
		writeJSON(w, http.StatusOK, page, nil)
	}
}

// Both public reads have two path segments. Go's ServeMux cannot rank
// /actions/{id} against /{thread}/pane at their intersection, /actions/pane.
func (g *Gateway) agentConversationRead(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.PathValue("thread") == "actions":
		g.agentConversationAction(w, r)
	case r.PathValue("id") == "pane":
		g.conversationPane(w, r)
	default:
		writeError(w, errorInvalidRequest)
	}
}

func (g *Gateway) conversationPane(w http.ResponseWriter, r *http.Request) {
	thread := r.PathValue("thread")
	if !api.ValidUUID(thread) {
		writeError(w, errorInvalidRequest)
		return
	}
	conversation, pane, launchID, ok := g.sessions.ConversationPane(r.Context(), thread)
	if !ok {
		writeError(w, apiError{api.Error{Code: "ConversationPaneUnavailable", Message: "The linked conversation has no available pane."}, http.StatusNotFound})
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Conversation api.AgentConversation `json:"conversation"`
		Pane         api.Target            `json:"pane"`
		LaunchID     string                `json:"launchId"`
	}{conversation, pane, launchID}, nil)
}

func (g *Gateway) agentWorktrees(w http.ResponseWriter, r *http.Request) {
	input, ok := decodeJSON[api.AgentWorktreesRequest](w, r)
	if !ok {
		return
	}
	page, err := g.sessions.AgentWorktrees(r.Context(), input)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, page, nil)
	case errors.Is(err, workdir.Invalid):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, sessions.ErrWorktreeAccountChanged):
		writeError(w, apiError{api.Error{Code: "WorktreeAccountChanged", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, sessions.ErrRetainedUnavailable), errors.Is(err, workdir.Unavailable):
		writeError(w, apiError{api.Error{Code: "AgentWorktreesUnavailable", Message: "the worktrees for this account and folder are unavailable."}, http.StatusServiceUnavailable})
	default:
		writeError(w, errorInternal)
	}
}

func (g *Gateway) agentConversationAction(w http.ResponseWriter, r *http.Request) {
	var action *api.AgentConversationAction
	if r.Method == http.MethodPut {
		input, ok := decodeJSON[api.AgentConversationAction](w, r)
		if !ok {
			return
		}
		action = &input
	}
	active, release, err := g.archiveTasks(action != nil && action.Operation == "app.archive")
	if err != nil {
		release()
		writeError(w, errorInternal)
		return
	}
	receipt, err := g.sessions.ConversationAction(r.Context(), r.PathValue("id"), action, active)
	release()
	switch {
	case errors.Is(err, sessions.ErrRetainedUnavailable):
		writeError(w, apiError{api.Error{Code: "ConversationActionUnavailable", Message: "the saved conversation change could not be checked."}, http.StatusServiceUnavailable})
	case errors.Is(err, sessions.ErrConversationActionNotFound):
		writeError(w, apiError{api.Error{Code: "ConversationActionNotFound", Message: err.Error()}, http.StatusNotFound})
	case errors.Is(err, sessions.ErrConversationActionInvalid):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, sessions.ErrConversationActionConflict):
		writeError(w, apiError{api.Error{Code: "ConversationActionConflict", Message: err.Error()}, http.StatusConflict})
	case err != nil:
		failure := errorInternal
		if action != nil {
			failure.Dispatch = "unknown"
		}
		writeError(w, failure)
	default:
		writeJSON(w, http.StatusOK, receipt, nil)
	}
}

func (g *Gateway) agentWorktreeRemoval(w http.ResponseWriter, r *http.Request) {
	var selection *api.AgentWorktreeRemoval
	if r.Method == http.MethodPut {
		input, ok := decodeJSON[api.AgentWorktreeRemoval](w, r)
		if !ok {
			return
		}
		selection = &input
	}
	receipt, err := g.sessions.WorktreeRemoval(r.Context(), r.PathValue("id"), selection)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, receipt, nil)
	case errors.Is(err, sessions.ErrWorktreeRemovalInvalid):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, sessions.ErrWorktreeRemovalConflict):
		writeError(w, apiError{api.Error{Code: "WorktreeRemovalConflict", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, os.ErrNotExist):
		writeError(w, apiError{api.Error{Code: "WorktreeRemovalNotFound", Message: "no checkout removal with this id is recorded here."}, http.StatusNotFound})
	default:
		failure := errorInternal
		failure.Dispatch = "unknown"
		writeError(w, failure)
	}
}

func (g *Gateway) managedPredecessor(w http.ResponseWriter, r *http.Request) {
	thread := r.PathValue("conversationId")
	if !api.ValidUUID(thread) {
		writeError(w, errorInvalidRequest)
		return
	}
	proof, err := g.sessions.ManagedPredecessor(r.Context(), thread)
	if err != nil {
		writeError(w, apiError{api.Error{Code: "ConversationPredecessorUnavailable", Message: "the previous draft address could not be verified"}, http.StatusNotFound})
		return
	}
	writeJSON(w, http.StatusOK, proof, nil)
}
