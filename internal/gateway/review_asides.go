package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// putAsideTurn binds the three home-side writes to their store operation.
func putAsideTurn[T any](protocol func(T) string, apply func(string, string, string, T) (api.ReviewAsideTurn, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, ok := decodeJSON[T](w, r)
		if !ok || !requireManagedReviewProtocol(w, protocol(body)) {
			return
		}
		turn, err := apply(r.PathValue("r"), r.PathValue("s"), r.PathValue("a"), body)
		reviewResult(w, turn, err)
	}
}

func (g *Gateway) reviewAsideTurn(w http.ResponseWriter, r *http.Request) {
	turn, err := g.reviews.AsideTurn(r.PathValue("r"), r.PathValue("s"), r.PathValue("a"))
	reviewResult(w, turn, err)
}

func (g *Gateway) reviewAsideLaunch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("s")
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if g.lifecycle != nil {
		if r.Method != http.MethodGet {
			w.(*trackedResponseWriter).dispatch = "not_sent"
			writeError(w, errorLifecycleVersion)
			return
		}
		// Existing receipts and worker readiness remain observable. Neither
		// reconciliation of a predecessor birth nor its parent may run here.
		child, _, err := g.reviews.AsideChild(id)
		if err == nil && child.Child != nil {
			child, err = g.observeAsideChild(ctx, child)
		}
		reviewResult(w, child, err)
		return
	}
	var child api.ReviewAsideChild
	var err error
	if r.Method == http.MethodPut {
		req, ok := decodeJSON[api.ReviewAsideLaunchRequest](w, r)
		if !ok || !requireManagedReviewProtocol(w, req.SessionProtocol) {
			return
		}
		l := api.ReviewAsideLaunch{Setup: req.Setup, Context: req.Context, SideChatFrom: req.SideChatFrom}
		if req.SideChatFrom != nil {
			if req.Context != nil || req.Setup != (api.ReviewAsideSetup{}) {
				reviewError(w, review.ErrInvalid)
				return
			}
			existing, _, existingErr := g.reviews.AsideChild(id)
			switch {
			case existingErr == nil:
				if existing.SideChatFrom == nil || *existing.SideChatFrom != *req.SideChatFrom || existing.Destination == nil {
					reviewError(w, review.ErrStale)
					return
				}
				l.Setup = *existing.Destination
			case errors.Is(existingErr, review.ErrMissing):
				l.Setup, err = g.sideChatSetup(ctx, *req.SideChatFrom)
			default:
				err = existingErr
			}
			if err != nil {
				reviewError(w, err)
				return
			}
		}
		if g.sessions.InstalledPassageProtocol(ctx) != api.PassageProtocol {
			reviewError(w, managedworker.ErrPassageProtocol)
			return
		}
		if g.sessions.InstalledSessionProtocol(ctx) != api.ManagedSessionProtocol {
			reviewError(w, managedworker.ErrSessionProtocol)
			return
		}
		var owns bool
		child, owns, err = g.reviews.ClaimAsideLaunch(id, l)
		if err == nil && owns {
			// Finish this one claimed creation even if the caller disconnects.
			createCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
			child, err = g.createReviewAside(createCtx, child, l)
			stop()
			if err != nil {
				w.(*trackedResponseWriter).dispatch = "unknown"
			}
		}
	}
	if err == nil && (r.Method == http.MethodGet || child.State == "launching" || child.State == "unknown") {
		var abandoned bool
		child, abandoned, err = g.reviews.AsideChild(id)
		if err == nil && (abandoned || child.State == "unknown") {
			child, err = g.recoverAsideChild(ctx, child)
		}
	}
	if err == nil && child.SideChatFrom != nil && (child.State == "created" || child.State == "refused") {
		err = g.completeSideChatAdmission(ctx, child)
		if err != nil {
			w.(*trackedResponseWriter).dispatch = "unknown"
		}
	}
	if err == nil && child.Child != nil {
		child, err = g.observeAsideChild(ctx, child)
	}
	reviewResult(w, child, err)
}

