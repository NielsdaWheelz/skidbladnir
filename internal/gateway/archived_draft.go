package gateway

import (
	"errors"
	"net/http"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) archivedDraft(w http.ResponseWriter, r *http.Request) {
	thread := r.PathValue("thread")
	if !api.ValidUUID(thread) {
		writeError(w, errorInvalidRequest)
		return
	}
	var edit *api.ArchivedDraftEdit
	if r.Method == http.MethodPut {
		body, ok := decodeJSON[api.ArchivedDraftEdit](w, r)
		if !ok {
			return
		}
		edit = &body
	}
	draft, err := g.sessions.ArchivedDraft(r.Context(), thread, edit)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, draft, nil)
	case errors.Is(err, sessions.ErrConversationActionInvalid):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, os.ErrNotExist), edit == nil && errors.Is(err, sessions.ErrConversationDeleted):
		writeError(w, apiError{api.Error{Code: "ArchivedDraftUnavailable", Message: "This conversation has no archived draft."}, http.StatusNotFound})
	case errors.Is(err, sessions.ErrConversationActionConflict), errors.Is(err, sessions.ErrConversationDeleted), errors.Is(err, sessions.ErrConversationTransition):
		writeError(w, apiError{api.Error{Code: "ArchivedDraftChanged", Message: "The conversation or archived draft changed. Reopen the link."}, http.StatusConflict})
	case errors.Is(err, sessions.ErrArchivedDraftTooLarge):
		writeError(w, apiError{api.Error{Code: "ArchivedDraftTooLarge", Message: "The linked text and saved context exceed the draft limit."}, http.StatusUnprocessableEntity})
	case errors.Is(err, sessions.ErrAppLifecycleUnknown):
		w.(*trackedResponseWriter).dispatch = "unknown"
		writeError(w, apiError{api.Error{Code: "ArchivedDraftUnknown", Message: "The draft change was not confirmed. Reopen the conversation to check it."}, http.StatusBadGateway})
	default:
		writeError(w, apiError{api.Error{Code: "ArchivedDraftUnverified", Message: "Could not verify the saved conversation."}, http.StatusConflict})
	}
}
