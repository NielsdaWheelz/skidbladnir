package gateway

import (
	"errors"
	"net/http"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func reviewError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, managedworker.ErrPassageProtocol):
		writeError(w, errorPassageWorkerMismatch)
	case errors.Is(err, review.ErrInvalid):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, review.ErrOversize):
		writeError(w, errorRequestTooLarge)
	case errors.Is(err, review.ErrMissing):
		writeError(w, apiError{api.Error{Code: "ReviewNotFound", Message: "the requested review item is unavailable."}, http.StatusNotFound})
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
	writeJSONWithin(w, http.StatusOK, result, api.ReviewResponseLimit, &failure)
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
	handle("PUT /v1/sessions/{session}/managed/editor/{editId}", g.reviewEditor)
	handle("DELETE /v1/sessions/{session}/managed/pending/{id}", g.cancelManagedPending)
	handle("PUT /v1/sessions/{session}/managed/interactions/{id}/answer", g.reviewInteraction)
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
	handle("PUT /v1/review-input/{a}/discard", g.discardReviewInput)
	handle("GET /v1/review-asides/{s}", g.reviewAsideLaunch)
	handle("PUT /v1/review-asides/{s}", g.reviewAsideLaunch)
	handle("GET /v1/reviews/{r}/asides/{s}/turns/{a}", g.reviewAsideTurn)
	handle("PUT /v1/reviews/{r}/asides/{s}/turns/{a}", putAsideTurn(g.reviews.ReserveAside))
	handle("PUT /v1/reviews/{r}/asides/{s}/turns/{a}/binding", putAsideTurn(g.reviews.BindAside))
	handle("PUT /v1/reviews/{r}/asides/{s}/turns/{a}/receipt", putAsideTurn(g.reviews.AsideReceipt))
	handle("POST /v1/reviews/{r}/asides/{s}/turns/{a}/stop", g.reviewAsideStop)
	handle("POST /v1/review-input/{a}/stop", g.reviewInputStop)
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
		reviewResult(w, out, err)
		return
	}
	req, ok := decodeJSON[api.ReviewDeliveryRequest](w, r)
	if !ok {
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
