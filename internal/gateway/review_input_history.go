package gateway

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func (g *Gateway) reviewInputHistory(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewInputHistoryQuery](w, r)
	if !ok || !requireManagedReviewProtocol(w, in.SessionProtocol) {
		return
	}
	if !api.ValidUUID(in.Epoch) || len(in.Query) > api.ReviewInputHistoryQueryLimit || strings.ContainsRune(in.Query, 0) ||
		in.Scope != "" && (in.Target.Foreground.Provider != "Claude" || in.Scope != "project" && in.Scope != "session") {
		reviewError(w, review.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	socket, err := g.managedActor(ctx, in.Target)
	if err != nil {
		reviewError(w, err)
		return
	}
	out, err := managedworker.Call(ctx, socket, managedworker.Request{
		Op: "review-input-history", Thread: in.Target.Thread, Epoch: in.Epoch,
		SessionProtocol: in.SessionProtocol, Query: &in.Query, Scope: in.Scope,
	})
	if err != nil || out.State == "unavailable" {
		reviewError(w, review.ErrMissing)
		return
	}
	if out.State != "ready" || out.Thread != in.Target.Thread || out.Epoch != in.Epoch || out.Entries == nil {
		reviewError(w, review.ErrStale)
		return
	}
	if len(out.Entries) > 16 {
		reviewError(w, review.ErrOversize)
		return
	}
	for _, entry := range out.Entries {
		if entry.Text == "" || len(entry.Text) > api.ReviewTextLimit || len(entry.Unavailable) > 256 ||
			review.ValidateSegments([]api.ReviewSegment{{Text: &entry.Text}}) != nil {
			reviewError(w, review.ErrInvalid)
			return
		}
	}
	current, err := g.managedActor(ctx, in.Target)
	if err != nil || current != socket {
		reviewError(w, review.ErrStale)
		return
	}
	reviewResult(w, out.ReviewInputHistory, nil)
}
