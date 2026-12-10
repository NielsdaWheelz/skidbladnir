package gateway

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

const orchestrationSubjectPath = "/v2/orchestration/{conversation}/{kind}/{op}"

func requireOrchestrationProtocol(w http.ResponseWriter, r *http.Request) bool {
	versions := r.Header.Values(api.ManagedOrchestrationHeader)
	if len(versions) == 1 && versions[0] == api.ManagedOrchestrationProtocol {
		return true
	}
	writeError(w, apiError{api.Error{Code: "OrchestrationProtocolMismatch", Message: "update required", Dispatch: "not_sent"}, http.StatusConflict})
	return false
}

func orchestrationSubject(r *http.Request) (api.OrchestrationSubject, bool) {
	address, err := api.DecodeLifecycleReference(r.PathValue("conversation"))
	saved, validSaved := address.(api.SavedAddress)
	key, validKey := api.ParseOperationKey(r.PathValue("op"))
	if err != nil || !validSaved || !validKey {
		return api.OrchestrationSubject{}, false
	}
	switch r.PathValue("kind") {
	case "input":
		return api.InputSubject(saved, key), true
	case "task":
		return api.TaskSubject(saved, key), true
	default:
		return api.OrchestrationSubject{}, false
	}
}

func (g *Gateway) ownsOrchestration(subject api.OrchestrationSubject) bool {
	caps := g.lifecycle.Capabilities()
	address := subject.Address()
	return address.Host == caps.Host && address.Enrollment == caps.Enrollment && subject.Key().Incarnation == caps.StoreIncarnation
}

