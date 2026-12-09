package gateway

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func (g *Gateway) launchFirstInput(r *http.Request, birth api.LifecycleLaunchReceipt) (api.LifecycleLaunchReceipt, error) {
	subject := birth.FirstInput.Subject
	if delivery, err := g.orchestrationInput(subject); err == nil {
		if delivery.LaunchFirst != birth.Operation || delivery.OrchestrationClaimant != g.lifecycleOwner(r) {
			birth.FirstInput = &api.OrchestrationReceipt{Subject: subject, Admission: api.RefusedAdmission("first_input_key_conflict")}
			return birth, nil
		}
		if receipt, err := g.orchestrationInputReceipt(r.Context(), subject, delivery); err == nil {
			birth.FirstInput = &api.OrchestrationReceipt{Subject: subject, Admission: receipt.OrchestrationAdmission(subject.Address())}
		}
		return birth, nil
	}
	if r.Method != http.MethodPut || birth.Phase != api.LaunchOpened || birth.FirstInput.Admission.Kind() != "reserved" {
		return birth, nil
	}
	owner := g.lifecycleOwner(r)
	claimed, brief, selectedLogin, err := g.launches.ClaimFirstInput(r.Context(), owner, birth.Operation)
	if err != nil || brief == "" {
		return claimed, err
	}
	device, _ := r.Context().Value(deviceContextKey{}).(string)
	admission := g.submitFirstInput(r.Context(), claimed, brief, selectedLogin, owner, device)
	// Finish recording the known disposition even if the caller lost its connection.
	finish, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 5*time.Second)
	defer cancel()
	return g.launches.FinishFirstInput(finish, owner, birth.Operation, api.OrchestrationReceipt{Subject: subject, Admission: admission})
}

func (g *Gateway) submitFirstInput(ctx context.Context, birth api.LifecycleLaunchReceipt, brief string, selectedLogin bool, owner, device string) api.OrchestrationAdmission {
	address := birth.FirstInput.Subject.Address()
	key := birth.FirstInput.Subject.Key()
	binding, managed := birth.Target.Binding.(api.ManagedBinding)
	live, err := g.lifecycle.ManageTarget(ctx, address.Conversation.Thread)
	if err != nil || !managed || live != *birth.Target {
		return api.RefusedAdmission("original_writer_unavailable")
	}
	_, target, err := g.conversationActor(ctx, address.Conversation.Thread)
	if err != nil || !conversationMatches(address, target) {
		return api.RefusedAdmission("original_writer_unavailable")
	}
	// A first brief follows the same interactive command boundary as send.
	if api.IsGoalCommand(brief) || api.IsCompactCommand(brief) {
		return api.RefusedAdmission("orchestration_operation_unavailable")
	}
	receipt, err := g.submitManagedDelivery(ctx, target.Session.Handle(), key.ID, device, api.ReviewDeliveryRequest{
		LaunchFirst: birth.Operation, SessionProtocol: api.ManagedSessionProtocol, Scope: "note", Mode: "queue", WantResult: true,
		Target: target, Session: &target.Session, Epoch: binding.Epoch, Segments: []api.ReviewSegment{{Text: &brief}},
		Interactive: selectedLogin, OrchestrationClaimant: owner, Orchestration: &api.ReviewOrchestration{Key: key, Mode: api.OrchestrationIndependent},
	})
	if receipt.ActionID == key.ID {
		return receipt.OrchestrationAdmission(address)
	}
	switch {
	case errors.Is(err, review.ErrFeedbackConsent):
		return api.RefusedAdmission("FeedbackConsentRequired")
	case errors.Is(err, errAntigravityAccountUnverified):
		return api.RefusedAdmission("account_unverified")
	default:
		return api.UncertainAdmission("first_input_unconfirmed")
	}
}
