package gateway

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) managedActor(ctx context.Context, target api.ReviewTarget) (string, error) {
	if target.Session.Machine != g.machine.String() || target.Thread == "" {
		return "", review.ErrInvalid
	}
	session, actual, err := g.reviewActor(ctx, sessions.TerminalTarget{
		TmuxID: target.Session.TmuxID, IdentityToken: target.Session.IdentityToken, PaneID: target.PaneID,
	})
	actual.Thread = target.Thread // the private socket checks the actual provider thread
	if err != nil || actual != target || session.Agent == nil || session.Agent.WorkerSocket == "" {
		return "", review.ErrStale
	}
	socket := session.Agent.WorkerSocket
	if err := managedworker.CheckPassageProtocol(ctx, socket); err != nil {
		return "", err
	}
	return socket, nil
}

func (g *Gateway) reviewEditor(w http.ResponseWriter, r *http.Request) {
	editID := r.PathValue("editId")
	in, ok := decodeJSON[api.ReviewEditorEdit](w, r)
	if !ok {
		return
	}
	if !api.ValidUUID(editID) || !api.ValidUUID(in.Epoch) || !api.ValidUUID(in.Editor) ||
		in.ExpectedRevision < 1 || in.Start < 0 || in.End < in.Start || in.Caret < 0 ||
		in.Target.Session.TmuxID != r.PathValue("session") || in.Segments == nil {
		reviewError(w, review.ErrInvalid)
		return
	}
	if err := review.ValidateSegments(in.Segments); err != nil {
		reviewError(w, err)
		return
	}
	socket, err := g.managedActor(r.Context(), in.Target)
	if err != nil {
		reviewError(w, err)
		return
	}
	out, err := managedworker.Call(r.Context(), socket, managedworker.Request{
		Op: "managed-editor", Thread: in.Target.Thread, Epoch: in.Epoch, EditID: editID,
		Edit: &managedworker.EditorEdit{
			Editor: in.Editor, ExpectedRevision: in.ExpectedRevision,
			Start: in.Start, End: in.End, Caret: in.Caret, Segments: in.Segments,
		},
	})
	if err != nil {
		reviewError(w, err)
		return
	}
	switch out.State {
	case "invalid":
		reviewError(w, review.ErrInvalid)
	case "applied", "conflict", "pending":
		if out.Editor == nil {
			reviewError(w, review.ErrStale)
			return
		}
		result := api.ReviewEditorResult{State: out.State, Editor: *out.Editor, Caret: out.Caret, AppliedRevision: out.AppliedRevision}
		if out.State == "applied" {
			reviewResult(w, result, nil)
		} else {
			w.(*trackedResponseWriter).errorCode = "ReviewEditorConflict"
			writeJSONWithin(w, http.StatusConflict, struct {
				api.Error
				api.ReviewEditorResult
			}{api.Error{Code: "ReviewEditorConflict", Message: "draft changed", Dispatch: "not_sent"}, result}, api.ReviewResponseLimit, nil)
		}
	default:
		reviewError(w, review.ErrStale)
	}
}

