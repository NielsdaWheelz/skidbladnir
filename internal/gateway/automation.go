// Host schedules outlive an attached pane. They use the same birth, home draft
// and delivery receipts as any other caller and never type into a terminal.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func scheduleOperation(op string) bool {
	switch op {
	case "schedule.create", "schedule.edit", "schedule.enable", "schedule.run", "schedule.delete":
		return true
	}
	return false
}

func scheduleScope(target api.ReviewTarget) automation.Scope {
	return automation.Scope{
		Provider: target.Foreground.Provider, Profile: target.Profile, Account: target.Account, Thread: target.Thread,
		Terminal: api.Target{TmuxID: target.Session.TmuxID, IdentityToken: target.Session.IdentityToken, PaneID: target.PaneID},
	}
}

func (g *Gateway) applySchedule(ctx context.Context, socket string, input api.ReviewInput, receipt api.ReviewReceipt) (api.ReviewReceipt, error) {
	controls, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
	if err != nil || controls.SessionProtocol != api.ManagedSessionProtocol || controls.Epoch != input.Epoch || controls.Thread != input.Target.Thread || !filepath.IsAbs(controls.Workspace) {
		receipt.State, receipt.Reason = "conflict", "the schedule destination changed. reopen this conversation."
		return g.reviews.FinishInput(receipt)
	}
	scope := scheduleScope(input.Target)
	scope.CWD, scope.Model, scope.Effort = controls.Workspace, controls.Model, controls.Effort
	g.delegationMu.Lock() // Admission and app deletion agree on the owning thread.
	current, e := g.sessions.CurrentConversation(ctx, scope.Thread)
	if errors.Is(e, sessions.ErrConversationDeleted) {
		g.delegationMu.Unlock()
		receipt.State, receipt.Reason = "conflict", "the schedule owner is unavailable"
		return g.reviews.FinishInput(receipt)
	}
	ownsCurrent := input.Action.Operation != "schedule.create" && e == nil && current.Provider == scope.Provider && current.Profile == scope.Profile && current.Account == scope.Account && current.CWD == scope.CWD
	effect, run, err := g.schedules.Apply(scope, ownsCurrent, receipt.ActionID, receipt.Digest, *input.Action, time.Now())
	g.delegationMu.Unlock()
	switch {
	case errors.Is(err, automation.ErrInvalid):
		receipt.State, receipt.Reason = "invalid", "invalid schedule settings"
	case errors.Is(err, automation.ErrChanged):
		receipt.State, receipt.Reason = "conflict", "this schedule changed. refresh its controls."
	case err != nil:
		receipt.State, receipt.Reason = "unknown", "could not confirm the schedule change"
	default:
		if run != nil {
			if err = g.dispatchScheduled(ctx, *run); err != nil {
				return receipt, err
			}
			var found bool
			if effect, found, err = g.schedules.Receipt(receipt.ActionID); err != nil || !found {
				return receipt, errors.Join(err, review.ErrDeliveryUnknown)
			}
		}
		receipt.State, receipt.NativeID, receipt.Reason = effect.State, effect.NativeID, effect.Reason
	}
	return g.reviews.FinishInput(receipt)
}

// An original pane is a fast route. The identity check is repeated at send;
// a closed or repurposed pane can only lead to the bound saved conversation.
func (g *Gateway) scheduledTarget(ctx context.Context, t api.Target, scope automation.Scope) (api.ReviewTarget, managedworker.Response, error) {
	var empty managedworker.Response
	session, target, err := g.reviewDestination(ctx, t)
	if err != nil || session.Agent == nil || session.Agent.WorkerSocket == "" || target.Foreground.Provider != scope.Provider || target.Profile != scope.Profile || target.Account != scope.Account {
		return api.ReviewTarget{}, empty, review.ErrStale
	}
	controls, err := managedworker.Call(ctx, session.Agent.WorkerSocket, managedworker.Request{Op: "review-controls"})
	if err != nil || controls.SessionProtocol != api.ManagedSessionProtocol || controls.Workspace != scope.CWD || controls.Thread != scope.Thread || !api.ValidUUID(controls.Epoch) {
		return api.ReviewTarget{}, empty, review.ErrStale
	}
	target.Thread = controls.Thread
	return target, controls, nil
}

