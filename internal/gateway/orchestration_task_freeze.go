package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

type taskFreezeResult struct {
	Task    api.OrchestrationSubject `json:"task"`
	Key     api.OperationKey         `json:"key"`
	Receipt api.OrchestrationStop    `json:"receipt"`
}

// A peer retry can only read this execution owner's decision. A crash after
// claiming but before publishing the member receipts leaves the cut unresolved.
func (g *Gateway) freezeDelegatedTask(ctx context.Context, task api.AgentDelegation, key api.OperationKey, observe bool) (api.OrchestrationStop, error) {
	ref, _ := task.TaskRef.Ref()
	path := filepath.Join(g.stateDir, "task-execution-stops", key.String()+".json")
	var intent stopIntent
	var first bool
	var err error
	if observe {
		b, e := privatefile.Read(path, api.ReviewResponseLimit)
		if errors.Is(e, os.ErrNotExist) {
			return api.UnresolvedStop(key, "task_stop_effect_unconfirmed"), nil
		}
		if e != nil {
			return api.OrchestrationStop{}, e
		}
		err = json.Unmarshal(b, &intent)
	} else {
		intent, first, err = g.claimStop(path, ref)
	}
	if err != nil {
		return api.OrchestrationStop{}, err
	}
	if intent.Scope != ref {
		return api.OrchestrationStop{}, review.ErrStale
	}
	if intent.Result != nil {
		return *intent.Result, nil
	}
	if !first {
		return api.UnresolvedStop(key, "task_stop_effect_unconfirmed"), nil
	}

	// Clearing the caller's transport must not abandon an already-admitted cut.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var stopped api.OrchestrationStop
	if task.TaskOutcome != nil {
		stopped = api.AlreadyEndedStop(*task.TaskOutcome)
	} else {
		b, e := privatefile.Read(filepath.Join(g.stateDir, "agent-task-completions", task.ID+".json"), api.ReviewResponseLimit)
		switch {
		case errors.Is(e, os.ErrNotExist):
			stopped = g.freezeTaskMembers(ctx, task, key)
		case e != nil:
			return api.OrchestrationStop{}, e
		default:
			var sealed taskCompletion
			if json.Unmarshal(b, &sealed) != nil || !sealed.Wait.Subject().Matches(*task.TaskRef) {
				return api.OrchestrationStop{}, review.ErrStale
			}
			outcome, done := sealed.Wait.Outcome()
			if !done {
				return api.OrchestrationStop{}, review.ErrStale
			}
			stopped = api.AlreadyEndedStop(outcome)
		}
	}
	intent.Result = &stopped
	return stopped, saveStop(path, intent)
}

func memberStopKey(key api.OperationKey, member api.OrchestrationSubject) api.OperationKey {
	ref, _ := member.Ref()
	return api.OperationKey{Incarnation: member.Key().Incarnation, ID: api.WorkflowID("task member stop", key.String()+" "+ref)}
}

