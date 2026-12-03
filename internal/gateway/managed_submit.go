package gateway

import (
	"net"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/auth"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

const managedSubmitPath = "/v1/internal/managed-submit"

type managedSubmitRequest struct {
	GoalCommand     bool    `json:"goalCommand,omitempty"`
	CompactCommand  bool    `json:"compactCommand,omitempty"`
	Socket          string  `json:"socket"`
	ActionID        string  `json:"actionId"`
	Mode            string  `json:"mode"`
	Epoch           string  `json:"epoch"`
	ObservedRoot    string  `json:"observedRoot"`
	EditorRevision  int64   `json:"editorRevision"`
	SessionProtocol string  `json:"sessionProtocol"`
	InteractionID   string  `json:"interactionId"`
	Answer          *string `json:"answer,omitempty"`
	Note            string  `json:"note,omitempty"`
	Operation       string  `json:"operation"`
	TargetID        string  `json:"targetId"`
}

func (g *Gateway) managedSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.RawQuery != "" {
		writeError(w, errorInvalidRequest)
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	bearer, ok := auth.Presented(r)
	if !ok || !net.ParseIP(ip).IsLoopback() {
		writeError(w, errorUnauthenticated)
		return
	}
	in, ok := decodeJSON[managedSubmitRequest](w, r)
	if !ok {
		return
	}
	path, err := managedworker.InputKeyPath(g.stateDir, in.Socket)
	if err != nil {
		writeError(w, errorUnauthenticated)
		return
	}
	key, err := privatefile.Read(path, 43)
	credential, parseErr := auth.ParseCredential(string(key))
	if err != nil || parseErr != nil || !bearer.Equal(credential) {
		writeError(w, errorUnauthenticated)
		return
	}
	answer := in.InteractionID != "" || in.Answer != nil || in.Note != ""
	control := in.Operation != "" || in.TargetID != ""
	if in.SessionProtocol != api.ManagedSessionProtocol {
		reviewError(w, managedworker.ErrSessionProtocol)
		return
	}
	if !api.ValidUUID(in.ActionID) || !api.ValidUUID(in.Epoch) ||
		(answer || control) && (in.CompactCommand || in.GoalCommand || in.Mode != "" || in.EditorRevision != 0 || in.ObservedRoot != "") ||
		answer && (control || !api.ValidUUID(in.InteractionID) || in.Answer == nil) ||
		control && (in.Operation != "work.stop" && in.Operation != "session.interrupt" && in.Operation != "queue.recall" && in.Operation != "draft.restore" || in.TargetID == "") ||
		!answer && !control && (in.EditorRevision <= 0 || in.Mode != "direct" && in.Mode != "queue") {
		writeError(w, errorInvalidRequest)
		return
	}
	ctx := r.Context()
	inventory, err := g.sessions.List(ctx)
	if err != nil {
		reviewError(w, err)
		return
	}
	for _, row := range inventory.Sessions {
		if row.Agent == nil || row.Agent.WorkerSocket != in.Socket {
			continue
		}
		session, target, err := g.reviewActor(ctx, sessions.TerminalTarget{
			TmuxID: row.TmuxID, IdentityToken: row.IdentityToken, PaneID: row.ActivePaneID,
		})
		if err != nil || session.Agent == nil || session.Agent.WorkerSocket != in.Socket || target.Account == "" {
			reviewError(w, review.ErrStale)
			return
		}
		if err := managedworker.CheckSessionProtocol(ctx, in.Socket); err != nil {
			reviewError(w, err)
			return
		}
		status, err := managedworker.Call(ctx, in.Socket, managedworker.Request{Op: "review-controls"})
		if err != nil || status.Thread == "" || status.Epoch != in.Epoch {
			reviewError(w, review.ErrStale)
			return
		}
		target.Thread = status.Thread
		if answer {
			receipt, err := g.answerReviewInteraction(ctx, in.InteractionID, api.ReviewInteractionAnswer{
				ActionID: in.ActionID, Target: target, Epoch: in.Epoch, Answer: *in.Answer,
				Note: in.Note, SessionProtocol: in.SessionProtocol,
			})
			reviewResult(w, receipt, err)
			return
		}
		if control {
			if in.Operation == "session.interrupt" && in.TargetID != target.Thread {
				reviewError(w, review.ErrStale)
				return
			}
			receipt, err := g.submitReviewInput(ctx, in.ActionID, api.ReviewInput{
				Target: target, Epoch: in.Epoch, SessionProtocol: in.SessionProtocol,
				Action: &api.ReviewAction{Operation: in.Operation, TargetID: in.TargetID},
			})
			if err == nil {
				err = reviewInputWriteError(receipt)
			}
			reviewResult(w, receipt, err)
			return
		}
		req := api.ReviewDeliveryRequest{
			Session: &target.Session, Target: target, Scope: "main", Mode: in.Mode,
			Epoch: in.Epoch, ObservedRoot: in.ObservedRoot, EditorRevision: in.EditorRevision,
			SessionProtocol: in.SessionProtocol, CompactCommand: in.CompactCommand, GoalCommand: in.GoalCommand,
		}
		receipt, err := g.submitManagedDelivery(ctx, target.Session.Handle(), in.ActionID, "", req)
		reviewResult(w, receipt, err)
		return
	}
	reviewError(w, review.ErrStale)
}
