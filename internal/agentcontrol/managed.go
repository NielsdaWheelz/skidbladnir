package agentcontrol

import (
	"encoding/json"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

func workerStatus(value managedworker.Response, predatesRequests bool) api.TerminalStatus {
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
		if !request.Valid() {
			return api.UnknownStatus(api.ReasonWorkerStatusFailed)
		}
		switch request.Kind {
		case api.RequestApproval:
			status.Interaction = api.InteractionPermission
		case api.RequestQuestion:
			status.Interaction = api.InteractionQuestion
		}
	} else if value.State == "needs-input" {
		if !predatesRequests {
			return api.UnknownStatus(api.ReasonWorkerStatusFailed)
		}
		status.Interaction = api.InteractionPermission
	}

	return status
}
