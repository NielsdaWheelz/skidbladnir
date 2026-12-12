package gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

var errAnswerUnavailable = errors.New("answering is unavailable for this provider build and profile")
var errAntigravityAccountUnverified = errors.New("unattended antigravity requires a verified account")

func reviewError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, review.ErrAsideBirthRetired):
		w.(*trackedResponseWriter).dispatch = "not_sent"
		writeError(w, errorLifecycleVersion)
	case errors.Is(err, managedworker.ErrPassageProtocol):
		writeError(w, errorPassageWorkerMismatch)
	case errors.Is(err, managedworker.ErrSessionProtocol):
		writeError(w, errorManagedSessionProtocol)
	case errors.Is(err, managedworker.ErrAttachmentUnavailable):
		writeError(w, apiError{api.Error{Code: "ReviewAttachmentsUnavailable", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, review.ErrSessionUsage):
		writeError(w, apiError{api.Error{Code: "UseSessionUsageLimits", Message: err.Error()}, http.StatusUnprocessableEntity})
	case errors.Is(err, review.ErrFeedbackConsent):
		writeError(w, apiError{api.Error{Code: "FeedbackConsentRequired", Message: err.Error()}, http.StatusUnprocessableEntity})
	case errors.Is(err, review.ErrGoalResult):
		writeError(w, apiError{api.Error{Code: "ObserveGoalControl", Message: err.Error()}, http.StatusUnprocessableEntity})
	case errors.Is(err, review.ErrDeliveryUnknown):
		w.(*trackedResponseWriter).dispatch = "unknown"
		writeError(w, apiError{api.Error{Code: "ReviewDeliveryUnknown", Message: err.Error()}, http.StatusBadGateway})
	case errors.Is(err, errAnswerUnavailable):
		writeError(w, apiError{api.Error{Code: "ReviewAnswerUnavailable", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, errAntigravityAccountUnverified):
		writeError(w, apiError{api.Error{Code: "AccountUnverified", Message: err.Error(), Dispatch: "not_sent"}, http.StatusConflict})
	case errors.Is(err, review.ErrInvalid):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, review.ErrOversize):
		writeError(w, errorRequestTooLarge)
	case errors.Is(err, review.ErrReattachImage):
		writeError(w, apiError{api.Error{Code: "ReviewAttachmentReattach", Message: err.Error()}, http.StatusUnprocessableEntity})
	case errors.Is(err, review.ErrFilePreview):
		writeError(w, apiError{api.Error{Code: "FilePreviewUnavailable", Message: err.Error()}, http.StatusUnprocessableEntity})
	case errors.Is(err, review.ErrContextStageMissing):
		writeError(w, apiError{api.Error{Code: "ReviewContextStageMissing", Message: err.Error(), Dispatch: "not_sent"}, http.StatusConflict})
	case errors.Is(err, review.ErrMissing):
		writeError(w, apiError{api.Error{Code: "ReviewNotFound", Message: "the requested review item is unavailable."}, http.StatusNotFound})
	case errors.Is(err, review.ErrResultPending):
		writeError(w, apiError{api.Error{Code: "JobPending", Message: "The review action has no saved outcome yet."}, http.StatusRequestTimeout})
	case errors.Is(err, review.ErrResultAcknowledged):
		writeError(w, apiError{api.Error{Code: "JobAcknowledged", Message: "The requester has already acknowledged that result."}, http.StatusGone})
	case errors.Is(err, review.ErrReturnPending):
		writeError(w, apiError{api.Error{Code: "return_pending", Message: "the requested return still awaits destination custody"}, http.StatusConflict})
	case errors.Is(err, review.ErrStale):
		writeError(w, apiError{api.Error{Code: "ReviewStale", Message: "review changed. reopen to see its current state."}, http.StatusConflict})
	default:
		writeError(w, errorInternal)
	}
}

func reviewResult(w http.ResponseWriter, result any, err error) {
	if err != nil {
		reviewError(w, err)
		return
	}
	failure := apiError{api.Error{Code: "ReviewResponseTooLarge", Message: "the review response exceeds the read limit."}, http.StatusRequestEntityTooLarge}
	limit := api.ReviewResponseLimit
	switch result.(type) {
	case api.ReviewDelivery:
		limit = api.ReviewDeliveryResponseLimit
	case api.AgentDelegation, api.ReviewEditorResult, api.ReviewPage, api.ReviewInputHistory:
		limit = api.PromptResponseLimit
	}
	writeJSONWithin(w, http.StatusOK, result, limit, &failure)
}

func requireManagedReviewProtocol(w http.ResponseWriter, protocol string) bool {
	if protocol == api.ManagedSessionProtocol {
		return true
	}
	reviewError(w, managedworker.ErrSessionProtocol)
	return false
}

// The review collection and input routes share canonical path identities. All
// their non-GET handlers admit mutations with a default not_sent dispatch.

func (g *Gateway) registerReviewRoutes() {
	register := func(pattern string, next http.HandlerFunc, acceptsQuery bool) {
		admitted := func(w http.ResponseWriter, r *http.Request) {
			versions := r.Header.Values(api.PassageProtocolHeader)
			if len(versions) != 1 || versions[0] != api.PassageProtocol {
				writeError(w, errorPassageClientMismatch)
				return
			}
			if h := r.PathValue("r"); h != "" && !api.ValidSessionHandle(h) {
				reviewError(w, review.ErrInvalid)
				return
			}
			for _, slot := range [...]string{"s", "a"} {
				if id := r.PathValue(slot); id != "" {
					if !api.ValidUUID(id) {
						reviewError(w, review.ErrInvalid)
						return
					}
				}
			}
			if r.Method == http.MethodGet && r.ContentLength != 0 {
				reviewError(w, review.ErrInvalid)
				return
			}
			next(w, r)
		}
		g.routes.Handle(pattern, endpoint{HandlerFunc: admitted, notSent: !strings.HasPrefix(pattern, "GET "), query: acceptsQuery})
	}
	handle := func(pattern string, next http.HandlerFunc) { register(pattern, next, false) }
	query := func(pattern string, next http.HandlerFunc) { register(pattern, next, true) }
	handle("GET /v1/sessions/{session}/managed/inspect", g.inspectManaged)
	handle("POST "+api.ReviewFocusPath, g.reviewFocus)
	handle("POST /v1/review-thread-references", g.reviewThreadReferences)
	handle("POST /v1/review-pull-requests", g.reviewPullRequests)
	handle("POST /v1/review-inputs/{action}/thread-references/{context}", g.readAttachedThread)
	handle("POST "+api.HostThreadReferencesPath, g.hostThreadReferences)
	handle("POST "+api.ReviewInputHistoryPath, g.reviewInputHistory)
	handle("POST "+api.ReviewWorkspacePath, g.reviewWorkspace)
	handle("POST "+api.ReviewFeedbackPath, g.reviewFeedback)
	handle("POST /v1/reviews/{r}/shell-blocks", func(w http.ResponseWriter, _ *http.Request) {
		w.(*trackedResponseWriter).dispatch = "not_sent"
		writeError(w, errorLifecycleVersion)
	})
	g.routes.HandleFunc("GET /v2/review-shells/{op}", g.reviewedShell)
	g.routes.HandleFunc("PUT /v2/review-shells/{op}", g.reviewedShell)
	handle("PUT /v1/sessions/{session}/managed/editor/{editId}", g.reviewEditor)
	handle("POST /v1/sessions/{session}/managed/editor/{editId}/receipt", g.reviewEditor)
	handle("DELETE /v1/sessions/{session}/managed/pending/{id}", g.cancelManagedPending)
	handle("POST "+api.RequestAnswerPath, g.requestAnswer)
	handle("POST "+api.RequestObservePath, g.requestObserve)
	handle("PUT "+api.MessageQuestionAnswerPath, g.answerMessageQuestion)
	handle("POST "+api.MessageQuestionAnswerPath, g.observeMessageQuestion)
	handle("POST /v1/review-bindings", g.reviewBindings)
	handle("PUT /v1/review-context/{a}", g.reviewContext)
	query("GET /v1/review-context/{a}", g.reviewContext)
	query("GET /v1/review-models/{profile}", g.reviewModels)
	handle("DELETE /v1/review-context/{a}", g.reviewContext)
	query("PUT /v1/review-asides/{s}/input/{a}", g.reviewAsideInput)
	handle("DELETE /v1/review-asides/{s}/input/{a}", g.reviewAsideInput)
	handle("GET /v1/reviews/{r}/deliveries/{a}", g.reviewDelivery)
	handle("PUT /v1/reviews/{r}/deliveries/{a}", g.reviewDelivery)
	handle("GET /v1/review-input/{a}", g.reviewInput)
	handle("PUT /v1/review-input/{a}", g.reviewInput)
	query("PUT /v1/review-input/{a}/attachments/{index}", g.reviewAttachment)
	handle("PUT /v1/review-input/{a}/discard", g.discardReviewInput)
	handle("GET /v2/review-asides/{s}", g.observeReviewAside)
	handle("PUT /v2/review-asides/{op}", g.putReviewAside)
	for _, method := range []string{"GET", "PUT"} {
		handle(method+" /v1/review-asides/{s}", func(w http.ResponseWriter, _ *http.Request) {
			writeError(w, errorLifecycleVersion)
		})
	}
	handle("GET /v1/reviews/{r}/asides/{s}/turns/{a}", g.reviewAsideTurn)
	handle("PUT /v1/reviews/{r}/asides/{s}/turns/{a}", putAsideTurn(
		func(in api.ReviewAsideTurnRequest) string { return in.SessionProtocol },
		func(handle, aside, action string, in api.ReviewAsideTurnRequest) (api.ReviewAsideTurn, error) {
			if in.Context == nil || !g.contextHome(in.Context.Destination) {
				return api.ReviewAsideTurn{}, review.ErrStale
			}
			return g.reviews.ReserveAside(handle, aside, action, in)
		},
	))
	handle("PUT /v1/reviews/{r}/asides/{s}/turns/{a}/binding", putAsideTurn(
		func(in api.ReviewAsideBinding) string { return in.SessionProtocol },
		g.reviews.BindAside,
	))
	handle("PUT /v1/reviews/{r}/asides/{s}/turns/{a}/receipt", putAsideTurn(
		func(in api.ReviewAsideReceiptRequest) string { return in.SessionProtocol },
		func(h, s, a string, in api.ReviewAsideReceiptRequest) (api.ReviewAsideTurn, error) {
			return g.reviews.AsideReceipt(h, s, a, in.ReviewReceipt)
		},
	))
	query("GET /v1/review-input/{a}/result", g.reviewInputResult)
	handle("DELETE /v1/review-input/{a}/result", g.reviewInputResult)
	query("GET /v1/reviews/{r}/asides/{s}/turns/{a}/result", g.reviewAsideResult)
	query("PUT /v1/reviews/{r}/asides/{s}/turns/{a}/result", g.reviewAsideResult)
}

func (g *Gateway) reviewDelivery(w http.ResponseWriter, r *http.Request) {
	h, id := r.PathValue("r"), r.PathValue("a")
	if r.Method == http.MethodGet {
		out, err := g.reviews.Delivery(h, id)
		if err == nil && (out.Input.Scope == "main" || out.Input.Scope == "note") {
			if receipt, observeErr := g.currentReviewInput(r.Context(), id, false); observeErr == nil {
				if storeErr := g.reviews.Receipt(h, id, receipt); storeErr == nil {
					out.Receipt = &receipt
				}
			}
		}
		g.reviews.ProjectQueueRecovery(&out)
		reviewResult(w, out, err)
		return
	}
	req, ok := decodeJSON[api.ReviewDeliveryRequest](w, r)
	if !ok {
		return
	}
	if req.Orchestration != nil {
		if !requireOrchestrationProtocol(w, r) {
			return
		}
		if req.Orchestration.Notice != nil {
			reviewError(w, review.ErrInvalid)
			return
		}
		exact := req.Orchestration
		if exact.Origin != nil && (req.OrchestrationCaller == nil || !g.verifyOrchestrationSender(r,
			api.OrchestrationSender{Address: *exact.Origin, Incarnation: exact.OriginIncarnation, Turn: exact.OriginTurn}, *req.OrchestrationCaller)) ||
			exact.Origin == nil && (exact.Return || exact.OriginIncarnation != "" || exact.OriginTurn != nil || req.OrchestrationCaller != nil) {
			reviewError(w, review.ErrInvalid)
			return
		}
		if g.lifecycle == nil || req.Orchestration.Key.Incarnation != g.lifecycle.Incarnation() {
			reviewError(w, review.ErrStale)
			return
		}
		req.OrchestrationClaimant = g.lifecycleOwner(r)
	}
	req.OrchestrationCaller = nil
	if req.Automatic != "" || len(req.OutputSchema) != 0 || req.Composer && req.PeerOrigin != nil {
		writeError(w, errorInvalidRequest)
		return
	}
	device, _ := r.Context().Value(deviceContextKey{}).(string)
	if _, err := g.submitManagedDelivery(r.Context(), h, id, device, req); err != nil {
		reviewError(w, err)
		return
	}
	out, err := g.reviews.Delivery(h, id)
	reviewResult(w, out, err)
}

func (g *Gateway) managedInspection(parent context.Context, thread string) (api.Inspect, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	live, err := g.lifecycle.ManageTarget(ctx, thread)
	binding, ok := live.Binding.(api.ManagedBinding)
	if err != nil || !ok {
		return api.Inspect{}, review.ErrStale
	}
	session, err := g.boundManagedSession(ctx, live, binding)
	if err != nil {
		return api.Inspect{}, err
	}
	out, err := g.agents.ManagedInspect(ctx, session, binding, g.machine.String())
	if err != nil {
		return api.Inspect{}, err
	}
	current, err := g.lifecycle.Target(ctx, live.Address.Instance)
	if err != nil || current != live {
		return api.Inspect{}, review.ErrStale
	}
	return out, nil
}

func (g *Gateway) inspectManaged(w http.ResponseWriter, r *http.Request) {
	thread := r.PathValue("session")
	if !api.ValidUUID(thread) {
		writeError(w, errorInvalidRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	inspected, err := g.managedInspection(ctx, thread)
	switch {
	case errors.Is(err, managedworker.ErrSessionProtocol):
		writeError(w, errorManagedSessionProtocol)
	case err != nil:
		writeError(w, errorReviewSourceOffline)
	default:
		if err := g.supplementReviewControls(ctx, inspected.Review); err != nil {
			reviewError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, inspected, nil)
	}
}
