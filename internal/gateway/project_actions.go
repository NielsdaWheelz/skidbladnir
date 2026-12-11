package gateway

import (
	"errors"
	"net/http"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) projectActions(w http.ResponseWriter, r *http.Request) {
	device, _ := r.Context().Value(deviceContextKey{}).(string)
	if !strings.HasPrefix(device, "local-") {
		writeError(w, apiError{api.Error{Code: "Forbidden", Message: "open this project on its host to manage actions"}, http.StatusForbidden})
		return
	}
	thread, op := r.PathValue("thread"), r.PathValue("verb")
	if !api.ValidUUID(thread) {
		writeError(w, errorInvalidRequest)
		return
	}
	var req api.ProjectActionRequest
	if r.Method == http.MethodGet {
		op = "inspect"
	} else {
		switch op {
		case "import", "save", "remove", "run":
		default:
			writeError(w, errorInvalidRequest)
			return
		}
		body, ok := decodeJSON[api.ProjectActionRequest](w, r)
		if !ok {
			return
		}
		if body.Project == "" || len(body.Action) == 0 || op == "run" && (!api.ValidUUID(body.ID) || body.CWD == "") ||
			op != "run" && body.ID != "" || op != "save" && len(body.Previous) != 0 {
			writeError(w, errorInvalidRequest)
			return
		}
		for _, owner := range []*string{body.SetupOwner, body.SettleOwner} {
			if owner != nil && (op != "save" && op != "import" || *owner != "" && !api.ValidUUID(*owner)) {
				writeError(w, errorInvalidRequest)
				return
			}
		}
		req = body
	}
	view, err := g.sessions.ProjectActions(r.Context(), thread, op, req)
	switch {
	case err == nil:
		writeJSONWithin(w, http.StatusOK, view, api.ReviewResponseLimit, &errorInternal)
	case errors.Is(err, sessions.ErrProjectAction):
		writeError(w, apiError{api.Error{Code: "ProjectActionChanged", Message: err.Error()}, http.StatusConflict})
	default:
		failure := apiError{api.Error{Code: "ProjectActionUnavailable", Message: err.Error()}, http.StatusConflict}
		if op != "inspect" {
			failure.Dispatch = "unknown"
		}
		writeError(w, failure)
	}
}
