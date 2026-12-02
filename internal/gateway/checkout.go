package gateway

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func (gateway *Gateway) readCheckout(writer http.ResponseWriter, request *http.Request) {
	target, ok := decodeJSON[sessions.TerminalTarget](writer, request)
	if !ok {
		return
	}
	target.TmuxID = request.PathValue("tmuxId")
	if !validCheckoutTarget(target) {
		writeError(writer, errorInvalidRequest)
		return
	}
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
				if row.TmuxID == target.TmuxID {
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
	if err != nil {
		writeError(writer, checkoutFailure(err))
		return
	}
	gateway.checkoutActions.Read(ctx, gateway.checkout, &report, gateway.checkoutProfile(session))
	if session.Connection != nil || session.ForegroundFailed() {
		report.BlockActions("session unavailable")
	}
	writeJSON(writer, http.StatusOK, report, &errorInternal)
}

func (gateway *Gateway) startCheckoutSteps(writer http.ResponseWriter, request *http.Request) {
	body, ok := decodeJSON[api.CheckoutStepsRequest](writer, request)
	if !ok {
		return
	}
	target := sessions.TerminalTarget{TmuxID: request.PathValue("tmuxId"), IdentityToken: body.IdentityToken, PaneID: body.PaneID}
	if !validCheckoutTarget(target) || body.Worktree == "" || body.Branch == "" || len(body.Steps) != 1 {
		writeError(writer, errorInvalidRequest)
		return
	}
	step := body.Steps[0]
	if (step == "pr") != (body.PullRequestTarget != "") {
		writeError(writer, errorInvalidRequest)
		return
	}
	ctx, cancel := context.WithTimeout(request.Context(), 3*time.Second)
	defer cancel()
	before, err := gateway.sessions.ResolveTerminal(ctx, target)
	if err != nil {
		writeError(writer, checkoutFailure(err))
		return
	}
	if before.Connection != nil || before.ForegroundFailed() {
		writeError(writer, checkoutFailure(checkout.ErrChanged))
		return
	}
	report, err := gateway.checkout.Read(ctx, before.CWD, nil)
	if err != nil {
		writeError(writer, checkoutFailure(err))
		return
	}
	if report.Repository == nil || report.Folder != body.Worktree || report.Repository.Branch != body.Branch {
		writeError(writer, checkoutFailure(checkout.ErrChanged))
		return
	}
	profile := gateway.checkoutProfile(before)
	gateway.checkoutActions.Read(ctx, gateway.checkout, &report, profile)
	if step == "pr" && report.PullRequestTarget != body.PullRequestTarget {
		writeError(writer, checkoutFailure(checkout.ErrChanged))
		return
	}
	after, err := gateway.sessions.ResolveTerminal(ctx, target)
	if err == nil && (after.CWD != before.CWD || after.Connection != nil ||
		after.ForegroundFailed() || gateway.checkoutProfile(after) != profile) {
		err = checkout.ErrChanged
	}
	if err == nil {
		err = gateway.checkoutActions.Start(ctx, gateway.checkout, report, profile, step)
	}
	if err != nil {
		writeError(writer, checkoutFailure(err))
		return
	}
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(http.StatusNoContent)
}

func validCheckoutTarget(target sessions.TerminalTarget) bool {
	return target.IdentityToken != "" && tmux.ValidID(target.TmuxID, '$') && tmux.ValidID(target.PaneID, '%')
}

func (gateway *Gateway) checkoutProfile(session sessions.Session) agentruntime.Profile {
	key := session.LaunchProfile
	if session.Agent != nil {
		key = session.Agent.Profile
	}
	profile, _ := gateway.sessions.Profile(key)
	return profile
}

func checkoutFailure(err error) apiError {
	switch {
	case errors.Is(err, checkout.ErrChanged):
		return apiError{api.Error{Code: "CheckoutChanged", Message: err.Error()}, http.StatusConflict}
	case errors.Is(err, checkout.ErrBusy):
		return apiError{api.Error{Code: "CheckoutBusy", Message: err.Error()}, http.StatusConflict}
	case errors.Is(err, checkout.ErrNoGit), errors.Is(err, checkout.ErrSlow), errors.Is(err, checkout.ErrFolder), errors.Is(err, checkout.ErrGit):
		failure := errorCheckoutUnavailable
		failure.Message = err.Error()
		return failure
	default:
		return terminalFailure(err)
	}
}