func (g *Gateway) cancelManagedPending(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	in, ok := decodeJSON[api.ReviewPendingCancel](w, r)
	if !ok {
		return
	}
	if !api.ValidUUID(id) || !api.ValidUUID(in.Epoch) || in.EditorRevision < 1 ||
		in.Target.Session.TmuxID != r.PathValue("session") {
		reviewError(w, review.ErrInvalid)
		return
	}
	socket, err := g.managedActor(r.Context(), in.Target)
	if err != nil {
		reviewError(w, err)
		return
	}
	out, err := managedworker.Call(r.Context(), socket, managedworker.Request{
		Op: "managed-pending-cancel", Thread: in.Target.Thread, Epoch: in.Epoch,
		ActionID: id, EditorRevision: in.EditorRevision,
	})
	if err != nil {
		reviewError(w, err)
		return
	}
	if out.State != "cancelled" {
		reviewError(w, review.ErrStale)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (g *Gateway) reviewInteraction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	in, ok := decodeJSON[api.ReviewInteractionAnswer](w, r)
	if !ok {
		return
	}
	if !api.ValidUUID(id) || !api.ValidUUID(in.Epoch) || in.Target.Session.TmuxID != r.PathValue("session") ||
		strings.ContainsRune(in.Answer, 0) || len(in.Answer) > api.ReviewTextLimit {
		reviewError(w, review.ErrInvalid)
		return
	}
	socket, err := g.managedActor(r.Context(), in.Target)
	if err != nil {
		reviewError(w, err)
		return
	}
	out, err := managedworker.Call(r.Context(), socket, managedworker.Request{
		Op: "interaction-answer", Thread: in.Target.Thread, Epoch: in.Epoch, InteractionID: id, Answer: &in.Answer,
	})
	if err != nil {
		reviewError(w, err)
		return
	}
	if out.State != "answered" {
		reviewError(w, review.ErrStale)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// submitManagedDelivery reserves at the owning gateway before reaching the only execution claim.
func (g *Gateway) submitManagedDelivery(ctx context.Context, handle, id, device string, req api.ReviewDeliveryRequest) (api.ReviewReceipt, error) {
	if !api.ValidUUID(id) || req.Session == nil || *req.Session != req.Target.Session ||
		req.Session.Handle() != handle ||
		!api.ValidUUID(req.Epoch) || (req.Mode != "direct" && req.Mode != "queue") ||
		(req.Scope != "main" && req.Scope != "note") || (req.Scope == "main" && len(req.Segments) != 0) {
		return api.ReviewReceipt{}, review.ErrInvalid
	}
	delivery, err := g.reviews.Delivery(handle, id)
	if err == nil {
		in := delivery.Input
		if req.Target != in.Target || req.Scope != in.Scope || req.Mode != in.Mode || req.Epoch != in.Epoch ||
			req.EditorRevision != in.EditorRevision || req.ObservedRoot != in.ObservedRoot {
			return api.ReviewReceipt{}, review.ErrStale
		}
		if req.Scope == "note" {
			// Reserve verifies the original segment manifest, not just the rendered words.
			if _, err := g.reviews.Reserve(handle, id, req); err != nil {
				return api.ReviewReceipt{}, err
			}
		}
	} else if !errors.Is(err, review.ErrMissing) {
		return api.ReviewReceipt{}, err
	} else {
		socket, err := g.managedActor(ctx, req.Target)
		if err != nil {
			return api.ReviewReceipt{}, err
		}
		out, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
		if err != nil {
			return api.ReviewReceipt{}, err
		}
		if out.Epoch != req.Epoch || out.Thread != req.Target.Thread {
			return api.ReviewReceipt{}, review.ErrStale
		}
		if req.Scope == "main" {
			if out.Editor == nil ||
				out.Editor.Revision != req.EditorRevision || out.Editor.UnknownAction != "" ||
				out.Editor.Pending != "" && out.Editor.Pending != id {
				return api.ReviewReceipt{}, review.ErrStale
			}
			if out.Editor.Pending == id {
				pending, err := managedworker.Call(ctx, socket, managedworker.Request{
					Op: "managed-pending", Thread: req.Target.Thread, ActionID: id,
				})
				if err != nil {
					return api.ReviewReceipt{}, err
				}
				if pending.State != "pending" || pending.Epoch != req.Epoch ||
					pending.Mode != req.Mode || pending.ObservedRoot != req.ObservedRoot ||
					pending.EditorRevision != req.EditorRevision {
					return api.ReviewReceipt{}, review.ErrStale
				}
			} else if device == "" {
				return api.ReviewReceipt{}, review.ErrStale
			}
			req.Segments = out.Editor.Segments
		}
		delivery, err = g.reviews.Reserve(handle, id, req)
		if err != nil {
			return api.ReviewReceipt{}, err
		}
	}
	receipt, err := g.currentReviewInput(ctx, id, false)
	if errors.Is(err, review.ErrMissing) {
		receipt, err = g.submitReviewInput(ctx, id, delivery.Input)
	}
	if err == nil {
		err = g.reviews.Receipt(handle, id, receipt)
	}
	return receipt, err
}

func (g *Gateway) reviewBindings(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewBindingQuery](w, r)
	if !ok {
		return
	}
	out, pending, err := g.reviews.Bindings(in)
	if err != nil {
		reviewError(w, err)
		return
	}
	if len(pending) == 0 {
		reviewResult(w, out, nil)
		return
	}

	// Read the exact conversation's worker snapshots once. An explicitly named
	// action or matching root can also request one bounded live observation.
	ctx, cancel := context.WithTimeout(r.Context(), 650*time.Millisecond)
	defer cancel()
	snapshots := make(map[string]map[string]managedworker.Response)
	observedLive := false
	changed := false
	for _, entry := range pending {
		if ctx.Err() != nil {
			break
		}
		claim := entry.Claim
		receipt := claim.Receipt
		if receipt.AcceptedItem == "" {
			snapshot, exists := snapshots[claim.Socket]
			if !exists {
				snapshot, _ = managedworker.BindingObservations(g.stateDir, claim.Socket)
				snapshots[claim.Socket] = snapshot
			}
			if native, ok := snapshot[receipt.ActionID]; ok && native.Thread == receipt.Target.Thread && native.AcceptedItem != "" {
				item := api.ReviewBindingItem{Turn: native.ActualRoot, Item: native.AcceptedItem}
				if !slices.Contains(in.Items, item) && !slices.Contains(in.Actions, receipt.ActionID) {
					continue
				}
				setWorkerReceipt(&receipt, native)
				var err error
				receipt, err = g.reviews.FinishInput(receipt)
				if err != nil {
					continue
				}
			} else if entry.ObserveLive && !observedLive {
				observedLive = true
				var err error
				receipt, err = g.currentReviewInput(ctx, receipt.ActionID, false)
				if err != nil {
					continue
				}
			} else {
				continue
			}
		}
		if claim.Home != "" {
			_ = g.reviews.Receipt(claim.Home, receipt.ActionID, receipt)
		}
		changed = true
	}
	if changed {
		next, _, err := g.reviews.Bindings(in)
		if err == nil {
			out = next
		}
	}
	reviewResult(w, out, nil)
}