// A new aside and a resumed observer use the same durable birth. Recheck the
// recorded parent admission before handing the newly confirmed agent to a sender.
func (g *Gateway) recoverAsideChild(ctx context.Context, child api.ReviewAsideChild) (api.ReviewAsideChild, error) {
	birth, err := g.sessions.AgentLaunch(ctx, child.AsideID)
	if errors.Is(err, os.ErrNotExist) {
		if child.SideChatFrom != nil && child.State == "unknown" && child.Reason != "" {
			return child, nil
		}
		birth = api.AgentLaunchReceipt{LaunchID: child.AsideID, State: "unknown", Reason: "launch unknown. inspect the supervisor."}
	} else if err != nil {
		return child, err
	}
	if birth.State == "created" {
		if birth.Target == nil || child.Supervisor == nil {
			return child, review.ErrStale
		}
		ref := birth.Target.SessionRef(g.machine.String())
		node, err := g.sessions.InspectBranch(ctx, ref.Address(), ref.IdentityToken)
		if err != nil {
			return child, err
		}
		admission := strings.ReplaceAll(child.AsideID, "-", "")
		if node.BirthAdmission != admission || node.Relationship.Revision != admission || !api.SameParent(node.Relationship.Parent, child.Supervisor) || node.Target != *birth.Target {
			return child, nil
		}
	}
	return g.reviews.SettleAsideBirth(birth, false)
}

func (g *Gateway) createReviewAside(ctx context.Context, child api.ReviewAsideChild, l api.ReviewAsideLaunch) (api.ReviewAsideChild, error) {
	if l.SideChatFrom != nil {
		parent := l.Setup.Supervisor
		admission := strings.ReplaceAll(child.AsideID, "-", "")
		reservation, err := g.sessions.Branch(ctx, parent.Address(), api.BranchRequest{
			Action: "reserve", ID: admission, IdentityToken: parent.IdentityToken, Machine: parent.Machine,
		}, nil)
		branch, ok := reservation.(api.BranchReservation)
		if err != nil || !ok || branch.Disposition != api.BranchReserved {
			// The launch claim cannot be spent a second time. An uncertain
			// reservation must never allow a pane birth on a later observation.
			reason := "side chat parent admission unconfirmed"
			var failure *sessions.Error
			if errors.As(err, &failure) {
				reason = string(failure.Code)
			}
			return g.reviews.SettleAsideBirth(api.AgentLaunchReceipt{
				LaunchID: child.AsideID, State: "unknown", Reason: reason,
			}, true)
		}
	}
	native := ""
	if from := l.SideChatFrom; from != nil && !l.Setup.EmptyFork {
		state, branch, reason := g.forkAside(ctx, child, *from, l.Setup.ForkTurn)
		if state != "applied" {
			return g.reviews.SettleAsideBirth(api.AgentLaunchReceipt{LaunchID: child.AsideID, State: state, Reason: reason}, true)
		}
		native = branch
	}
	receipt, err := g.sessions.LaunchAside(ctx, child.AsideID, l.Setup, l.SideChatFrom, native)
	switch {
	case errors.Is(err, sessions.ErrAgentLaunchConflict), errors.Is(err, sessions.ErrAgentLaunchProtocol):
		receipt = api.AgentLaunchReceipt{LaunchID: child.AsideID, State: "refused", Reason: err.Error()}
	case err != nil:
		return child, err
	}
	return g.reviews.SettleAsideBirth(receipt, true)
}