func (g *Gateway) observeOrchestration(w http.ResponseWriter, r *http.Request) {
	subject, valid := orchestrationSubject(r)
	budget, validBudget := orchestrationBudget(r.URL.RawQuery)
	if !valid || !validBudget {
		reviewError(w, review.ErrInvalid)
		return
	}
	if !g.ownsOrchestration(subject) {
		reviewResult(w, api.UnavailableWait(subject, "authority_changed"), nil)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	live := g.register(ctx.Value(deviceContextKey{}).(string), "", "", cancel)
	if live == nil {
		writeError(w, errorUnauthenticated)
		return
	}
	defer g.unregister(live, nil)

	claimant := g.lifecycleOwner(r)
	deadline := time.Now().Add(budget)
	for {
		// A zero-budget request still samples the authoritative local predicate.
		sampleBudget := 750 * time.Millisecond
		if budget != 0 {
			sampleBudget = min(sampleBudget, max(time.Until(deadline), 0))
		}
		sample, endSample := context.WithTimeout(ctx, sampleBudget)
		out := g.orchestrationSnapshot(sample, subject, claimant)
		endSample()
		if ctx.Err() != nil {
			return
		}
		if out.Kind() != "pending" || !time.Now().Before(deadline) {
			reviewResult(w, out, nil)
			return
		}
		timer := time.NewTimer(min(250*time.Millisecond, time.Until(deadline)))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if !time.Now().Before(deadline) {
			// Sample once more after the final wake. Keep the extra observation
			// bounded and let request cancellation win over its result.
			sample, endSample := context.WithTimeout(ctx, 50*time.Millisecond)
			last := g.orchestrationSnapshot(sample, subject, claimant)
			sampleErr := sample.Err()
			endSample()
			if ctx.Err() != nil {
				return
			}
			if sampleErr == nil {
				out = last
			}
			reviewResult(w, out, nil)
			return
		}
	}
}

func orchestrationBudget(query string) (time.Duration, bool) {
	if query == "" {
		return 30 * time.Second, true
	}
	text, found := strings.CutPrefix(query, "timeoutMs=")
	ms, err := strconv.Atoi(text)
	return time.Duration(ms) * time.Millisecond, found && err == nil &&
		strconv.Itoa(ms) == text && ms >= 0 && ms <= 60000
}

func conversationMatches(address api.SavedAddress, target api.ReviewTarget) bool {
	c := address.Conversation
	return c.Thread == target.Thread && c.Thread == target.Session.ConversationID &&
		c.MatchesAccount(target.Foreground.Provider, target.Account) && address.Host == target.Session.Machine
}

func (g *Gateway) orchestrationInputReceipt(ctx context.Context, subject api.OrchestrationSubject, delivery api.ReviewDelivery) (api.ReviewReceipt, error) {
	receipt, err := g.currentReviewInput(ctx, subject.Key().ID, true)
	if err != nil {
		return receipt, err
	}
	if receipt.Target != delivery.Input.Target || receipt.Digest != delivery.Digest ||
		receipt.Epoch != delivery.Input.Epoch || receipt.ActionID != delivery.ID {
		return api.ReviewReceipt{}, review.ErrStale
	}
	return receipt, nil
}

// Only the home's frozen reservation can identify an orchestration execution.
func (g *Gateway) orchestrationInput(subject api.OrchestrationSubject) (api.ReviewDelivery, error) {
	address := subject.Address()
	home := (api.SessionRef{Machine: address.Host, ConversationID: address.Conversation.Thread}).Handle()
	delivery, err := g.reviews.Delivery(home, subject.Key().ID)
	if err != nil {
		return delivery, err
	}
	input := delivery.Input
	if input.Orchestration == nil || input.Orchestration.Key != subject.Key() || !input.WantResult ||
		input.Home != home || !conversationMatches(address, input.Target) {
		return api.ReviewDelivery{}, review.ErrMissing
	}
	return delivery, nil
}

func (g *Gateway) orchestrationSnapshot(ctx context.Context, subject api.OrchestrationSubject, claimant string) api.OrchestrationWait {
	if subject.Kind() != "input" {
		return g.observeOrchestrationTask(ctx, subject)
	}
	if err := g.checkInputAvailable(ctx, subject); errors.Is(err, errOrchestrationDisposed) {
		return api.DisposedWait(subject)
	} else if err != nil {
		return api.UnavailableWait(subject, "conversation_disposal_unconfirmed")
	}
	delivery, err := g.orchestrationInput(subject)
	if errors.Is(err, review.ErrMissing) {
		first, err := g.launches.FirstInput(ctx, subject, claimant)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return api.MissingWait(subject)
		case err != nil:
			return api.UnavailableWait(subject, "first_input_receipt_unavailable")
		case first.Kind() == "refused":
			return api.DoneWait(subject, api.RefusedOutcome(first.Reason()))
		case first.Kind() == "uncertain":
			return api.UnresolvedWait(subject, first.Reason())
		default:
			return api.PendingWait(subject, api.InputProgress(first))
		}
	}
	if err != nil {
		return api.UnavailableWait(subject, "home_reservation_unavailable")
	}
	receipt, err := g.orchestrationInputReceipt(ctx, subject, delivery)
	if errors.Is(err, review.ErrMissing) {
		return api.PendingWait(subject, api.InputProgress(api.ReservedAdmission()))
	}
	if err != nil {
		return api.UnavailableWait(subject, "execution_receipt_unavailable")
	}
	if receipt.Reason == "cancelled_before_dispatch_by_delete" {
		return api.DisposedWait(subject)
	}
	if answer, terminal := g.orchestrationOutcome(subject, receipt); terminal {
		return answer
	}
	admission := receipt.OrchestrationAdmission(subject.Address())
	if admission.Kind() == "queued" || receipt.ActualRoot != "" && receipt.DispatchEpoch != "" {
		if attention, found := g.orchestrationAttention(ctx, subject, receipt); found {
			// A seal may have landed while the current offers were being read.
			if answer, terminal := g.orchestrationOutcome(subject, receipt); terminal {
				return answer
			}
			return attention
		}
	}
	if admission.Kind() == "uncertain" {
		return api.UnresolvedWait(subject, admission.Reason())
	}
	return api.PendingWait(subject, api.InputProgress(admission))
}

func receiptReason(reason, otherwise string) string {
	if reason = strings.TrimSpace(reason); reason != "" {
		return reason
	}
	return otherwise
}

func (g *Gateway) orchestrationOutcome(subject api.OrchestrationSubject, receipt api.ReviewReceipt) (api.OrchestrationWait, bool) {
	switch receipt.State {
	case "refused", "invalid", "conflict":
		return api.DoneWait(subject, api.RefusedOutcome(receiptReason(receipt.Reason, "input_refused"))), true
	case "interrupted":
		return api.DoneWait(subject, api.InterruptedOutcome(receiptReason(receipt.Reason, "input_interrupted"))), true
	case "accepted", "steered":
		if _, ok := receipt.OrchestrationBinding(subject.Address()); !ok {
			return api.UnresolvedWait(subject, "receiving_binding_unproved"), true
		}
	default:
		return api.OrchestrationWait{}, false
	}
	page, err := g.reviews.InputResult(receipt, 0)
	switch {
	case errors.Is(err, review.ErrResultPending):
		return api.OrchestrationWait{}, false
	case errors.Is(err, review.ErrResultAcknowledged):
		return api.RetiredWait(subject), true
	case err != nil:
		return api.UnavailableWait(subject, "result_unavailable"), true
	case page.Binding == nil:
		return api.UnresolvedWait(subject, receiptReason(page.Reason, "no_result_seal")), true
	}
	switch page.State {
	case api.ReviewResultAnswered:
		return api.DoneWait(subject, api.AnsweredOutcome(subject)), true
	case api.ReviewResultFailed:
		return api.DoneWait(subject, api.FailedOutcome(receiptReason(page.Reason, "input_failed"))), true
	case api.ReviewResultInterrupted:
		return api.DoneWait(subject, api.InterruptedOutcome(receiptReason(page.Reason, "input_interrupted"))), true
	default:
		return api.UnresolvedWait(subject, receiptReason(page.Reason, "result_unresolved")), true
	}
}

