package gateway

import (
	"context"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func (gateway *Gateway) observeSession(w http.ResponseWriter, r *http.Request) {
	body, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	var in api.SessionObservationRequest
	err := strictjson.Decode(body, &in)
	target := in.Target
	if err != nil || !sessions.ValidSessionRef(target.SessionRef(gateway.machine.String())) ||
		target.ConversationID != "" && (target.PaneID != "" || target.Root != "" || in.Generation != "") ||
		target.ConversationID == "" && !tmux.ValidID(target.PaneID, '%') ||
		in.Generation != "" && (!api.ValidUUID(in.Generation) || target.Root != "") {
		writeError(w, apiError{api.Error{Code: "SessionObservationInvalid", Message: "Select an exact session to observe."}, http.StatusBadRequest})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	session, err := gateway.sessions.ObserveSession(ctx, target)
	if err != nil {
		writeError(w, terminalFailure(err))
		return
	}
	observedAt := time.Now().UTC()
	row := apiSession(gateway.agents.EnrichCreated(ctx, session), r.Header.Get(api.StatusProtocolHeader))
	if !in.Matches(row) {
		writeError(w, errorTerminalTargetChanged)
		return
	}
	if session.TmuxID != "" {
		if err := gateway.sessions.ResolveSession(ctx, session.TmuxID, session.IdentityToken); err != nil {
			writeError(w, terminalFailure(err))
			return
		}
	}
	writeJSON(w, http.StatusOK, api.ObservedSession{ObservedAt: observedAt, Session: row}, nil)
}
