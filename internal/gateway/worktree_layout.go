package gateway

import (
	"errors"
	"net/http"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) worktreeLayout(w http.ResponseWriter, r *http.Request) {
	verb := r.PathValue("verb")
	var selection api.WorktreeLayoutSelection
	if r.Method == http.MethodGet {
		verb = "inspect"
		values := r.URL.Query()
		if len(values) != 1 || len(values["cwd"]) != 1 {
			writeError(w, errorInvalidRequest)
			return
		}
		selection.Project = values.Get("cwd")
	} else {
		if verb != "approve" && verb != "revoke" {
			writeError(w, errorInvalidRequest)
			return
		}
		value, ok := decodeJSON[api.WorktreeLayoutSelection](w, r)
		if !ok {
			return
		}
		selection = value
	}
	layout, err := g.sessions.WorktreeLayout(r.Context(), verb, selection)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, layout, nil)
	case errors.Is(err, sessions.ErrLayoutInvalid), errors.Is(err, os.ErrNotExist):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, sessions.ErrLayoutChanged):
		writeError(w, apiError{api.Error{Code: "WorktreeLayoutChanged", Message: err.Error()}, http.StatusConflict})
	default:
		failure := errorInternal
		if verb != "inspect" {
			failure.Dispatch = "unknown"
		}
		writeError(w, failure)
	}
}