func (g *Gateway) orchestrationAttention(ctx context.Context, subject api.OrchestrationSubject, receipt api.ReviewReceipt) (api.OrchestrationWait, bool) {
	address := subject.Address()
	session, target, err := g.conversationActor(ctx, address.Conversation.Thread)
	if err != nil || session.Agent == nil || !conversationMatches(address, target) {
		return api.OrchestrationWait{}, false
	}
	out, err := managedworker.CallWriter(ctx, session.Agent.WorkerSocket, session.Agent.PID, session.Agent.StartIdentity,
		managedworker.Request{Op: "orchestration-attention"})
	if err != nil || out.SessionProtocol != api.ManagedSessionProtocol || out.Thread != target.Thread ||
		!api.ValidUUID(out.Epoch) || out.EnvironmentID != address.Host {
		return api.OrchestrationWait{}, false
	}
	queued := receipt.State == "queued" && receipt.DispatchEpoch == ""
	turn := api.OrchestrationTurn{Conversation: address, WriterEpoch: receipt.DispatchEpoch, ReceivingTurn: receipt.ActualRoot}
	if !queued && !turn.Valid() {
		return api.OrchestrationWait{}, false
	}
	if len(out.Awaiting.Requests) != 0 {
		request := out.Awaiting.Requests[0]
		ref := api.RequestRef{Conversation: address, Handle: request.Handle}
		scope := api.TurnScope(turn)
		if queued {
			scope = api.InputScope(subject)
		}
		return api.NeedsAnswerWait(subject, scope, api.AnswerOffer{
			Kind: api.OfferRequest, Request: &api.RequestOffer{Ref: ref, Request: request},
		}), true
	}
	const controlBlock = "session_control_in_progress"
	var block string
	if queued && out.UnavailableModes["queue"] == controlBlock && out.UnavailableModes["direct"] == controlBlock {
		for _, item := range out.Work {
			if item.ID == receipt.ActionID && item.Kind == "queued input" && item.State == "queued" {
				block = controlBlock
				break
			}
		}
	}
	if !queued && turn.WriterEpoch == out.Epoch {
		if awaiting, err := g.currentAwaiting(ctx, target, out.Awaiting); err == nil {
			for _, question := range awaiting.MessageQuestions {
				if question.WorkID == turn.ReceivingTurn {
					ref := api.MessageQuestionRef{Conversation: address, WriterEpoch: turn.WriterEpoch, InteractionID: question.ID}
					return api.NeedsAnswerWait(subject, api.TurnScope(turn), api.AnswerOffer{
						Kind: api.OfferMessageQuestion, MessageQuestion: &api.MessageQuestionOffer{Ref: ref, Question: question},
					}), true
				}
			}
		}
	}
	if block == "" && !queued && turn.WriterEpoch == out.Epoch && len(out.Awaiting.MessageQuestions) == 0 {
		// A pre-contract writer still reports legacy message groups. Give wait
		// a recovery state instead of silently waiting for an answer it can't route.
		_, pending := out.PublicInteractions()
		for _, question := range pending {
			if question.ResponseMode == "message" && question.WorkID == turn.ReceivingTurn {
				open, err := g.currentQuestionOffers(ctx, target, []api.ReviewInteraction{question})
				if err == nil && len(open) != 0 {
					probe, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
					version, err := managedworker.BoundSessionHandshake(probe, session.Agent.WorkerSocket, session.Agent.PID, session.Agent.StartIdentity)
					cancel()
					if err == nil && version.Requests != api.RequestsCapability {
						block = "requests_unsupported"
					}
				}
				break
			}
		}
	}
	if block == "" && out.Awaiting.Unshown > 0 {
		block = "request_unshown"
	}
	if block != "" {
		live, err := g.lifecycle.ManageTarget(ctx, target.Thread)
		binding, managed := live.Binding.(api.ManagedBinding)
		if err == nil && managed && binding.Epoch == out.Epoch && binding.Account.Scope() == address.Conversation.Account {
			return api.BlockedWait(subject, live, block), true
		}
	}
	return api.OrchestrationWait{}, false
}
