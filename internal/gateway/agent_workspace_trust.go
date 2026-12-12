package gateway

import (
	"errors"
	"net/http"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) inspectWorkspaceTrust(w http.ResponseWriter, r *http.Request) {
	input, ok := decodeJSON[api.AgentWorkspaceTrustInspect](w, r)
	if ok {
		result, err := g.sessions.InspectWorkspaceTrust(r.Context(), input)
		writeWorkspaceTrust(w, result, err)
	}
}

func (g *Gateway) inspectWorktreeTrust(w http.ResponseWriter, r *http.Request) {
	input, ok := decodeJSON[api.AgentWorktreeTrustInspect](w, r)
	if ok {
		result, err := g.sessions.InspectWorktreeTrust(r.Context(), input)
		writeWorkspaceTrust(w, result, err)
	}
}

func (g *Gateway) grantWorkspaceTrust(w http.ResponseWriter, r *http.Request) {
	input, ok := decodeJSON[api.AgentWorkspaceTrustGrant](w, r)
	if ok {
		result, err := g.sessions.GrantWorkspaceTrust(r.Context(), r.PathValue("id"), input)
		writeWorkspaceTrust(w, result, err)
	}
}

func (g *Gateway) observeWorkspaceTrust(w http.ResponseWriter, r *http.Request) {
	result, err := g.sessions.ObserveWorkspaceTrust(r.Context(), r.PathValue("id"))
	writeWorkspaceTrust(w, result, err)
}

func writeWorkspaceTrust(w http.ResponseWriter, value any, err error) {
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, value, nil)
	case errors.Is(err, sessions.ErrWorkspaceTrustInvalid):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, sessions.ErrWorkspaceTrustConflict):
		writeError(w, apiError{api.Error{Code: "WorkspaceTrustConflict", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, os.ErrNotExist):
		writeError(w, apiError{api.Error{Code: "WorkspaceTrustNotFound", Message: "no workspace trust decision with that id is recorded here."}, http.StatusNotFound})
	case errors.Is(err, sessions.ErrWorkspaceTrustUnavailable):
		writeError(w, apiError{api.Error{Code: "WorkspaceTrustUnavailable", Message: err.Error()}, http.StatusServiceUnavailable})
	case errors.Is(err, sessions.ErrAgentLaunchProtocol):
		writeError(w, apiError{api.Error{Code: "AgentSessionProtocolMismatch", Message: "update the client, gateway and managed worker to approve a workspace."}, http.StatusConflict})
	default:
		failure := errorInternal
		failure.Dispatch = "unknown"
		writeError(w, failure)
	}
}
