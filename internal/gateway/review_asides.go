package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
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

func (g *Gateway) putReviewAside(w http.ResponseWriter, r *http.Request) {
	key, valid := api.ParseOperationKey(r.PathValue("op"))
	if !valid || g.lifecycle == nil {
		writeError(w, errorInvalidRequest)
		return
	}
	if key.Incarnation != g.lifecycle.Incarnation() {
		writeLifecycleError(w, lifecycle.ErrIncarnation)
		return
	}
	in, ok := decodeJSON[api.ReviewAsideLaunchRequest](w, r)
	if !ok || !requireManagedReviewProtocol(w, in.SessionProtocol) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	if g.sessions.InstalledPassageProtocol(ctx) != api.PassageProtocol {
		reviewError(w, managedworker.ErrPassageProtocol)
		return
	}
	if g.sessions.InstalledSessionProtocol(ctx) != api.ManagedSessionProtocol {
		reviewError(w, managedworker.ErrSessionProtocol)
		return
	}
	intent := api.ReviewAsideLaunch{Setup: in.Setup, Context: in.Context, SideChatFrom: in.SideChatFrom}
	if from := in.SideChatFrom; from != nil {
		if in.Setup != (api.ReviewAsideSetup{}) || in.Context != nil {
			reviewError(w, review.ErrInvalid)
			return
		}
		child, err := g.reviews.AsideChild(key.ID)
		if err == nil {
			if child.Operation != key || child.SideChatFrom == nil || *child.SideChatFrom != *from || child.Destination == nil {
				reviewError(w, review.ErrStale)
				return
			}
			intent.Setup = *child.Destination
		} else if errors.Is(err, review.ErrMissing) {
			setup, err := g.sideChatSetup(ctx, *from)
			if err != nil {
				reviewError(w, err)
				return
			}
			source, err := g.lifecycle.ManageTarget(ctx, from.Target.Thread)
			expected := api.ManagedBinding{Conversation: from.Target.Thread, Account: api.BoundSubscriber(from.Target.Account), Epoch: from.Epoch}
			if err != nil || source.Binding != expected || lifecycleSessionRef(source) != setup.Supervisor {
				reviewError(w, review.ErrStale)
				return
			}
			caps := g.lifecycle.Capabilities()
			setup.Placement = api.ChildAdmission{ID: api.WorkflowID("review aside admission", key.String()), Parent: source,
				ParentIncarnation: caps.StoreIncarnation, DestinationHost: caps.Host, DestinationEnrollment: caps.Enrollment, Launch: key}
			intent.Setup = setup
		} else {
			reviewError(w, err)
			return
		}
	}
	placement := intent.Setup.Placement
	caps := g.lifecycle.Capabilities()
	if placement.Launch != key || !placement.Parent.Valid() || lifecycleSessionRef(placement.Parent) != intent.Setup.Supervisor ||
		placement.DestinationHost != caps.Host || placement.DestinationEnrollment != caps.Enrollment {
		reviewError(w, review.ErrStale)
		return
	}
	child, err := g.reviews.ReserveAsideLaunch(key, intent)
	if err != nil {
		reviewError(w, err)
		return
	}
	if child.State == "refused" || child.State == "ended" {
		reviewResult(w, child, nil)
		return
	}
	receipt, err := g.launches.GetAside(ctx, key)
	if errors.Is(err, sql.ErrNoRows) || err == nil && receipt.Phase == api.LaunchReserved {
		var admission api.ChildDisposition
		if placement.Parent.Address.Host == caps.Host {
			admission, err = g.closes.ReserveChild(ctx, placement)
		} else {
			admission, err = g.peers.ReserveChild(ctx, placement)
		}
		var peerError *fleetclient.Failure
		if errors.Is(err, lifecycle.ErrFamilyChanged) || errors.Is(err, lifecycle.ErrIncarnation) ||
			errors.As(err, &peerError) && peerError.HTTPStatus == http.StatusConflict ||
			err == nil && (admission.Historical || admission.Admission != placement || admission.Phase != "reserved") {
			refusal := api.AgentLaunchReceipt{LaunchID: key.ID, State: "refused", Reason: "the selected parent changed · prepare the question again"}
			child, err = g.reviews.SettleAsideBirth(key, refusal, nil)
			reviewResult(w, child, err)
			return
		}
		if err != nil {
			writeLifecycleError(w, err)
			return
		}
		var fork func(context.Context) lifecycle.AsideFork
		if from := intent.SideChatFrom; from != nil && !intent.Setup.EmptyFork {
			fork = func(ctx context.Context) lifecycle.AsideFork {
				state, native, reason := g.forkAside(ctx, child, *from, intent.Setup.ForkTurn)
				return lifecycle.AsideFork{NativeID: native, State: state, Reason: reason}
			}
		}
		receipt, err = g.launches.PutAside(ctx, key, api.AsideCreate{Launch: intent}, fork)
	}
	if err != nil {
		writeLifecycleError(w, err)
		return
	}
	child, err = g.projectAsideLaunch(ctx, child, receipt)
	reviewResult(w, child, err)
}

func (g *Gateway) observeReviewAside(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	child, err := g.reviews.AsideChild(r.PathValue("s"))
	if err == nil && child.Operation.Valid() && g.lifecycle != nil && child.Operation.Incarnation == g.lifecycle.Incarnation() {
		receipt, e := g.launches.GetAside(ctx, child.Operation)
		if e == nil {
			child, err = g.projectAsideLaunch(ctx, child, receipt)
		} else if !errors.Is(e, sql.ErrNoRows) {
			writeLifecycleError(w, e)
			return
		}
	}
	reviewResult(w, child, err)
}

func (g *Gateway) projectAsideLaunch(ctx context.Context, child api.ReviewAsideChild, launch api.LifecycleLaunchReceipt) (api.ReviewAsideChild, error) {
	if child.State != "launching" && child.State != "unknown" {
		if child.Child != nil {
			return g.observeAsideChild(ctx, child)
		}
		return child, nil
	}
	birth := api.AgentLaunchReceipt{LaunchID: child.AsideID, State: "unknown", Reason: launch.Reason}
	switch launch.Phase {
	case api.LaunchOpened:
		if launch.Target == nil || launch.Effects == nil || launch.Effects.Target == nil {
			return child, review.ErrStale
		}
		birth = *launch.Effects
	case api.LaunchCanceled, api.LaunchRefused:
		birth.State = "refused"
	case api.LaunchEnded:
		birth.State, birth.Reason = "ended", "the child opened and has since ended"
	case api.LaunchUnresolved, api.LaunchPartial:
		if launch.Effects != nil && launch.Effects.Reason != "" {
			birth.Reason = launch.Effects.Reason
		}
		return g.reviews.SettleAsideBirth(child.Operation, birth, nil)
	default:
		return child, nil
	}
	placement := child.Destination.Placement
	var err error
	if placement.Parent.Address.Host == g.machine.String() {
		_, err = g.closes.FinishChild(ctx, placement)
	} else {
		_, err = g.peers.FinishChild(ctx, placement)
	}
	if err != nil {
		child.Reason = "checking registration with the parent host"
		if launch.Phase == api.LaunchOpened {
			child.Reason = "child opened · checking registration with the parent host"
		}
		return child, nil
	}
	child, err = g.reviews.SettleAsideBirth(child.Operation, birth, launch.Target)
	if err != nil || child.Child == nil {
		return child, err
	}
	return g.observeAsideChild(ctx, child)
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
