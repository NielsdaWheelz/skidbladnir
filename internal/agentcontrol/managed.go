package agentcontrol

import (
	"encoding/json"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

func workerStatus(value managedworker.Response, account string, predatesRequests bool) api.TerminalStatus {
	if request := value.Request; request != nil && (value.State != "needs-input" || !request.Valid()) {
		return api.UnknownStatus(api.ReasonWorkerStatusFailed)
	}
	attention := api.AttentionForReason(value.Attention.Reason)
	if attention.Kind != value.Attention.Kind {
		attention = api.Attention{}
	}
	const lastRFC3339Second = 253402300799 // 9999-12-31 23:59:59 UTC
	var reset int64
	if attention.Kind == "usage_limit" && json.Unmarshal(value.Attention.ResetsAt, &reset) == nil && reset > 0 && reset <= lastRFC3339Second {
		attention.ResetsAt = time.Unix(reset, 0).UTC()
	}
	status := api.TerminalStatus{Source: api.SourceTerminal, Reason: api.ReasonRecognized, Interaction: api.InteractionNone, Attention: attention}
	switch value.State {
	case "idle":
		status.Activity = api.ActivityIdle
	case "working", "needs-input":
		status.Activity = api.ActivityWorking
	case "unavailable":
		if attention.Kind == "" {
			attention = api.AttentionForReason("connection_lost")
		}
		return api.TerminalStatus{
			Source: api.SourceUnavailable, Reason: api.ReasonWorkerUnavailable,
			Activity: api.ActivityUnknown, Interaction: api.InteractionUnknown,
			Attention: attention,
		}
	default:
		return api.UnknownStatus(api.ReasonWorkerStatusFailed)
	}
	if request := value.Request; request != nil {
		switch request.Kind {
		case api.RequestApproval:
			status.Interaction = api.InteractionPermission
		case api.RequestQuestion:
			status.Interaction = api.InteractionQuestion
		}
		decision := api.RequestDecision{
			Account: account, Thread: value.Thread, Handle: request.Handle,
			Summary: request.Summary, Requester: request.Requester,
		}
		if decision.Valid() {
			status.Decision = decision
		}
	} else if value.State == "needs-input" {
		if !predatesRequests {
			return api.UnknownStatus(api.ReasonWorkerStatusFailed)
		}
		status.Interaction = api.InteractionPermission
	}

	return status
}