var errScheduleLaunchRefused = errors.New("the selected conversation did not start")

func (g *Gateway) scheduleDestination(ctx context.Context, task automation.Task) (api.ReviewTarget, managedworker.Response, error) {
	scope := task.Scope
	if task.ThreadMode == "continue" {
		current, err := g.sessions.CurrentConversation(ctx, scope.Thread)
		if err != nil {
			return api.ReviewTarget{}, managedworker.Response{}, err
		}
		scope.Provider, scope.Profile, scope.Account, scope.CWD = current.Provider, current.Profile, current.Account, current.CWD
		return g.resumeConversation(ctx, task.LaunchID, scope)
	}
	request := api.AgentLaunchRequest{LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchManaged, SessionProtocol: api.ManagedSessionProtocol, Profile: scope.Profile, CWD: scope.CWD, ExpectedAccount: scope.Account}
	if scope.Model != "" {
		request.Model = &scope.Model
	}
	if scope.Effort != "" {
		request.Effort = &scope.Effort
	}
	scope.Thread = task.LaunchID
	return g.launchAutomationDestination(ctx, task.LaunchID, request, scope)
}

// Resume the specified conversation in its verified account and workspace.
func (g *Gateway) resumeConversation(ctx context.Context, id string, scope automation.Scope) (api.ReviewTarget, managedworker.Response, error) {
	if target, controls, err := g.scheduledTarget(ctx, scope.Terminal, scope); err == nil {
		return target, controls, nil
	}
	conversation := api.AgentConversation{Provider: scope.Provider, Account: scope.Account, Thread: scope.Thread}
	if pane, ok := g.sessions.RecordedConversationPane(conversation); ok && pane != scope.Terminal {
		if target, controls, err := g.scheduledTarget(ctx, pane, scope); err == nil {
			return target, controls, nil
		}
	}
	request := api.AgentLaunchRequest{LaunchProtocol: api.AgentLaunchProtocol, Interface: api.LaunchManaged, SessionProtocol: api.ManagedSessionProtocol, Profile: scope.Profile, CWD: scope.CWD, ExpectedAccount: scope.Account, Conversation: &conversation, SelectedRetained: true}
	return g.launchAutomationDestination(ctx, id, request, scope)
}

func (g *Gateway) launchAutomationDestination(ctx context.Context, id string, request api.AgentLaunchRequest, scope automation.Scope) (api.ReviewTarget, managedworker.Response, error) {
	birth, err := g.sessions.LaunchScheduledAgent(ctx, id, request)
	for err == nil && birth.State == "unknown" && birth.Target != nil {
		select {
		case <-ctx.Done():
			return api.ReviewTarget{}, managedworker.Response{}, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
		birth, err = g.sessions.AgentLaunch(ctx, id)
	}
	if err != nil {
		return api.ReviewTarget{}, managedworker.Response{}, err
	}
	if birth.State == "refused" && birth.Target == nil {
		return api.ReviewTarget{}, managedworker.Response{}, fmt.Errorf("%w: %s", errScheduleLaunchRefused, birth.Reason)
	}
	if birth.Target == nil || (birth.State != "created" && birth.State != "reattached") {
		return api.ReviewTarget{}, managedworker.Response{}, fmt.Errorf("%w: schedule destination could not be confirmed", review.ErrDeliveryUnknown)
	}
	return g.scheduledTarget(ctx, *birth.Target, scope)
}

func (g *Gateway) dispatchScheduled(ctx context.Context, task automation.Task) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if task.ThreadMode == "new_thread" {
		// A claimed task can outlive a host that committed deletion before cleaning the schedule store.
		if _, err := g.sessions.CurrentConversation(ctx, task.Scope.Thread); errors.Is(err, sessions.ErrConversationDeleted) {
			return g.schedules.Finish(task, "failed", "the schedule owner is unavailable", "", false, time.Now())
		}
	}
	target, controls, err := g.scheduleDestination(ctx, task)
	if errors.Is(err, sessions.ErrConversationTransition) && task.ThreadMode == "continue" {
		return g.schedules.Hold(task, time.Now())
	}
	if err != nil {
		return g.schedules.Finish(task, "failed", "the requested conversation could not be opened", "", false, time.Now())
	}
	if !slices.Contains(controls.AvailableModes, "queue") {
		return g.schedules.Finish(task, "failed", "this conversation cannot accept a queued message", target.Thread, false, time.Now())
	}
	receipt, err := g.submitManagedDelivery(ctx, target.Session.Handle(), task.InputID, "host schedule", api.ReviewDeliveryRequest{Automatic: "schedule",
		SessionProtocol: api.ManagedSessionProtocol, WantResult: true, Session: &target.Session, Target: target, Epoch: controls.Epoch,
		Mode: "queue", Scope: "note", ObservedRoot: controls.CurrentRoot, Segments: []api.ReviewSegment{{Text: &task.Prompt}},
	})
	return g.finishSchedule(task, receipt, err, target.Thread)
}

