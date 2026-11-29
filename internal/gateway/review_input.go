package gateway

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) reviewActor(ctx context.Context, t sessions.TerminalTarget) (sessions.Session, api.ReviewTarget, error) {
	session, err := g.sessions.ResolveTerminal(ctx, t)
	target := api.ReviewTarget{Session: api.SessionRef{Machine: g.machine.String(), TmuxID: t.TmuxID, IdentityToken: t.IdentityToken}, PaneID: t.PaneID}
	if err != nil || session.Agent == nil {
		return session, target, err
	}
	a := session.Agent
	profile, ok := g.sessions.Profile(a.Profile)
	if !ok {
		return session, target, nil
	}
	account, err := agentruntime.AccountScope(profile)
	if err != nil {
		return session, target, err
	}
	target.Foreground = api.PeerForeground{Provider: a.Provider.String(), PID: int64(a.PID), StartIdentity: string(a.StartIdentity)}
	target.Profile, target.Account = string(a.Profile), account
	return session, target, nil
}

func (g *Gateway) reviewControls(ctx context.Context, t sessions.TerminalTarget) (api.ReviewControls, error) {
	session, target, err := g.reviewActor(ctx, t)
	controls := api.ReviewControls{Target: target, Activity: "unknown", AvailableModes: []string{}}
	if err != nil || target.Profile == "" {
		return controls, err
	}
	if session.Agent.WorkerSocket == "" {
		return g.nativeReviewControls(ctx, session, target)
	}
	status, err := managedworker.Call(ctx, session.Agent.WorkerSocket, managedworker.Request{Op: "review-controls"})
	// An unavailable actor offers no review write.
	if err != nil || status.Thread == "" {
		return controls, nil
	}
	switch status.State {
	case "idle", "working", "needs-input":
		controls.Activity, controls.Target.Thread = status.State, status.Thread
		controls.CurrentRoot, controls.EditorRevision = status.CurrentRoot, status.EditorRevision
		if status.AvailableModes != nil {
			controls.AvailableModes = status.AvailableModes
		}
	}
	return controls, nil
}

func (g *Gateway) reviewInput(w http.ResponseWriter, r *http.Request) {
	if !reviewPath(w, r, "a") {
		return
	}
	id := r.PathValue("a")
	if r.Method == http.MethodGet {
		receipt, err := g.currentReviewInput(r.Context(), id, false)
		reviewResult(w, receipt, err)
		return
	}
	g.putReviewInput(w, r, id, false)
}

func (g *Gateway) discardReviewInput(w http.ResponseWriter, r *http.Request) {
	if reviewPath(w, r, "a") {
		g.putReviewInput(w, r, r.PathValue("a"), true)
	}
}

func (g *Gateway) putReviewInput(w http.ResponseWriter, r *http.Request, id string, discard bool) {
	input, ok := decodeJSON[api.ReviewInput](w, r)
	if !ok {
		return
	}
	if input.Target.Session.Machine != g.machine.String() {
		writeError(w, errorMachineIdentityMismatch)
		return
	}
	if discard {
		receipt, err := g.reviews.DiscardInput(id, input)
		reviewResult(w, receipt, err)
		return
	}
	receipt, err := g.submitReviewInput(r.Context(), id, input)
	if err != nil && !errors.Is(err, review.ErrInvalid) && !errors.Is(err, review.ErrStale) && !errors.Is(err, review.ErrOversize) {
		w.(*trackedResponseWriter).dispatch = "unknown"
	}
	reviewResult(w, receipt, err)
}

