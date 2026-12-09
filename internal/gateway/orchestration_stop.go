package gateway

import (
	"errors"
	"net/http"
	"path/filepath"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func (g *Gateway) stopOrchestration(w http.ResponseWriter, r *http.Request) {
	key, valid := api.ParseOperationKey(r.PathValue("op"))
	scope, decoded := decodeJSON[api.OrchestrationStopScope](w, r)
	if !decoded {
		return
	}
	ref, err := scope.Ref()
	if err != nil || !valid {
		reviewError(w, review.ErrInvalid)
		return
	}
	host, enrollment := scope.Owner()
	caps := g.lifecycle.Capabilities()
	if host != caps.Host || enrollment != caps.Enrollment || key.Incarnation != caps.StoreIncarnation {
		reviewError(w, review.ErrStale)
		return
	}
	path := filepath.Join(g.stateDir, "orchestration-stop-intents", key.String()+".json")
	prior, first, err := g.claimStop(path, ref)
	if err != nil {
		reviewError(w, err)
		return
	}
	if prior.Result != nil {
		reviewResult(w, *prior.Result, nil)
		return
	}
	intent := key.String() + " " + ref
	ctx := r.Context()
	if subject, task := scope.Task(); task {
		stopped, err := g.stopOrchestrationTask(ctx, subject, key, path, prior, first)
		reviewResult(w, stopped, err)
		return
	}
	if claim, _, err := g.reviews.Input(key.ID, false); !errors.Is(err, review.ErrMissing) {
		if err != nil || claim.OrchestrationStop != intent {
			reviewError(w, review.ErrStale)
			return
		}
		receipt, err := g.currentReviewInput(ctx, key.ID, false)
		reviewResult(w, orchestrationStopReceipt(key, scope, receipt, err), nil)
		return
	}
	if !first {
		reviewResult(w, api.UnresolvedStop(key, "stop_effect_unconfirmed"), nil)
		return
	}
	decide := func(result api.OrchestrationStop) {
		prior.Result = &result
		reviewResult(w, result, saveStop(path, prior))
	}
	var address api.SavedAddress
	var epoch, operation, targetID string
	switch scope.Kind() {
	case "input":
		input, _ := scope.Input()
		delivery, err := g.orchestrationInput(input)
		if err != nil {
			reviewError(w, err)
			return
		}
		receipt, err := g.orchestrationInputReceipt(ctx, input, delivery)
		if err != nil {
			reviewError(w, err)
			return
		}
		if terminal, ok := g.orchestrationOutcome(input, receipt); ok {
			if outcome, done := terminal.Outcome(); done {
				decide(api.AlreadyEndedStop(outcome))
				return
			}
		}
		address = input.Address()
		if receipt.State != "queued" || receipt.DispatchEpoch != "" {
			decide(refuseExclusiveInputStop(address, receipt))
			return
		}
		operation, targetID = "queue.remove", receipt.ActionID
	case "turn":
		turn, _ := scope.Turn()
		address, epoch, operation, targetID = turn.Conversation, turn.WriterEpoch, "work.stop", turn.ReceivingTurn
		if !address.Conversation.MatchesAccount("Codex", address.Conversation.Account) {
			decide(api.RefusedStop("exact_turn_interrupt_unqualified", nil))
			return
		}
	case "session":
		live, _ := scope.Session()
		binding, managed := live.Binding.(api.ManagedBinding)
		current, err := g.lifecycle.Target(ctx, live.Address.Instance)
		conversation, readErr := g.lifecycle.Writer(ctx, live.Address.Instance)
		if !managed || err != nil || readErr != nil || current != live {
			decide(api.RefusedStop("selected_writer_changed", nil))
			return
		}
		address = api.SavedAddress{Host: host, Enrollment: enrollment, Conversation: conversation}
		epoch, operation = binding.Epoch, "session.interrupt"
	default:
		reviewError(w, review.ErrInvalid)
		return
	}
	session, actor, err := g.conversationActor(ctx, address.Conversation.Thread)
	if err != nil || session.Agent == nil || !conversationMatches(address, actor) {
		decide(api.RefusedStop("writer_unavailable", nil))
		return
	}
	socket := session.Agent.WorkerSocket
	if err := managedworker.CheckSessionProtocol(ctx, socket); err != nil {
		reviewError(w, err)
		return
	}
	controls, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
	if err != nil || controls.Thread != actor.Thread || !api.ValidUUID(controls.Epoch) || epoch != "" && controls.Epoch != epoch {
		decide(api.RefusedStop("selected_writer_changed", nil))
		return
	}
	index := slices.IndexFunc(controls.AvailableActions, func(offer api.ReviewAvailableAction) bool {
		return offer.Operation == operation && (targetID == offer.Target || operation == "session.interrupt" && offer.Scope == "session") && offer.Reason == ""
	})
	if index < 0 {
		decide(api.RefusedStop("interrupt_unavailable_in_selected_scope", nil))
		return
	}
	receipt, err := g.submitReviewInput(ctx, key.ID, api.ReviewInput{
		SessionProtocol: api.ManagedSessionProtocol, Target: actor, Epoch: controls.Epoch,
		OrchestrationStop: intent, Action: &api.ReviewAction{Operation: operation, TargetID: controls.AvailableActions[index].Target},
	})
	reviewResult(w, orchestrationStopReceipt(key, scope, receipt, err), nil)
}

func refuseExclusiveInputStop(address api.SavedAddress, receipt api.ReviewReceipt) api.OrchestrationStop {
	var offered *api.OrchestrationStopScope
	turn := api.OrchestrationTurn{Conversation: address, WriterEpoch: receipt.DispatchEpoch, ReceivingTurn: receipt.ActualRoot}
	if receipt.Target.Foreground.Provider == "Codex" && turn.Valid() {
		offered = new(api.StopTurn(turn))
	}
	return api.RefusedStop("exclusive_input_stop_unqualified", offered)
}

func orchestrationStopReceipt(key api.OperationKey, scope api.OrchestrationStopScope, receipt api.ReviewReceipt, err error) api.OrchestrationStop {
	if err != nil {
		return api.UnresolvedStop(key, "stop_effect_unconfirmed")
	}
	switch receipt.State {
	case "applied":
		return api.ConfirmedStop(key, []api.OrchestrationStopScope{scope})
	case "claimed", "queued":
		return api.RequestedStop(key, scope)
	case "refused", "invalid", "conflict":
		return api.RefusedStop(receiptReason(receipt.Reason, "stop_refused"), nil)
	default:
		return api.UnresolvedStop(key, receiptReason(receipt.Reason, "stop_effect_unconfirmed"))
	}
}
