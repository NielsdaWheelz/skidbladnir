package gateway

import (
	"errors"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) mcpApp(w http.ResponseWriter, r *http.Request) {
	thread, id := r.PathValue("thread"), r.PathValue("id")
	if !api.ValidUUID(thread) || !api.ValidSHA256(id) {
		writeError(w, errorInvalidRequest)
		return
	}
	request, ok := decodeJSON[api.MCPAppRequest](w, r)
	if !ok {
		return
	}
	if !request.Valid() {
		writeError(w, errorInvalidRequest)
		return
	}
	state, result, err := g.sessions.MCPApp(r.Context(), thread, id, request)
	switch {
	case err == nil && state == "ok" && len(result) != 0:
		writeJSON(w, http.StatusOK, result, nil)
	case state == "missing" || errors.Is(err, sessions.ErrConversationDeleted):
		writeError(w, apiError{api.Error{Code: "MCPAppNotFound", Message: "this saved tool call has no app here."}, http.StatusNotFound})
	case state == "stopped":
		writeError(w, apiError{api.Error{Code: "MCPAppStopped", Message: "the app's originating session is not running."}, http.StatusConflict})
	case state == "denied":
		writeError(w, apiError{api.Error{Code: "MCPAppDenied", Message: "the originating server did not grant this app request."}, http.StatusForbidden})
	case state == "invalid":
		writeError(w, errorInvalidRequest)
	default:
		writeError(w, apiError{api.Error{Code: "MCPAppUnavailable", Message: "the selected app request is unavailable."}, http.StatusConflict})
	}
}
