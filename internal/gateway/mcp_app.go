package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) mcpApp(w http.ResponseWriter, r *http.Request) {
	thread, id := r.PathValue("thread"), r.PathValue("id")
	if !api.ValidUUID(thread) || !api.ValidSHA256(id) {
		writeError(w, errorInvalidRequest)
		return
	}
	request, ok := decodeJSON[api.MCPAppRequest](w, r)
	if !ok {
		return
	}
	if !request.Valid() {
		writeError(w, errorInvalidRequest)
		return
	}
	if request.Method == "ui/message" {
		var action, text string
		// Valid has checked the types, UUID and prompt bounds.
		_ = json.Unmarshal(request.Params["actionId"], &action)
		_ = json.Unmarshal(request.Params["text"], &text)
		receipt, err := g.mcpAppMessage(r.Context(), thread, id, action, text)
		if err != nil {
			reviewError(w, err)
			return
		}
		result := map[string]string{"actionId": action, "state": receipt.State}
		if receipt.Reason != "" {
			result["reason"] = receipt.Reason
		}
		writeJSON(w, http.StatusOK, result, nil)
		return
	}
	state, result, err := g.sessions.MCPApp(r.Context(), thread, id, request)
	switch {
	case err == nil && state == "ok" && len(result) != 0:
		writeJSON(w, http.StatusOK, result, nil)
	case state == "missing" || errors.Is(err, sessions.ErrConversationDeleted):
		writeError(w, apiError{api.Error{Code: "MCPAppNotFound", Message: "this saved tool call has no app here."}, http.StatusNotFound})
	case state == "stopped":
		writeError(w, apiError{api.Error{Code: "MCPAppStopped", Message: "the app's originating session is not running."}, http.StatusConflict})
	case state == "denied":
		writeError(w, apiError{api.Error{Code: "MCPAppDenied", Message: "the originating server did not grant this app request."}, http.StatusForbidden})
	case state == "invalid":
		writeError(w, errorInvalidRequest)
	default:
		writeError(w, apiError{api.Error{Code: "MCPAppUnavailable", Message: "the selected app request is unavailable."}, http.StatusConflict})
	}
}

// mcpAppMessage freezes this app's literal note into an ordinary home delivery.
// An existing claim can be observed after the originating writer has closed.
func (g *Gateway) mcpAppMessage(ctx context.Context, thread, app, action, text string) (api.ReviewReceipt, error) {
	var target api.ReviewTarget
	var epoch string
	if claim, _, err := g.reviews.Input(action, false); err == nil {
		target, epoch = claim.Receipt.Target, claim.Receipt.Epoch
		if target.Thread != thread {
			return api.ReviewReceipt{}, review.ErrStale
		}
		prior, err := g.reviews.DeliveryForWrite(target.Session.Handle(), action)
		if err != nil || prior.Input.MCPAppSource != app || prior.Digest != claim.Receipt.Digest {
			return api.ReviewReceipt{}, review.ErrStale
		}
	} else if !errors.Is(err, review.ErrMissing) {
		return api.ReviewReceipt{}, err
	} else {
		owner, pane, _, live := g.sessions.ConversationPane(ctx, thread)
		if !live {
			return api.ReviewReceipt{}, review.ErrStale
		}
		session, selected, err := g.reviewDestination(ctx, pane)
		if err != nil || session.Agent == nil || selected.Account != owner.Account || selected.Foreground.Provider != owner.Provider {
			return api.ReviewReceipt{}, review.ErrStale
		}
		status, err := managedworker.Call(ctx, session.Agent.WorkerSocket, managedworker.Request{Op: "review-controls"})
		if err != nil || status.Thread != thread || !api.ValidUUID(status.Epoch) {
			return api.ReviewReceipt{}, review.ErrStale
		}
		target, epoch = selected, status.Epoch
		target.Thread = thread
	}
	return g.submitManagedDelivery(ctx, target.Session.Handle(), action, "", api.ReviewDeliveryRequest{
		Author:       &api.ReviewActor{Kind: "author", Name: "tool app"},
		MCPAppSource: app, Session: &target.Session, Target: target, Epoch: epoch, SessionProtocol: api.ManagedSessionProtocol,
		Scope: "note", Mode: "queue", Segments: []api.ReviewSegment{{Text: &text}},
	})
}
