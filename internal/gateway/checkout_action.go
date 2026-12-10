package gateway

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (g *Gateway) checkoutAuthority(r *http.Request, in api.CheckoutEnvelope) bool {
	caps := g.lifecycle.Capabilities()
	return r.PathValue("instance") == string(in.Target.Address.Instance) && in.Target.Valid() &&
		in.Incarnation == caps.StoreIncarnation && in.Target.Address.Host == caps.Host && in.Target.Address.Enrollment == caps.Enrollment
}

func (g *Gateway) startCheckoutAction(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.CheckoutEnvelope](w, r)
	if !ok {
		return
	}
	command, ok := api.DecodeCheckoutAction(in.Request)
	if !ok {
		writeError(w, errorInvalidRequest)
		return
	}
	action := command.Scope()
	result := api.CheckoutReceipt{Incarnation: in.Incarnation, Target: in.Target, ID: action.ID, Worktree: action.Key.Worktree}
	refuse := func(reason string) {
		result.Phase, result.Reason = api.CheckoutRefused, reason
		writeJSON(w, http.StatusConflict, result, nil)
	}
	if !g.checkoutAuthority(r, in) {
		refuse(api.CheckoutSubjectChanged)
		return
	}
	request, canCreate := command.(api.CheckoutCreatePRRequest)
	if !canCreate {
		reason := api.CheckoutUnbound
		if action.Verb == api.CheckoutPush {
			reason = api.CheckoutUnboundPush
		}
		refuse(reason)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	session, err := g.checkoutSession(ctx, in.Incarnation, in.Target)
	if err != nil && !errors.Is(err, checkout.ErrChanged) || session.ActiveProcessFailed() {
		refuse(api.CheckoutReadUnavailable)
		return
	}
	if err != nil || session.Connection != nil {
		refuse(api.CheckoutSubjectChanged)
		return
	}
	profile := g.checkoutProfile(session)
	report, err := g.checkout.Core(ctx, session.CWD)
	if err != nil {
		refuse(api.CheckoutReadUnavailable)
		return
	}
	if report.Key() != action.Key {
		refuse(api.CheckoutSubjectChanged)
		return
	}
	if ready, err := g.checkout.Review(ctx, &report, profile); !ready || err != nil {
		refuse(api.CheckoutReadUnavailable)
		return
	}
	if report.Run != nil || report.PullRequestOutcomeUnknown {
		refuse(api.CheckoutAwaitingResult)
		return
	}
	after, err := g.checkoutSession(ctx, in.Incarnation, in.Target)
	if err != nil && !errors.Is(err, checkout.ErrChanged) {
		refuse(api.CheckoutReadUnavailable)
		return
	}
	if err != nil || after.CWD != session.CWD || after.Connection != nil || after.ActiveProcessFailed() ||
		g.checkoutProfile(after) != profile || report.ReviewCommand == nil || *report.ReviewCommand != request.Review {
		refuse(api.CheckoutSubjectChanged)
		return
	}
	if reason := g.checkout.StartPullRequest(ctx, report, profile, result); reason != "" {
		refuse(reason)
		return
	}
	result.Phase = api.CheckoutAccepted
	writeJSON(w, http.StatusAccepted, result, nil)
}

func (g *Gateway) readCheckoutRun(w http.ResponseWriter, r *http.Request, in api.CheckoutEnvelope) {
	var req api.CheckoutRunRequest
	if strictjson.Decode(in.Request, &req) != nil || !req.Valid() {
		writeError(w, errorInvalidRequest)
		return
	}
	if !g.checkoutAuthority(r, in) {
		writeError(w, checkoutFailure(checkout.ErrChanged))
		return
	}
	result := api.CheckoutReceipt{Incarnation: in.Incarnation, Target: in.Target, ID: req.ID, Worktree: req.Worktree}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, g.checkout.ObserveAction(ctx, result, req.Reconcile), nil)
}
