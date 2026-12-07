package gateway

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func resultPageOffset(query string) (int, bool) {
	offset, valid := pageOffset(query)
	return offset, valid && offset <= api.ReviewResultLimit
}

func pageOffset(query string) (int, bool) {
	if query == "" {
		return 0, true
	}
	text, found := strings.CutPrefix(query, "offset=")
	offset, err := strconv.Atoi(text)
	return offset, found && err == nil && strconv.Itoa(offset) == text &&
		offset >= 0 && offset%api.ReviewPageSize == 0
}

func (g *Gateway) reviewAsideResult(w http.ResponseWriter, r *http.Request) {
	offset, valid := resultPageOffset(r.URL.RawQuery)
	if !valid {
		reviewError(w, review.ErrInvalid)
		return
	}
	h, id, action := r.PathValue("r"), r.PathValue("s"), r.PathValue("a")
	if r.Method == http.MethodPut {
		req, ok := decodeJSON[api.ReviewAsideResultWrite](w, r)
		if !ok || !requireManagedReviewProtocol(w, req.SessionProtocol) {
			return
		}
		if offset != req.ReviewAsidePage.Offset {
			reviewError(w, review.ErrInvalid)
			return
		}
		v, err := g.reviews.PutAsidePage(h, id, action, req.ReviewAsidePage)
		reviewResult(w, v, err)
		return
	}
	p, err := g.reviews.AsidePage(h, id, action, offset)
	reviewResult(w, p, err)
}
func (g *Gateway) reviewInputResult(w http.ResponseWriter, r *http.Request) {
	offset, valid := resultPageOffset(r.URL.RawQuery)
	if !valid {
		reviewError(w, review.ErrInvalid)
		return
	}
	id := r.PathValue("a")
	var ack api.ReviewInputResultAck
	if r.Method == http.MethodDelete {
		var ok bool
		ack, ok = decodeJSON[api.ReviewInputResultAck](w, r)
		if !ok || !requireManagedReviewProtocol(w, ack.SessionProtocol) {
			return
		}
	}
	if _, _, err := g.sessions.AssignmentClaim(id); !errors.Is(err, os.ErrNotExist) {
		g.assignmentResult(w, r, id, offset, ack)
		return
	}
	receipt, err := g.currentReviewInput(r.Context(), id, true)
	if err != nil {
		reviewError(w, err)
		return
	}
	if !api.ValidUUID(receipt.Epoch) || !api.ValidSHA256(receipt.Digest) {
		reviewError(w, review.ErrStale)
		return
	}
	if receipt.State == "claimed" || receipt.State == "queued" {
		reviewError(w, review.ErrResultPending)
		return
	}
	if !receipt.CancelledByArchive() && (receipt.ActualRoot == "" || receipt.AcceptedItem == "") {
		reviewError(w, review.ErrStale)
		return
	}
	if r.Method == http.MethodDelete {
		// An acknowledgment retires the seal. Let its originating clock
		// observe the independently verified result before it disappears.
		if p, err := g.reviews.InputResult(receipt, 0); err == nil && p.Binding != nil {
			if err := g.schedules.RecordOutcome(id, p.State, p.Reason); err != nil {
				if errors.Is(err, automation.ErrChanged) {
					err = review.ErrResultPending
				}
				reviewError(w, err)
				return
			}
		}
		if err := g.reviews.AckInputResult(receipt, ack.ReviewAsideResult); err != nil {
			reviewError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	live := g.register(ctx.Value(deviceContextKey{}).(string), "", "", cancel)
	if live == nil {
		cancel()
		writeError(w, errorUnauthenticated)
		return
	}
	defer g.unregister(live, nil)
	defer cancel()
	// Workers atomically publish immutable per-action results.
	ticks := time.NewTicker(350 * time.Millisecond)
	defer ticks.Stop()
	checkedArchive := false
	for {
		p, err := g.reviews.InputResult(receipt, offset)
		if !checkedArchive && (errors.Is(err, review.ErrResultPending) || err == nil && p.State == api.ReviewResultUnknown && p.Reason == "worker_exited_before_result") {
			checkedArchive = true
			// An archive can commit just before the worker publishes its bound result.
			claim, _, readErr := g.reviews.Input(id, true)
			if readErr == nil {
				prior, readErr := g.sessions.ArchivedOrSettledInput(ctx, receipt.Target.Thread, claim.Socket, id)
				if readErr == nil && prior.Digest == receipt.Digest && prior.Epoch == receipt.Epoch && prior.Root == receipt.ActualRoot {
					p, err = g.reviews.InputResult(receipt, offset)
				}
			}
		}
		if !errors.Is(err, review.ErrResultPending) {
			reviewResult(w, p, err)
			return
		}
		select {
		case <-ctx.Done():
			reviewError(w, review.ErrResultPending)
			return
		case <-ticks.C:
		}
	}
}
