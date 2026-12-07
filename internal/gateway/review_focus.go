package gateway

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func (g *Gateway) reviewFocus(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewFocusReport](w, r)
	if !ok || !requireManagedReviewProtocol(w, in.SessionProtocol) {
		return
	}
	t := in.Target
	paneBound := t.Session.ConversationID == "" && tmux.ValidID(t.PaneID, '%')
	conversationBound := t.Session.ConversationID != "" && t.Session.ConversationID == t.Thread && t.PaneID == ""
	if !sessions.ValidSessionRef(t.Session) || !paneBound && !conversationBound || !api.ValidPeerForeground(t.Foreground) ||
		t.Profile == "" || len(t.Profile) > 32 || !api.ValidSHA256(t.Account) || !api.ValidReviewWorkID(t.Thread) ||
		!api.ValidUUID(in.Epoch) || !api.ValidUUID(in.Viewer) || in.Sequence < 0 || in.Sequence >= 1<<53 ||
		in.Focus != "focused" && in.Focus != "blurred" && in.Focus != "closed" {
		reviewError(w, review.ErrInvalid)
		return
	}
	if t.Foreground.Provider != "Codex" {
		reviewError(w, review.ErrMissing)
		return
	}
	if !api.ValidUUID(t.Thread) {
		reviewError(w, review.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	socket, err := g.managedActor(ctx, t)
	if err != nil {
		switch {
		case errors.Is(err, review.ErrInvalid), errors.Is(err, review.ErrStale), errors.Is(err, managedworker.ErrSessionProtocol):
			reviewError(w, err)
		default:
			writeError(w, errorReviewFocusOffline)
		}
		return
	}
	// The handshake does not bind the foreground. Check it again before relay;
	// the worker checks its own thread, epoch and retirement at admission.
	if current, err := g.resolveManagedActor(ctx, t); err != nil || current != socket {
		reviewError(w, review.ErrStale)
		return
	}
	state, err := managedworker.ReportReviewFocus(ctx, socket, in)
	if err != nil {
		// The worker can record the report before its response is lost.
		w.(*trackedResponseWriter).dispatch = "unknown"
		writeError(w, errorReviewFocusOffline)
		return
	}
	switch state {
	case "unavailable":
		reviewError(w, review.ErrMissing)
	case "accepted":
		w.WriteHeader(http.StatusNoContent)
	case "changed":
		reviewError(w, review.ErrStale)
	case "invalid":
		reviewError(w, review.ErrInvalid)
	default:
		w.(*trackedResponseWriter).dispatch = "unknown"
		writeError(w, errorReviewFocusOffline)
	}
}

var errorReviewFocusOffline = apiError{api.Error{Code: "ReviewSourceOffline", Message: "focus reporting is temporarily unavailable."}, http.StatusServiceUnavailable}
