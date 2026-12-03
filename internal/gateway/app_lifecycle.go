package gateway

import (
	"errors"
	"net/http"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) appLifecycle(w http.ResponseWriter, r *http.Request) {
	thread, id := r.PathValue("thread"), r.PathValue("id")
	if !api.ValidUUID(thread) || (id != "" && !api.ValidUUID(id)) {
		writeError(w, errorInvalidRequest)
		return
	}
	var out any
	var err error
	if id == "" {
		out, err = g.sessions.ReadAppLifecycle(r.Context(), thread)
	} else {
		var change *api.AppLifecycleChange
		if r.Method == http.MethodPut {
			in, ok := decodeJSON[api.AppLifecycleChange](w, r)
			if !ok {
				return
			}
			if !in.Valid() {
				writeError(w, errorInvalidRequest)
				return
			}
			change = &in
		}
		active, release, e := g.archiveTasks(change != nil && change.Operation == "archive")

		if e != nil {
			release()
			writeError(w, errorInternal)
			return
		}
		out, err = g.sessions.AppLifecycleAction(r.Context(), thread, id, change, active)
		release()
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, out, nil)
	case errors.Is(err, os.ErrNotExist):
		writeError(w, apiError{api.Error{Code: "LifecycleNotFound", Message: "no lifecycle action with that id is recorded here."}, http.StatusNotFound})
	case errors.Is(err, sessions.ErrAppLifecycleUnknown):
		w.(*trackedResponseWriter).dispatch = "unknown"
		writeError(w, apiError{api.Error{Code: "LifecycleUnknown", Message: "the writer has not confirmed the change. check its saved action."}, http.StatusBadGateway})
	case errors.Is(err, sessions.ErrConversationActionConflict):
		writeError(w, apiError{api.Error{Code: "LifecycleConflict", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, sessions.ErrConversationActionInvalid):
		writeError(w, errorInvalidRequest)
	default:
		writeError(w, apiError{api.Error{Code: "LifecycleUnavailable", Message: "the saved conversation or its writer could not be verified."}, http.StatusConflict})
	}
}
