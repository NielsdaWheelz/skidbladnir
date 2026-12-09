package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

type stopIntent struct {
	Scope     string                    `json:"scope"`
	TaskInput *api.OrchestrationSubject `json:"taskInput,omitempty"`
	Result    *api.OrchestrationStop    `json:"result,omitempty"`
}

// A replay can observe worker evidence or this recorded preflight decision.
func (g *Gateway) claimStop(path, scope string) (prior stopIntent, first bool, err error) {
	g.delegationMu.Lock()
	defer g.delegationMu.Unlock()
	raw, err := privatefile.Read(path, api.ReviewResponseLimit)
	if err == nil {
		err = json.Unmarshal(raw, &prior)
		if err == nil && prior.Scope != scope {
			err = review.ErrStale
		}
		return prior, false, err
	}
	if !errors.Is(err, os.ErrNotExist) {
		return prior, false, err
	}
	prior = stopIntent{Scope: scope}
	return prior, true, saveStop(path, prior)
}

func saveStop(path string, intent stopIntent) error {
	doc, err := json.Marshal(intent)
	if err != nil {
		return err
	}
	return privatefile.WriteFile(path, doc)
}

// Only the first caller may request the cut. Every retry observes the original execution owner.
func (g *Gateway) stopOrchestrationTask(ctx context.Context, subject api.OrchestrationSubject, key api.OperationKey, path string, intent stopIntent, first bool) (api.OrchestrationStop, error) {
	task, err := g.readOrchestrationTask(subject)
	if err != nil {
		return api.OrchestrationStop{}, err
	}
	if first {
		switch {
		case task.TaskOutcome != nil:
			intent.Result = new(api.AlreadyEndedStop(*task.TaskOutcome))
		case task.FirstInput == nil || task.State == "disposed":
			intent.Result = new(api.RefusedStop("task_first_input_unavailable", nil))
		default:
			intent.TaskInput = task.FirstInput
		}
		g.delegationMu.Lock()
		err = saveStop(path, intent)
		g.delegationMu.Unlock()
		if err != nil {
			return api.OrchestrationStop{}, err
		}
		if intent.Result != nil {
			return *intent.Result, nil
		}
	}
	if intent.TaskInput == nil {
		return api.UnresolvedStop(key, "task_stop_effect_unconfirmed"), nil
	}
	if task.FirstInput == nil || !intent.TaskInput.Matches(*task.FirstInput) || task.Machine != intent.TaskInput.Address().Host {
		return api.OrchestrationStop{}, review.ErrStale
	}
	request := taskCompletionRead{Source: g.machine.String(), Task: subject, Freeze: &key, ObserveFreeze: !first}
	var result taskFreezeResult
	if err := g.peers.Review(ctx, task.Machine, http.MethodPut, api.AgentDelegationsPath+task.ID+"/completion", request, &result); err != nil {
		return api.UnresolvedStop(key, "task_stop_effect_unconfirmed"), nil
	}
	if !result.Task.Matches(subject) || result.Key != key || result.Receipt.Kind() == "" {
		return api.OrchestrationStop{}, review.ErrStale
	}
	if result.Receipt.Kind() != "unresolved" {
		g.delegationMu.Lock()
		defer g.delegationMu.Unlock()
		intent.Result = &result.Receipt
		err = saveStop(path, intent)
	}
	return result.Receipt, err
}
