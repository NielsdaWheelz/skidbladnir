package gateway

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentcontrol"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) reviewActor(ctx context.Context, t sessions.TerminalTarget) (sessions.Session, api.ReviewTarget, error) {
	session, err := g.sessions.ResolveTerminal(ctx, t)
	if err != nil {
		return session, api.ReviewTarget{}, err
	}
	target, err := g.agents.ReviewTarget(g.machine.String(), session)
	return session, target, err
}

func (g *Gateway) reviewInput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("a")
	if r.Method == http.MethodGet {
		receipt, err := g.currentReviewInput(r.Context(), id, false)
		reviewResult(w, receipt, err)
		return
	}
	g.putReviewInput(w, r, id, false)
}

func (g *Gateway) discardReviewInput(w http.ResponseWriter, r *http.Request) {
	g.putReviewInput(w, r, r.PathValue("a"), true)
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
	// The managed main and note execution claims are reachable only after
	// the owning gateway has reserved the immutable message.
	if input.Scope != "native" && input.Scope != "child" {
		reviewError(w, review.ErrInvalid)
		return
	}
	if discard {
		receipt, err := g.reviews.DiscardInput(id, input)
		reviewResult(w, receipt, err)
		return
	}
	receipt, err := g.submitReviewInput(r.Context(), id, input)
	if err != nil && !errors.Is(err, review.ErrInvalid) && !errors.Is(err, review.ErrStale) && !errors.Is(err, review.ErrOversize) && !errors.Is(err, managedworker.ErrPassageProtocol) {
		w.(*trackedResponseWriter).dispatch = "unknown"
	}
	reviewResult(w, receipt, err)
}

func (g *Gateway) submitReviewInput(ctx context.Context, id string, input api.ReviewInput) (api.ReviewReceipt, error) {
	if input.Target.Thread != "" {
		if _, err := g.managedActor(ctx, input.Target); err != nil {
			return api.ReviewReceipt{}, err
		}
	}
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
		if input.Scope != "native" || input.Mode != "insert" || t.Thread != "" {
			receipt.State, receipt.Reason = "refused", "this terminal has no independent send."
		} else {
			receipt.State, receipt.Reason = g.nativeReviewInsert(ctx, session, input)
		}
	case input.Scope == "native":
		receipt.State, receipt.Reason = "refused", "destination is a managed conversation."
	default:
		if err := g.reviews.BindWorker(id, session.Agent.WorkerSocket); err != nil {
			receipt.State, receipt.Reason = "refused", "worker binding could not be saved."
			return g.reviews.FinishInput(receipt)
		}
		if input.SealedInput != nil {
			if err := g.verifyAsideInput(id, input, session.Agent.WorkerSocket); err != nil {
				receipt.State, receipt.Reason = "refused", "sealed input unavailable or destination changed."
				return g.reviews.FinishInput(receipt)
			}
		}
		out, err := managedworker.Call(ctx, session.Agent.WorkerSocket, managedworker.Request{
			WantResult: input.WantResult, Op: "review-input", ActionID: id, Thread: t.Thread,
			Mode: input.Mode, Brief: input.Payload, ObservedRoot: input.ObservedRoot,
			EditorRevision: input.EditorRevision, Scope: input.Scope, Epoch: input.Epoch,
			Home: input.Home, SealedInput: input.SealedInput,
		})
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

func (g *Gateway) nativeReviewInsert(ctx context.Context, session sessions.Session, in api.ReviewInput) (string, string) {
	err := g.agents.NativeReviewInsert(ctx, session, in.EditorRevision, in.Payload)
	if err == nil {
		return "inserted", ""
	}
	if errors.Is(err, sessions.ErrTerminalWriteUnknown) {
		return "unknown", "inspect the terminal before trying again"
	}
	if errors.Is(err, agentcontrol.ErrNativePasteUnverifiable) {
		return "refused", "the native prompt cannot display this paste in full. use copy or a managed prompt."
	}
	return "refused", "open the native prompt and check its caret"
}

// A read after gateway restart can recover an authoritative worker receipt.
// It never issues another input operation.
func (g *Gateway) currentReviewInput(ctx context.Context, id string, requireResult bool) (api.ReviewReceipt, error) {
	claim, active, err := g.reviews.Input(id, requireResult)
	receipt := claim.Receipt
	needsBinding := (receipt.State == "accepted" || receipt.State == "steered") && receipt.AcceptedItem == ""
	claudeDirect := receipt.Target.Foreground.Provider == "Claude" && claim.Mode == "direct" && claim.Socket != ""
	canProveUnknown := receipt.State == "unknown" && claudeDirect
	if err != nil || active || (receipt.State != "claimed" && receipt.State != "queued" && !needsBinding && !canProveUnknown) {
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
		recoverClaude := out.State == "unknown" && claudeDirect
		if err == nil && (needsBinding || recoverClaude) && out.AcceptedItem == "" {
			// A resumed launch can prove the prior item's association from history.
			// This observation has no dispatch authority.
			readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			session, actual, observeErr := g.reviewActor(readCtx, sessions.TerminalTarget{
				TmuxID: t.Session.TmuxID, IdentityToken: t.Session.IdentityToken, PaneID: t.PaneID,
			})
			if observeErr == nil && session.Agent != nil && session.Agent.WorkerSocket == claim.Socket &&
				actual.Account == t.Account && actual.Foreground.Provider == t.Foreground.Provider {
				resumed, observeErr := managedworker.Call(readCtx, claim.Socket, managedworker.Request{
					Op: "review-receipt", ActionID: id, Thread: t.Thread,
				})
				if observeErr == nil && (resumed.State == receipt.State && resumed.ActualRoot == receipt.ActualRoot ||
					recoverClaude && (resumed.State == "steered" || resumed.State == "accepted") &&
						resumed.ActualRoot != "" && resumed.AcceptedItem != "") {
					out = resumed
				}
			}
			cancel()
		}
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
		receipt.State, receipt.ActualRoot, receipt.AcceptedItem, receipt.Reason = out.State, out.ActualRoot, out.AcceptedItem, out.Reason
		return
	}
	receipt.State, receipt.ActualRoot, receipt.AcceptedItem, receipt.Reason = "unknown", "", "", "delivery unknown. inspect the destination."
}
