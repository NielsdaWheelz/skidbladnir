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
)

// An explicit click creates one ordinary terminal. Re-read the completed source
// and checkout before creation and again before sending any bytes to that shell.
func (g *Gateway) runReviewShell(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewShellRun](w, r)
	if !ok {
		return
	}
	b := in.Block
	if in.Target.Session.Handle() != r.PathValue("r") || !api.ValidUUID(in.Epoch) ||
		!api.ValidSHA256(b.ID) || !api.ValidReviewWorkID(b.Turn) || !api.ValidReviewWorkID(b.Item) ||
		!validDiffWorkspace(b.Checkout) || b.Command == "" {
		writeError(w, errorInvalidRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	r = r.WithContext(ctx)
	validate := func() error {
		socket, err := g.managedActor(ctx, in.Target)
		if err != nil {
			return err
		}
		offer, err := managedworker.Call(ctx, socket, managedworker.Request{
			Op: "shell-block", Thread: in.Target.Thread, Epoch: in.Epoch, WorkID: b.Turn, TargetID: b.Item, Digest: b.ID,
		})
		if err != nil {
			return err
		}
		if offer.State != "ready" || offer.ShellBlock == nil || *offer.ShellBlock != b {
			return review.ErrStale
		}
		return nil
	}
	if err := validate(); err != nil {
		reviewError(w, err)
		return
	}
	at := time.Now()
	created, err := g.sessions.CreateTerminal(ctx, sessions.TerminalInput{CWD: b.Checkout})
	if err != nil {
		g.completeCreation(w, r, created, err, at)
		return
	}
	if err := g.sessions.RunCreatedShell(ctx, created, b.Checkout, b.Command, validate); err != nil {
		failure := terminalFailure(err)
		if errors.Is(err, review.ErrStale) {
			failure = errorTerminalTargetChanged
		}
		failure.Target = created.Target()
		failure.Message = "The shell was created. " + failure.Message
		writeError(w, failure)
		return
	}
	g.completeCreation(w, r, created, nil, at)
}
