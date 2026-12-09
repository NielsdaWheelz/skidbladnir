package gateway

import (
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func resultPageOffset(query string) (int, bool) {
	offset, valid := pageOffset(query)
	return offset, valid && offset <= api.ReviewResultLimit
}

func (g *Gateway) orchestrationResult(w http.ResponseWriter, r *http.Request) {
	subject, valid := orchestrationSubject(r)
	offset, validOffset := resultPageOffset(r.URL.RawQuery)
	if !valid || !validOffset {
		reviewError(w, review.ErrInvalid)
		return
	}
	if !g.ownsOrchestration(subject) {
		reviewError(w, review.ErrStale)
		return
	}
	if subject.Kind() == "task" {
		if r.Method == http.MethodDelete {
			manifest, ok := decodeJSON[api.OrchestrationManifest](w, r)
			if !ok {
				return
			}
			if err := g.ackOrchestrationTask(r.Context(), subject, manifest, g.lifecycleOwner(r)); err != nil {
				if errors.Is(err, errOrchestrationDisposed) {
					err = review.ErrMissing
				}
				if errors.Is(err, errTaskReturnPending) {
					err = review.ErrReturnPending
				}
				reviewError(w, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		page, err := g.orchestrationTaskPage(r.Context(), subject, offset)
		if errors.Is(err, errOrchestrationDisposed) {
			err = review.ErrMissing
		}
		reviewResult(w, page, err)
		return
	}
	if err := g.checkInputAvailable(r.Context(), subject); err != nil {
		if errors.Is(err, errOrchestrationDisposed) {
			err = review.ErrMissing
		}
		reviewError(w, err)
		return
	}
	delivery, err := g.orchestrationInput(subject)
	if err != nil {
		reviewError(w, err)
		return
	}
	receipt, err := g.orchestrationInputReceipt(r.Context(), subject, delivery)
	if errors.Is(err, review.ErrMissing) {
		err = review.ErrResultPending // the home reservation exists
	}
	if err != nil {
		reviewError(w, err)
		return
	}
	binding, ok := receipt.OrchestrationBinding(subject.Address())
	if !ok {
		reviewError(w, review.ErrResultPending)
		return
	}
	if r.Method == http.MethodDelete {
		manifest, ok := decodeJSON[api.OrchestrationManifest](w, r)
		if !ok {
			return
		}
		if manifest.Subject != subject || manifest.Input != subject || manifest.Binding != binding || manifest.Digest != receipt.Digest ||
			delivery.OrchestrationClaimant != g.lifecycleOwner(r) {
			reviewError(w, review.ErrStale)
			return
		}
		if err := g.retainTaskInputBeforeAck(receipt); err != nil {
			reviewError(w, err)
			return
		}
		if err := g.reviews.AckInputResult(receipt, manifest.Result); err != nil {
			reviewError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	page, err := g.reviews.InputResult(receipt, offset)
	if err != nil {
		reviewError(w, err)
		return
	}
	manifest := api.OrchestrationManifest{Subject: subject, Input: subject, Binding: binding, Digest: receipt.Digest, Result: page.Result()}
	if page.Binding == nil || !manifest.Valid() {
		reviewError(w, review.ErrResultPending)
		return
	}
	reviewResult(w, api.OrchestrationResultPage{Manifest: manifest, Offset: page.Offset, Page: page.Page}, nil)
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
	if ack.Assignment != nil || ack.NoticeCount != nil || ack.FinalItem != "" {
		reviewError(w, review.ErrMissing)
		return
	}
	if claim, _, err := g.reviews.Input(id, true); err == nil && claim.Orchestrated {
		reviewError(w, review.ErrMissing)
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
	page, err := g.reviews.InputResult(receipt, offset)
	if errors.Is(err, review.ErrResultPending) || err == nil && page.State == api.ReviewResultUnknown && page.Reason == "worker_exited_before_result" {
		// An archive can commit just before the worker publishes its bound result.
		claim, _, readErr := g.reviews.Input(id, true)
		if readErr == nil {
			prior, readErr := g.sessions.ArchivedOrSettledInput(r.Context(), receipt.Target.Thread, claim.Socket, id)
			if readErr == nil && prior.Digest == receipt.Digest && prior.Epoch == receipt.Epoch && prior.Root == receipt.ActualRoot {
				page, err = g.reviews.InputResult(receipt, offset)
			}
		}
	}
	reviewResult(w, page, err)
}