func (g *Gateway) submitReviewInput(ctx context.Context, id string, input api.ReviewInput) (api.ReviewReceipt, error) {
	receipt, owned, err := g.reviews.ClaimInput(id, input)
	if err != nil || !owned {
		return receipt, err
	}
	// Once the claim commits, finish this single bounded call even if the client leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	t := input.Target
	session, actual, err := g.reviewActor(ctx, sessions.TerminalTarget{TmuxID: t.Session.TmuxID, IdentityToken: t.Session.IdentityToken, PaneID: t.PaneID})
	actual.Thread = t.Thread // the worker itself compares its thread under the input lock
	switch {
	case err != nil || actual != t || session.Agent == nil:
		receipt.State, receipt.Reason = "refused", "destination changed. reopen the terminal."
	case session.Agent.WorkerSocket == "":
		if input.Mode != "insert" || t.Thread != "" {
			receipt.State, receipt.Reason = "refused", "this terminal has no independent send."
		} else {
			receipt.State, receipt.Reason = g.nativeReviewInsert(ctx, session, input)
		}
	default:
		if err := g.reviews.BindWorker(id, session.Agent.WorkerSocket); err != nil {
			receipt.State, receipt.Reason = "refused", "worker binding could not be saved."
			return g.reviews.FinishInput(receipt)
		}
		out, err := managedworker.Call(ctx, session.Agent.WorkerSocket, managedworker.Request{WantResult: input.WantResult, Op: "review-input", ActionID: id, Thread: t.Thread, Mode: input.Mode, Brief: input.Payload, ObservedRoot: input.ObservedRoot, EditorRevision: input.EditorRevision})
		var netErr *net.OpError
		if errors.As(err, &netErr) && netErr.Op == "dial" {
			receipt.State, receipt.Reason = "refused", "worker unavailable."
		} else if err != nil {
			// A lost socket answer can hide a durable provider receipt. Only
			// observe the action; sending the payload again would be a replay.
			readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			out, err = managedworker.Call(readCtx, session.Agent.WorkerSocket, managedworker.Request{Op: "review-receipt", ActionID: id, Thread: t.Thread})
			cancel()
			// An unavailable receipt leaves the durable claim available for another read.
			if err == nil {
				setWorkerReceipt(&receipt, out)
			}
		} else {
			setWorkerReceipt(&receipt, out)
		}
	}
	return g.reviews.FinishInput(receipt)
}

// A read after gateway restart can recover an authoritative worker receipt.
// It never issues another input operation.
func (g *Gateway) currentReviewInput(ctx context.Context, id string, requireResult bool) (api.ReviewReceipt, error) {
	claim, active, err := g.reviews.Input(id, requireResult)
	receipt := claim.Receipt
	if err != nil || active || (receipt.State != "claimed" && receipt.State != "queued") {
		return receipt, err
	}
	if claim.Socket == "" {
		// A managed input cannot contact the worker before binding its socket.
		// A native paste has no independent actor receipt after gateway loss.
		receipt.State, receipt.Reason = "refused", "worker was never contacted."
		if claim.Mode == "insert" && receipt.Target.Thread == "" {
			receipt.State, receipt.Reason = "unknown", "delivery unknown. inspect the destination."
		}
		return g.reviews.FinishInput(receipt)
	}
	t := receipt.Target
	actor, err := process.Observe(process.PID(t.Foreground.PID))
	if err != nil && !errors.Is(err, process.ErrProcessAbsent) {
		return receipt, err
	}
	var out managedworker.Response
	if errors.Is(err, process.ErrProcessAbsent) || string(actor.StartIdentity) != t.Foreground.StartIdentity {
		out, err = managedworker.DepartedReceipt(g.stateDir, claim.Socket, id, t.Thread)
		if err == nil && out.State == "missing" && receipt.State == "claimed" {
			// The departed worker durably recorded each action before provider contact.
			out.State, out.Reason = "refused", "worker ended before receipt of this input."
		}
	} else {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		out, err = managedworker.Call(ctx, claim.Socket, managedworker.Request{Op: "review-receipt", ActionID: id, Thread: t.Thread})
	}
	if err != nil {
		return receipt, err
	}
	setWorkerReceipt(&receipt, out)
	return g.reviews.FinishInput(receipt)
}

func setWorkerReceipt(receipt *api.ReviewReceipt, out managedworker.Response) {
	switch out.State {
	case "claimed":
		// A read during queue drain still proves custody.
		if receipt.State != "queued" {
			receipt.State = "claimed"
		}
		return
	case "accepted", "steered", "queued", "inserted", "refused":
		receipt.State, receipt.ActualRoot, receipt.Reason = out.State, out.ActualRoot, out.Reason
		return
	}
	receipt.State, receipt.ActualRoot, receipt.Reason = "unknown", "", "delivery unknown. inspect the destination."
}
