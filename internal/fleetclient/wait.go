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
	if failure := client.requireRawTerminal(ctx, resolved); failure != nil {
		return Result{Error: failure}
	}
	result := WaitResult{Target: Ref{resolved.ref}, Outcome: "timeout"}
	changed := make(chan struct{}, 1)
	const retry = 5 * time.Second
	go func() {
		for ctx.Err() == nil {
			watch, err := client.openCurrentWatch(ctx, resolved.peer)
			if err == nil {
				for {
					if _, err := watch.Next(); err != nil {
						break
					}
					select {
					case changed <- struct{}{}:
					default:
					}
				}
				_ = watch.Close()
			}
			timer := time.NewTimer(retry)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	// justify-polling: the target remains pinned when the change stream disconnects.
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
			if sampled.Error.Code == "TerminalTargetChanged" || sampled.Error.Code == "SessionNotFound" || sampled.Error.Code == "SessionIdentityMismatch" {
				result.Outcome = "target_changed"
				return success(result)
			}
			return sampled
		}
		matched := false
		inspected := sampled.Value.(api.Inspect)
		status := inspected.TerminalStatus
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
		timer := time.NewTimer(retry)
		select {
		case <-changed:
			timer.Stop()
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
	result := client.call(ctx, destination.peer, operation, ref.TmuxID, encoded)
	if !result.OK {
		return result
	}
	if a := result.Value.(api.Inspect).Agent; a != nil && (a.PaneID != ref.PaneID || !knownProfileProvider(a.Provider) || a.Provider == "" ||
		!(api.PeerForeground{PID: a.PID, StartIdentity: a.StartIdentity}).ValidProcess()) {
		return Failed("protocol_error", "not_sent")
	}
	return result
}
