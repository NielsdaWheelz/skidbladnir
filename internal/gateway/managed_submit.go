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
	Socket         string `json:"socket"`
	ActionID       string `json:"actionId"`
	Mode           string `json:"mode"`
	Epoch          string `json:"epoch"`
	ObservedRoot   string `json:"observedRoot"`
	EditorRevision int64  `json:"editorRevision"`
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
	if !api.ValidUUID(in.ActionID) || !api.ValidUUID(in.Epoch) || in.EditorRevision < 0 || (in.Mode != "direct" && in.Mode != "queue") {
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
		status, err := managedworker.Call(ctx, in.Socket, managedworker.Request{Op: "review-controls"})
		if err != nil || status.Thread == "" {
			reviewError(w, review.ErrStale)
			return
		}
		target.Thread = status.Thread
		req := api.ReviewDeliveryRequest{
			Session: &target.Session, Target: target, Scope: "main", Mode: in.Mode,
			Epoch: in.Epoch, ObservedRoot: in.ObservedRoot, EditorRevision: in.EditorRevision,
		}
		receipt, err := g.submitManagedDelivery(ctx, target.Session.Handle(), in.ActionID, "", req)
		reviewResult(w, receipt, err)
		return
	}
	reviewError(w, review.ErrStale)
}
