package gateway

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func (gateway *Gateway) readCheckout(writer http.ResponseWriter, request *http.Request) {
	id := request.PathValue("tmuxId")
	if !tmux.ValidID(id, '$') {
		writeError(writer, errorInvalidRequest)
		return
	}
	target, ok := decodeJSON[sessions.TerminalTarget](writer, request)
	if !ok {
		return
	}
	if target.IdentityToken == "" || !tmux.ValidID(target.PaneID, '%') {
		writeError(writer, errorInvalidRequest)
		return
	}
	target.TmuxID = id
	ctx, cancel := context.WithTimeout(request.Context(), 3*time.Second)
	defer cancel()
	session, err := gateway.sessions.ResolveTerminal(ctx, target)
	var report checkout.Report
	if err == nil {
		report, err = gateway.checkout.Read(ctx, session.CWD, func(ctx context.Context) ([]checkout.Standing, error) {
			inventory, err := gateway.sessions.List(ctx)
			if err != nil {
				return nil, err
			}
			listed := false
			var others []checkout.Standing
			for _, row := range inventory.Sessions {
				if row.TmuxID == id {
					listed = row.IdentityToken == target.IdentityToken
					continue
				}
				others = append(others, checkout.Standing{Ref: api.SessionRef{Machine: gateway.machine.String(), TmuxID: row.TmuxID, IdentityToken: row.IdentityToken}, Folder: row.CWD})
			}
			if !listed {
				return nil, &sessions.Error{Code: sessions.ErrorSessionIdentityMismatch}
			}
			return others, nil
		})
	}
	switch {
	case errors.Is(err, checkout.ErrNoGit), errors.Is(err, checkout.ErrSlow), errors.Is(err, checkout.ErrFolder), errors.Is(err, checkout.ErrGit):
		failure := errorCheckoutUnavailable
		failure.Message = err.Error()
		writeError(writer, failure)
	case err != nil:
		writeError(writer, terminalFailure(err))
	default:
		writeJSON(writer, http.StatusOK, report, &errorInternal)
	}
}