func (g *Gateway) finishSchedule(task automation.Task, r api.ReviewReceipt, err error, thread string) error {
	state, reason := "unknown", "delivery could not be confirmed"
	switch r.State {
	case "queued", "accepted":
		state, reason = "succeeded", ""
	case "refused", "failed", "interrupted", "invalid", "conflict":
		state, reason = "failed", r.Reason
	default:
		if errors.Is(err, review.ErrMissing) {
			state, reason = "failed", "the host stopped before submitting the scheduled message"
		}
	}
	return g.schedules.Finish(task, state, reason, thread, r.State == "queued" || state == "unknown", time.Now())
}

func (g *Gateway) observeSchedule(ctx context.Context, id string) error {
	r, err := g.currentReviewInput(ctx, id, true)
	if err != nil {
		return err
	}
	switch r.State {
	case "accepted", "steered":
		p, err := g.reviews.InputResult(r, 0)
		if err != nil || p.Binding == nil {
			if errors.Is(err, review.ErrResultPending) || errors.Is(err, review.ErrResultAcknowledged) {
				return nil
			}
			return err
		}
		return g.schedules.RecordOutcome(id, p.State, p.Reason)
	case "refused", "failed", "interrupted", "invalid", "conflict":
		return g.schedules.RecordOutcome(id, api.ReviewResultFailed, r.Reason)
	}
	return nil
}

func (g *Gateway) runSchedules(ctx context.Context, old []automation.Task) {
	// Read the previous host's in-flight delivery. Sending after an uncertain
	// claim could create the very second prompt that the receipt prevents.
	for _, task := range old {
		r, e := g.currentReviewInput(ctx, task.InputID, false)
		if err := g.finishSchedule(task, r, e, r.Target.Thread); err != nil {
			g.logger.Warn("Schedule.RecoveryFailed", "error", err)
		}
	}
	for ctx.Err() == nil {
		task, delay, wake, err := g.schedules.Next(time.Now())
		if err == nil && task != nil {
			var pending []string
			for _, id := range task.PendingInputs {
				r, e := g.currentReviewInput(ctx, id, false)
				if e != nil || r.State == "queued" || r.State == "unknown" || r.State == "claimed" {
					pending = append(pending, id)
				}
			}
			task, err = g.schedules.BeginDue(*task, time.Now(), pending)
			if err == nil && task != nil {
				err = g.dispatchScheduled(ctx, *task)
			}
			if err == nil {
				continue
			}
			delay = 5 * time.Second
		}
		if err != nil {
			g.logger.Warn("Schedule.RunFailed", "error", err)
		}
		watching, e := g.schedules.PendingOutcomes(time.Now())
		if e == nil && len(watching) != 0 {
			for _, id := range watching {
				if err := g.observeSchedule(ctx, id); err != nil && ctx.Err() == nil {
					g.logger.Warn("Schedule.OutcomeUnconfirmed", "error", err)
				}
			}
			delay = min(delay, 2*time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		case <-wake:
		}
	}
}