func (g *Gateway) freezeTaskMembers(ctx context.Context, task api.AgentDelegation, key api.OperationKey) api.OrchestrationStop {
	type member struct {
		input          api.OrchestrationSubject
		digest, prompt string
		notice         *api.OrchestrationPeerNote
	}
	pending := []member{{input: *task.FirstInput, digest: task.FirstDigest, prompt: task.Prompt}}
	seen := map[api.OrchestrationSubject]bool{}
	var members []api.OrchestrationMemberStop
	record := func(scope api.OrchestrationStopScope, receipt api.OrchestrationStop) {
		members = append(members, api.OrchestrationMemberStop{Scope: scope, Receipt: receipt})
	}
	for len(pending) > 0 {
		m := pending[0]
		pending = pending[1:]
		scope := api.StopInput(m.input)
		sub := memberStopKey(key, m.input)
		unknown := api.UnresolvedStop(sub, "task_member_unconfirmed")
		if seen[m.input] {
			record(scope, unknown)
			continue
		}
		seen[m.input] = true
		d, err := g.orchestrationInput(m.input)
		if err != nil || d.Input.Orchestration.Mode != api.OrchestrationIndependent || d.Input.Mode != "queue" ||
			d.OrchestrationClaimant != task.TaskRef.Address().Enrollment || m.digest != "" && m.digest != d.Digest ||
			m.digest == "" && m.prompt != d.Input.Payload || !reflect.DeepEqual(m.notice, d.Input.Orchestration.Notice) {
			record(scope, unknown)
			continue
		}
		r, err := g.orchestrationInputReceipt(ctx, m.input, d)
		if err != nil {
			record(scope, unknown)
			continue
		}
		if r.State == "queued" && r.DispatchEpoch == "" {
			stopped, err := g.peers.StopOrchestration(ctx, scope, sub)
			if err != nil {
				record(scope, unknown)
				continue
			}
			if _, actual, ok := stopped.Confirmed(); ok && len(actual) == 1 && reflect.DeepEqual(actual[0], scope) {
				record(scope, stopped)
				continue
			}
			// Dispatch may have won withdrawal and opened a run with children.
			r, err = g.orchestrationInputReceipt(ctx, m.input, d)
			if err != nil {
				record(scope, unknown)
				continue
			}
		}
		end, terminal := g.orchestrationOutcome(m.input, r)
		out, ended := end.Outcome()
		if _, ok := r.OrchestrationBinding(m.input.Address()); !ok {
			if terminal && ended && r.ActualRoot == "" {
				record(scope, api.AlreadyEndedStop(out))
			} else {
				record(scope, unknown)
			}
			continue
		}
		children, err := g.closeTaskRun(r)
		if err != nil {
			record(scope, unknown)
			continue
		}
		if terminal && !ended {
			if kept, e := g.retainTaskInput(r); e == nil {
				out, ended = taskOutcome(m.input, kept.Result.State, kept.Result.Reason), true
			}
		}
		switch {
		case ended:
			record(scope, api.AlreadyEndedStop(out))
		case terminal:
			record(scope, unknown)
		default:
			record(scope, refuseExclusiveInputStop(m.input.Address(), r))
		}
		for _, id := range children {
			child, err := g.readDelegation(id)
			if err != nil || child.TaskRef == nil || child.TaskRef.Address() != m.input.Address() || child.TaskRef.Key().ID != id ||
				child.Epoch != r.DispatchEpoch || child.Run != r.ActualRoot || !sameTaskConversation(child.Parent, r.Target) {
				record(scope, api.UnresolvedStop(sub, "task_child_unqualified"))
				continue
			}
			childScope := api.StopTask(*child.TaskRef)
			childKey := memberStopKey(key, *child.TaskRef)
			wake := api.InputSubject(m.input.Address(), api.OperationKey{Incarnation: m.input.Key().Incarnation, ID: child.WakeID})
			if !wake.Valid() || child.WakeID != api.WorkflowID("delegated return", id) {
				record(childScope, api.UnresolvedStop(childKey, "task_return_unqualified"))
				continue
			}
			wakeScope := api.StopInput(wake)
			wakeKey := memberStopKey(key, wake)
			withdrawn, err := g.freezeTaskWake(child, wake)
			switch {
			case err != nil:
				record(wakeScope, api.UnresolvedStop(wakeKey, "task_return_unconfirmed"))
			case withdrawn:
				record(wakeScope, api.ConfirmedStop(wakeKey, []api.OrchestrationStopScope{wakeScope}))
			case child.TaskOutcome != nil:
				note := api.OrchestrationFinal(*child.TaskRef, m.input.Address(), *child.TaskOutcome)
				pending = append(pending, member{input: wake, prompt: note.Text(), notice: &note})
			default:
				record(wakeScope, api.UnresolvedStop(wakeKey, "task_return_unconfirmed"))
			}
			if child.TaskOutcome != nil {
				record(childScope, api.AlreadyEndedStop(*child.TaskOutcome))
				continue
			}
			stopped, err := g.peers.StopOrchestration(ctx, childScope, childKey)
			if err != nil {
				stopped = api.UnresolvedStop(childKey, "task_child_stop_unconfirmed")
			}
			record(childScope, stopped)
		}
	}
	if len(members) == 1 {
		if _, affected, ok := members[0].Receipt.Confirmed(); ok {
			return api.ConfirmedStop(key, affected)
		}
	}
	return api.PartialStop(members)
}

func (g *Gateway) stoppedWakePath(t api.AgentDelegation) string {
	ref, _ := t.TaskRef.Ref()
	return filepath.Join(g.stateDir, "task-stopped-wakes", api.WorkflowID("stop return", ref+" "+t.WakeID))
}

func (g *Gateway) taskWakeStopped(t api.AgentDelegation) (bool, error) {
	_, err := os.Stat(g.stoppedWakePath(t))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Serialize with the final local home reservation in driveDelegation. This
// suppresses only a still-unsubmitted return. Claimed wakes stay real inputs.
func (g *Gateway) freezeTaskWake(t api.AgentDelegation, wake api.OrchestrationSubject) (bool, error) {
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	if stopped, err := g.taskWakeStopped(t); stopped || err != nil {
		return stopped, err
	}
	current, err := g.readDelegation(t.ID)
	if err != nil || current.TaskRef == nil || !current.TaskRef.Matches(*t.TaskRef) || current.WakeID != t.WakeID {
		return false, review.ErrStale
	}
	_, err = g.reviews.Delivery(t.Parent.Session.Handle(), t.WakeID)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, review.ErrMissing) {
		return false, err
	}
	// A retained task state can outlive the home it proves had custody.
	switch current.State {
	case "delivered", "return_refused", "disposed", "stopped":
		return false, review.ErrDeliveryUnknown
	}
	if _, _, err = g.reviews.Input(t.WakeID, false); !errors.Is(err, review.ErrMissing) {
		return false, review.ErrStale
	}
	ref, _ := wake.Ref()
	return true, privatefile.WriteFile(g.stoppedWakePath(t), []byte(ref))
}
