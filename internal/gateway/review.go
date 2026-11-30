package gateway

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func reviewError(w http.ResponseWriter, err error) {
	var conflict review.RevisionConflict
	switch {
	case errors.As(err, &conflict):
		tracked := w.(*trackedResponseWriter)
		tracked.errorCode = "ReviewStale"
		writeJSON(w, http.StatusConflict, struct {
			api.Error
			CurrentRevision int `json:"currentRevision"`
		}{api.Error{Code: "ReviewStale", Message: "passage changed. reopen to compare your note.", Dispatch: tracked.dispatch}, conflict.Current}, nil)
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

// Only detail pages accept retained mark revisions. A missing or outdated
// revision changes the bytes returned for that mark, never its state or order.
func reviewCursor(r *http.Request, known map[string]int) (string, error) {
	if r.URL.RawQuery == "" {
		return "", nil
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || len(query) == 0 {
		return "", review.ErrInvalid
	}
	for name, values := range query {
		if len(values) != 1 || values[0] == "" {
			return "", review.ErrInvalid
		}
		switch name {
		case "cursor":
		case "known":
			if known == nil {
				return "", review.ErrInvalid
			}
			for token := range strings.SplitSeq(values[0], ",") {
				id, number, _ := strings.Cut(token, ".")
				revision, err := strconv.Atoi(number)
				if !api.ValidUUID(id) || err != nil || revision < 1 || strconv.Itoa(revision) != number ||
					known[id] != 0 || len(known) >= api.ReviewPageEntries {
					return "", review.ErrInvalid
				}
				known[id] = revision
			}
		default:
			return "", review.ErrInvalid
		}
	}
	return query.Get("cursor"), nil
}

func (g *Gateway) listReviews(w http.ResponseWriter, r *http.Request) {
	cursor, err := reviewCursor(r, nil)
	if err != nil || r.ContentLength != 0 {
		reviewError(w, review.ErrInvalid)
		return
	}
	out, err := g.reviews.List(cursor)
	reviewResult(w, out, err)
}

// The review collection and input routes share canonical path identities. All
// their non-GET handlers admit mutations with a default not_sent dispatch.
func (g *Gateway) registerReviewRoutes() {
	register := func(pattern string, next http.HandlerFunc, acceptsQuery bool) {
		admitted := func(w http.ResponseWriter, r *http.Request) {
			if h := r.PathValue("r"); h != "" && !api.ValidSessionHandle(h) {
				reviewError(w, review.ErrInvalid)
				return
			}
			for _, slot := range [...]string{"m", "s", "a"} {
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
	query("GET /v1/reviews/{r}", g.reviewDetail)
	handle("DELETE /v1/reviews/{r}", g.reviewDetail)
	handle("GET /v1/reviews/{r}/marks/{m}", g.reviewMark)
	handle("PUT /v1/reviews/{r}/marks/{m}", g.reviewMark)
	handle("DELETE /v1/reviews/{r}/marks/{m}", g.reviewMark)
	handle("GET /v1/reviews/{r}/deliveries/{a}", g.reviewDelivery)
	handle("PUT /v1/reviews/{r}/deliveries/{a}", g.reviewDelivery)
	handle("PUT /v1/reviews/{r}/receipts/{a}", g.reviewReceipt)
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

func (g *Gateway) reviewDetail(w http.ResponseWriter, r *http.Request) {
	h := r.PathValue("r")
	if r.Method == http.MethodDelete {
		if r.ContentLength != 0 {
			reviewError(w, review.ErrInvalid)
			return
		}
		if err := g.reviews.Delete(h); err != nil {
			reviewError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	known := make(map[string]int)
	cursor, err := reviewCursor(r, known)
	if err != nil {
		reviewError(w, err)
		return
	}
	out, err := g.reviews.Detail(h, cursor, known)
	reviewResult(w, out, err)
}

func (g *Gateway) reviewMark(w http.ResponseWriter, r *http.Request) {
	h, id := r.PathValue("r"), r.PathValue("m")
	switch r.Method {
	case http.MethodGet:
		out, err := g.reviews.Mark(h, id)
		reviewResult(w, out, err)
	case http.MethodPut:
		req, ok := decodeJSON[api.ReviewMarkEdit](w, r)
		if !ok {
			return
		}
		out, err := g.reviews.Keep(h, id, req)
		reviewResult(w, out, err)
	case http.MethodDelete:
		req, ok := decodeJSON[api.ReviewExpectedRevision](w, r)
		if !ok {
			return
		}
		if err := g.reviews.DeleteMark(h, id, req.ExpectedRevision); err != nil {
			reviewError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func (g *Gateway) reviewDelivery(w http.ResponseWriter, r *http.Request) {
	h, id := r.PathValue("r"), r.PathValue("a")
	if r.Method == http.MethodGet {
		out, err := g.reviews.Delivery(h, id)
		reviewResult(w, out, err)
		return
	}
	req, ok := decodeJSON[api.ReviewDeliveryRequest](w, r)
	if !ok {
		return
	}
	out, err := g.reviews.Reserve(h, id, r.Context().Value(deviceContextKey{}).(string), req)
	reviewResult(w, out, err)
}

func (g *Gateway) reviewReceipt(w http.ResponseWriter, r *http.Request) {
	req, ok := decodeJSON[api.ReviewReceipt](w, r)
	if !ok {
		return
	}
	err := g.reviews.Receipt(r.PathValue("r"), r.PathValue("a"), req)
	reviewResult(w, req, err)
}
