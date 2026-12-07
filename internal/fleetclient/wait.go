package fleetclient

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (client *Client) wait(parent context.Context, request Request) Result {
	if parent.Err() != nil {
		return Failed("cancelled", "not_sent")
	}
	ctx, cancel := context.WithTimeout(parent, request.WaitTimeout)
	defer cancel()
	resolveContext, cancelResolve := context.WithTimeout(ctx, Timeout)
	resolved, failure := client.resolve(resolveContext, request)
	cancelResolve()
	if parent.Err() != nil {
		return Failed("cancelled", "not_sent")
	}
	if failure != nil {
		return Result{Error: failure}
	}
	captured := resolved.ref
	result := WaitResult{Target: Ref{captured}, Outcome: "timeout"}
	var writer api.PeerForeground
	// justify-polling: one foreground waiter watches one captured target. Each
	// sample finishes before the next five-second cadence; no work is mutated.
	for {
		if parent.Err() != nil {
			return Failed("cancelled", "not_sent")
		}
		if ctx.Err() != nil {
			return success(result)
		}
		sampleContext, cancelSample := context.WithTimeout(ctx, Timeout)
		sampled := client.inspect(sampleContext, resolved, false)
		cancelSample()
		if parent.Err() != nil {
			return Failed("cancelled", "not_sent")
		}
		if ctx.Err() != nil {
			return success(result)
		}
		if !sampled.OK {
			if sampled.Error.Code == "TerminalTargetChanged" || sampled.Error.Code == "SessionNotFound" || sampled.Error.Code == "SessionIdentityMismatch" || captured.ConversationID != "" && sampled.Error.Code == "ReviewSourceOffline" {
				result.Outcome = "target_changed"
				return success(result)
			}
			return sampled
		}
		matched := false
		inspected := sampled.Value.(api.Inspect)
		if captured.ConversationID != "" {
			current := inspected.Review.Target.Foreground
			if writer.PID != 0 && current != writer {
				result.Outcome = "target_changed"
				return success(result)
			}
			writer = current
		}
		status := inspected.TerminalStatus
		if status.Source == api.SourceUnavailable {
			return Failed("TerminalUnavailable", "not_sent")
		}
		result.TerminalStatus = &status
		// Each state tests its own dimensions; an unknown tested dimension never matches.
		switch request.State {
		case "idle":
			matched = status.Activity == api.ActivityIdle && status.Interaction == api.InteractionNone
		case "working":
			matched = status.Activity == api.ActivityWorking
		case "needs-input":
			// A human request, whatever the activity, notice, source or reason; menus,
			// notices and readiness never qualify (the producer only reports a request
			// from a terminal source). The sample is fresh by construction.
			matched = status.Interaction.Request()
		default:
			panic("terminal wait state was not validated") // justify-defect: skid parse admits only these three states.
		}
		if matched {
			result.Outcome = "matched"
			return success(result)
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			if parent.Err() != nil {
				return Failed("cancelled", "not_sent")
			}
			return success(result)
		case <-timer.C:
		}
	}
}

func (client *Client) inspect(ctx context.Context, destination resolved, explain bool) Result {
	ref := destination.ref
	if ref.ConversationID != "" {
		var out api.Inspect
		if err := client.Review(ctx, ref.Machine, http.MethodGet, "/v1/sessions/"+ref.ConversationID+"/managed/inspect", nil, &out); err != nil {
			return reviewFailure(err)
		}
		if out.Review == nil || !managedTargetMatches(ref, out.Review.Target) {
			return Failed("ReviewStale", "not_sent")
		}
		return success(out)
	}
	operation := "terminal_inspect"
	body := map[string]any{"identityToken": ref.IdentityToken, "paneId": ref.PaneID}
	if ref.Root != "" {
		body["root"] = ref.Root
	}
	if ref.Generation != "" {
		body["generation"] = ref.Generation
	}
	if explain {
		body["explain"] = true
		operation = "terminal_explain"
	}
	encoded, _ := json.Marshal(body)
	return client.call(ctx, destination.peer, operation, ref.TmuxID, encoded)
}