// Fork the pinned prefix once on the only live source writer. A lost reply
// permits receipt observation only; the newly allocated native id is essential.
func (g *Gateway) forkAside(ctx context.Context, child api.ReviewAsideChild, from api.ReviewSideChatFrom, through string) (state, native, reason string) {
	target := from.Target
	socket, err := g.managedActor(ctx, target)
	if err != nil || g.sessions.CheckConversationWriter(ctx, target) != nil {
		return "refused", "", "the source writer changed"
	}
	controls, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
	if err != nil || !threadReferenceScope(controls, target.Thread, from.Epoch) || controls.EnvironmentID != from.EnvironmentID {
		return "refused", "", "the source conversation changed"
	}
	op := "thread.fork"
	if target.Foreground.Provider == "Claude" {
		op = "fork_conversation"
	}
	var nativeTarget string
	for _, offer := range controls.AvailableActions {
		if offer.Operation == op && offer.Target != "" && offer.Reason == "" {
			nativeTarget = offer.Target
			break
		}
	}
	if nativeTarget == "" {
		return "refused", "", "the provider cannot fork the selected turn now"
	}
	argument, _ := json.Marshal(through)
	request := managedworker.Request{Op: "review-action", SessionProtocol: api.ManagedSessionProtocol, ActionID: child.AsideID, Digest: child.Digest, Thread: target.Thread, Epoch: from.Epoch, Operation: op, TargetID: nativeTarget, Arguments: map[string]json.RawMessage{"lastTurnId": argument}}
	answer, err := managedworker.Call(ctx, socket, request)
	if err != nil {
		read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		answer, err = managedworker.Call(read, socket, managedworker.Request{Op: "review-receipt", ActionID: child.AsideID, Thread: target.Thread})
	}
	if err == nil && answer.ActionID == child.AsideID && answer.Epoch == from.Epoch && answer.Thread == target.Thread && answer.Digest == child.Digest {
		switch answer.State {
		case "applied":
			if api.ValidUUID(answer.NativeID) && answer.NativeID != nativeTarget {
				return "applied", answer.NativeID, ""
			}
		case "refused", "invalid", "conflict":
			return "refused", "", answer.Reason
		}
	}
	return "unknown", "", "the provider may have created a fork. this request will not create another."
}

func (g *Gateway) completeSideChatAdmission(ctx context.Context, child api.ReviewAsideChild) error {
	parent := child.SideChatFrom.Target.Session
	admission := strings.ReplaceAll(child.AsideID, "-", "")
	request := api.BranchRequest{Action: "complete", ID: admission, IdentityToken: parent.IdentityToken}
	target := child.Child
	if target == nil {
		target = child.Terminal
	}
	if target != nil {
		request.Registration = &api.BranchRegistration{
			Child:    target.SessionRef(parent.Machine),
			Revision: admission,
		}
	}
	// This only settles an already confirmed birth or refusal, even on GET.
	// No observation reserves a parent or starts a pane.
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	_, err := g.sessions.Branch(settle, parent.Address(), request, nil)
	return err
}

func (g *Gateway) observeAsideChild(ctx context.Context, child api.ReviewAsideChild) (api.ReviewAsideChild, error) {
	socket := g.sessions.AgentLaunchSocket(child.AsideID)
	if child.State == "created" && child.Ready == nil {
		t := child.Child
		var ready *api.ReviewTarget
		var epoch, model, reason string
		if failed, err := g.sessions.LaunchFailure(child.AsideID, socket); err != nil {
			return child, err
		} else if failed != "" {
			reason = "child opened · question not sent. " + failed
		} else {
			session, target, err := g.reviewDestination(ctx, *t)
			var typed *sessions.Error
			switch {
			case errors.As(err, &typed) && (typed.Code == sessions.ErrorSessionNotFound || typed.Code == sessions.ErrorSessionIdentityMismatch):
				reason = "child session closed before worker readiness."
			case err != nil || session.Agent == nil || session.Agent.WorkerSocket != socket:
				return child, nil
			default:
				status, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
				if err != nil || status.Thread == "" || !api.ValidUUID(status.Epoch) || status.State == "unavailable" ||
					managedworker.CheckSessionProtocol(ctx, socket) != nil {
					return child, nil
				}
				target.Thread = status.Thread
				setup := child.Destination
				if setup == nil || target.Account != setup.Account || target.Profile != setup.Profile ||
					target.Foreground.Provider != setup.Provider {
					reason = "child opened · question not sent. the profile or account changed."
					break
				}
				actual, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-destination", Thread: status.Thread})
				if err != nil || actual.State != "ready" || actual.Thread != target.Thread || actual.Model == "" {
					return child, nil
				}
				if setup.Model != "" && (setup.Model != actual.RequestedModel || !actual.ModelConfirmed) {
					reason = "child opened · question not sent. the provider did not confirm the selected model."
					break
				}
				epoch, model, ready = status.Epoch, actual.Model, &target
			}
		}
		var err error
		child, err = g.reviews.SettleAsideStartup(child.AsideID, ready, epoch, model, reason)
		if err != nil {
			return child, err
		}
	}
	return child, nil
}
