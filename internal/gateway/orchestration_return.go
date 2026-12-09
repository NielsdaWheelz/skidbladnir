package gateway

import (
	"context"
	"errors"
	"net/http"
	"reflect"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

const orchestrationPeerNotes = "/v2/orchestration/peer-notes/"

var errOrchestrationDisposed = errors.New("return_destination_disposed")

func (g *Gateway) receiveOrchestrationNote(w http.ResponseWriter, r *http.Request) {
	key, scoped := api.ParseOperationKey(r.PathValue("id"))
	note, ok := decodeJSON[api.OrchestrationPeerNote](w, r)
	if !ok {
		return
	}
	source, _ := note.Route()
	member, err := g.fleet.Authenticate(r)
	if err != nil || member.Kind != "computer" || member.Machine != source.Address().Host || g.lifecycleOwner(r) != source.Address().Enrollment || !scoped {
		reviewError(w, review.ErrInvalid)
		return
	}
	receipt, err := g.queueOrchestrationNote(r.Context(), key, note)
	if errors.Is(err, errOrchestrationDisposed) {
		writeError(w, apiError{api.Error{Code: "ReturnDestinationDisposed", Message: err.Error()}, http.StatusGone})
		return
	}
	reviewResult(w, receipt, err)
}

func (g *Gateway) queueOrchestrationNote(ctx context.Context, key api.OperationKey, note api.OrchestrationPeerNote) (api.OrchestrationReceipt, error) {
	source, dest := note.Route()
	caps := g.lifecycle.Capabilities()
	if !key.Valid() || caps.Host != dest.Host || caps.Enrollment != dest.Enrollment || key.Incarnation != caps.StoreIncarnation {
		return api.OrchestrationReceipt{}, review.ErrStale
	}
	id := key.ID
	subject := api.InputSubject(dest, key)
	handle := (api.SessionRef{Machine: dest.Host, ConversationID: dest.Conversation.Thread}).Handle()
	exact := api.ReviewOrchestration{Key: key, Mode: api.OrchestrationIndependent, Origin: new(source.Address()), Notice: &note}
	if prior, err := g.reviews.Delivery(handle, id); err == nil {
		if !reflect.DeepEqual(prior.Input.Orchestration, &exact) {
			return api.OrchestrationReceipt{}, review.ErrStale
		}
		if current, err := g.currentReviewInput(ctx, id, false); !errors.Is(err, review.ErrMissing) {
			return api.OrchestrationReceipt{Subject: subject, Admission: current.OrchestrationAdmission(dest)}, err
		}
	} else if !errors.Is(err, review.ErrMissing) {
		return api.OrchestrationReceipt{}, err
	}
	_, actor, err := g.conversationActor(ctx, dest.Conversation.Thread)
	if err != nil || !conversationMatches(dest, actor) {
		_, ownerErr := g.sessions.CurrentConversation(ctx, dest.Conversation.Thread)
		if errors.Is(ownerErr, sessions.ErrConversationDeleted) {
			return api.OrchestrationReceipt{}, errOrchestrationDisposed
		}
		return api.OrchestrationReceipt{}, review.ErrResultPending
	}
	inspected, err := g.agents.ManagedInspect(ctx, dest.Conversation.Thread, dest.Host)
	if err != nil || inspected.Review == nil || inspected.Review.Target != actor || !api.ValidUUID(inspected.Review.Epoch) {
		return api.OrchestrationReceipt{}, review.ErrStale
	}
	text := note.Text()
	in := api.ReviewDeliveryRequest{
		OrchestrationClaimant: source.Address().Enrollment, Orchestration: &exact, SessionProtocol: api.ManagedSessionProtocol,
		Session: &actor.Session, Target: actor, Epoch: inspected.Review.Epoch,
		Mode: "queue", Scope: "note", Segments: []api.ReviewSegment{{Text: &text}},
	}
	current, err := g.submitManagedDelivery(ctx, handle, id, "", in)
	return api.OrchestrationReceipt{Subject: subject, Admission: current.OrchestrationAdmission(dest)}, err
}

func (g *Gateway) sendOrchestrationNote(ctx context.Context, key api.OperationKey, note api.OrchestrationPeerNote) (api.OrchestrationReceipt, error) {
	_, dest := note.Route()
	if !key.Valid() {
		return api.OrchestrationReceipt{}, review.ErrStale
	}
	if dest.Host == g.machine.String() {
		return g.queueOrchestrationNote(ctx, key, note)
	}
	var receipt api.OrchestrationReceipt
	err := g.peers.Review(ctx, dest.Host, http.MethodPut, orchestrationPeerNotes+key.String(), note, &receipt)
	if failure, ok := errors.AsType[*fleetclient.Failure](err); ok && failure.Code == "ReturnDestinationDisposed" {
		return receipt, errOrchestrationDisposed
	}
	if err == nil && receipt.Subject != api.InputSubject(dest, key) {
		return api.OrchestrationReceipt{}, review.ErrStale
	}
	return receipt, err
}

func (g *Gateway) replyOrchestration(w http.ResponseWriter, r *http.Request) {
	subject, valid := orchestrationSubject(r)
	key, validKey := api.ParseOperationKey(r.PathValue("reply"))
	in, decoded := decodeJSON[api.OrchestrationReplyRequest](w, r)
	if !decoded {
		return
	}
	if !valid || subject.Kind() != "input" || !validKey || key.Incarnation != g.lifecycle.Incarnation() ||
		!g.ownsOrchestration(subject) || !in.Caller.Valid() || in.Text == "" || !api.ValidPromptText(in.Text) {
		reviewError(w, review.ErrInvalid)
		return
	}
	member, err := g.fleet.Authenticate(r)
	origin, proven := g.orchestrationCaller(r.Context(), in.Caller)
	if err != nil || member.Kind != "computer" || member.Machine != subject.Address().Host || g.lifecycleOwner(r) != subject.Address().Enrollment ||
		!proven || origin.Address != subject.Address() {
		reviewError(w, review.ErrStale)
		return
	}
	delivery, err := g.orchestrationInput(subject)
	if err != nil || delivery.Input.Orchestration.Origin == nil || delivery.Input.Orchestration.Notice != nil {
		reviewError(w, review.ErrMissing)
		return
	}
	current, err := g.orchestrationInputReceipt(r.Context(), subject, delivery)
	if _, ok := current.OrchestrationBinding(subject.Address()); err != nil || !ok {
		reviewError(w, review.ErrStale)
		return
	}
	ref, _ := subject.Ref()
	reply := api.OperationKey{Incarnation: delivery.Input.Orchestration.OriginIncarnation, ID: api.WorkflowID("orchestration-interim", key.String()+"/"+ref)}
	note := api.OrchestrationInterim(subject, *delivery.Input.Orchestration.Origin, in.Text)
	receipt, err := g.sendOrchestrationNote(r.Context(), reply, note)
	reviewResult(w, receipt, err)
}

func (g *Gateway) publishOrchestrationReturns(ctx context.Context) {
	if g.lifecycle == nil {
		return
	}
	pending, err := g.reviews.PendingOrchestrationReturns()
	if err != nil {
		return
	}
	caps := g.lifecycle.Capabilities()
	for _, delivery := range pending {
		exact, target := delivery.Input.Orchestration, delivery.Input.Target
		if exact.Key.Incarnation != caps.StoreIncarnation {
			continue
		}
		address := api.SavedAddress{Host: caps.Host, Enrollment: caps.Enrollment,
			Conversation: api.ReviewConversation{Provider: target.Foreground.Provider, Account: target.Account, Thread: target.Thread}}
		subject := api.InputSubject(address, exact.Key)
		attempt, cancel := context.WithTimeout(ctx, 3*time.Second)
		g.publishOrchestrationReturn(attempt, subject, delivery)
		cancel()
	}
}

func (g *Gateway) publishOrchestrationReturn(ctx context.Context, subject api.OrchestrationSubject, delivery api.ReviewDelivery) {
	if err := g.checkInputAvailable(ctx, subject); err != nil {
		if errors.Is(err, errOrchestrationDisposed) {
			_ = g.reviews.RecordOrchestrationReturn(delivery.Input.Home, delivery.ID, delivery.Digest)
		}
		return
	}
	receipt, err := g.orchestrationInputReceipt(ctx, subject, delivery)
	if err != nil {
		return
	}
	terminal, _ := g.orchestrationOutcome(subject, receipt)
	outcome, done := terminal.Outcome()
	if !done {
		return
	}
	ref, _ := subject.Ref()
	key := api.OperationKey{Incarnation: delivery.Input.Orchestration.OriginIncarnation, ID: api.WorkflowID("orchestration-final", ref)}
	note := api.OrchestrationFinal(subject, *delivery.Input.Orchestration.Origin, outcome)
	returned, err := g.sendOrchestrationNote(ctx, key, note)
	if errors.Is(err, errOrchestrationDisposed) || err == nil &&
		(returned.Admission.Kind() == "queued" || returned.Admission.Kind() == "accepted") {
		_ = g.reviews.RecordOrchestrationReturn(delivery.Input.Home, delivery.ID, delivery.Digest)
	}
}
