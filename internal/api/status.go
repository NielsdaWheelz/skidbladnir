package api

import (
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

// TerminalStatus describes one managed-worker observation, or the reason
// the worker's state is unknown. Activity and interaction do not settle work.
type TerminalStatus struct {
	Native      *NativeStatus   `json:"native,omitempty"`
	Activity    Activity        `json:"activity"`
	Interaction Interaction     `json:"interaction"`
	Source      StatusSource    `json:"source"`
	Reason      StatusReason    `json:"reason"`
	Attention   Attention       `json:"attention,omitzero"`
	Decision    PendingDecision `json:"decision,omitzero"`
}

// PendingDecision addresses one provider request without publishing its prompt or choices.
type PendingDecision struct {
	Account   string `json:"account"`
	Thread    string `json:"thread"`
	Epoch     string `json:"epoch"`
	ID        string `json:"id"`
	RequestID string `json:"requestId,omitempty"`
}

func (d PendingDecision) Valid() bool {
	return ValidSHA256(d.Account) && ValidReviewWorkID(d.Thread) && ValidUUID(d.Epoch) &&
		ValidReviewWorkID(d.ID) && (d.RequestID == "" || ValidReviewWorkID(d.RequestID))
}

type Activity string

const (
	ActivityWorking Activity = "working"
	ActivityIdle    Activity = "idle"
	ActivityUnknown Activity = "unknown"
)

type Interaction string

const (
	InteractionNone       Interaction = "none"
	InteractionPermission Interaction = "permission"
	InteractionQuestion   Interaction = "question"
	InteractionUnknown    Interaction = "unknown"
)

func (interaction Interaction) Request() bool {
	return interaction == InteractionPermission || interaction == InteractionQuestion
}

func (interaction Interaction) RequestText() string {
	switch interaction {
	case InteractionPermission:
		return "needs permission"
	case InteractionQuestion:
		return "needs answer"
	default:
		panic("request without content")
	}
}

type StatusSource string

const (
	SourceNative      StatusSource = "native"
	SourceTerminal    StatusSource = "terminal"
	SourceUnavailable StatusSource = "unavailable"
)

type StatusReason string

const (
	ReasonLayoutUnknown        StatusReason = "layout_unknown"
	ReasonNativeUnobserved     StatusReason = "native_unobserved"
	ReasonRecognized           StatusReason = "recognized"
	ReasonProviderUnrecognized StatusReason = "provider_unrecognized"
	ReasonRemoteContext        StatusReason = "remote_context"
	ReasonObservationTimeout   StatusReason = "observation_timeout"
	ReasonProcessFailed        StatusReason = "process_failed"
	ReasonWorkerStatusFailed   StatusReason = "worker_status_failed"
	ReasonWorkerUnavailable    StatusReason = "worker_unavailable"
)

// Valid checks the closed public status contract before a client acts on it.
func (status TerminalStatus) Valid() bool {
	if status.Source == SourceNative {
		if status.Attention != (Attention{}) || status.Decision != (PendingDecision{}) {
			return false
		}
		if status.Reason == ReasonNativeUnobserved {
			return status.Native == nil && status.Activity == ActivityUnknown && status.Interaction == InteractionUnknown
		}
		if status.Native == nil || !status.Native.Valid() || status.Reason != ReasonRecognized {
			return false
		}
		return status.Activity == status.Native.Activity() && status.Interaction == status.Native.Interaction()
	}
	if status.Native != nil {
		return false
	}
	attention := status.Attention
	if status.Decision != (PendingDecision{}) && (!status.Decision.Valid() || !status.Interaction.Request()) {
		return false
	}
	switch status.Reason {
	case ReasonRecognized:
		return status.Source == SourceTerminal &&
			(status.Activity == ActivityIdle || status.Activity == ActivityWorking) &&
			(status.Interaction == InteractionNone || status.Interaction.Request()) &&
			attention.valid()
	case ReasonWorkerUnavailable:
		return status.Source == SourceUnavailable && status.Activity == ActivityUnknown &&
			status.Interaction == InteractionUnknown && attention.valid() && attention.Kind != ""
	case ReasonProviderUnrecognized, ReasonRemoteContext, ReasonLayoutUnknown:
		if status.Source != SourceTerminal {
			return false
		}
	case ReasonObservationTimeout, ReasonProcessFailed, ReasonWorkerStatusFailed:
		if status.Source != SourceUnavailable {
			return false
		}
	default:
		return false
	}
	return status.Activity == ActivityUnknown && status.Interaction == InteractionUnknown && attention == (Attention{})
}

// UnknownStatus records an unknown observation without a worker report.
func UnknownStatus(reason StatusReason) TerminalStatus {
	var source StatusSource
	switch reason {
	case ReasonNativeUnobserved:
		source = SourceNative
	case ReasonProviderUnrecognized, ReasonRemoteContext, ReasonLayoutUnknown:
		source = SourceTerminal
	case ReasonObservationTimeout, ReasonProcessFailed, ReasonWorkerStatusFailed:
		source = SourceUnavailable
	default:
		panic("unknown terminal status requires an unclassifying reason") // justify-defect: callers pass a constant reason.
	}
	return TerminalStatus{Activity: ActivityUnknown, Interaction: InteractionUnknown, Source: source, Reason: reason}
}

// StatusSign identifies the status at a glance. Clients choose its glyph and ink.
type StatusSign string

const (
	SignRequest  StatusSign = "request"
	SignError    StatusSign = "error"
	SignWorking  StatusSign = "working"
	SignIdle     StatusSign = "idle"
	SignUnknown  StatusSign = "unknown"
	SignTerminal StatusSign = "terminal"
	SignReady    StatusSign = "ready" // client overlay only
)

// StatusPresentation is the host's sign and wording of one observation.
type StatusPresentation struct {
	Sign          StatusSign `json:"sign"`
	WorkContinues bool       `json:"workContinues"`
	Label         string     `json:"label"`
	Detail        string     `json:"detail,omitempty"`
	Evidence      string     `json:"evidence,omitempty"`
	Reason        string     `json:"-"` // explains without terminal content
}

// PresentStatus renders a status. A zero clock keeps the absolute timestamp on the wire.
func PresentStatus(status TerminalStatus, localAgent bool, now time.Time) StatusPresentation {
	if !status.Valid() {
		panic("invalid terminal status") // justify-defect: producers and fleet clients enforce Valid.
	}
	working := status.Activity == ActivityWorking
	var view StatusPresentation
	attentionLabel, attentionDetail := status.Attention.labelDetail()
	switch {
	case localAgent && attentionLabel != "" && !status.Interaction.Request():
		view.Sign, view.Label, view.Detail, view.WorkContinues = SignError, attentionLabel, attentionDetail, working
	case status.Source == SourceUnavailable:
		view.Sign, view.Label = SignUnknown, "status unavailable"
	case !localAgent:
		view.Sign, view.Label = SignTerminal, "terminal"
	case status.Interaction.Request():
		view.Sign, view.Label, view.WorkContinues = SignRequest, status.Interaction.RequestText(), working
		if attentionLabel != "" {
			view.Detail = status.Attention.Text()
		}
	case working:
		view.Sign, view.Label = SignWorking, "working"
	case status.Activity == ActivityIdle && status.Interaction == InteractionNone:
		view.Sign, view.Label = SignIdle, "idle"
	default:
		view.Sign, view.Label = SignUnknown, "status unknown"
	}
	if localAgent && (status.Source == SourceTerminal || attentionLabel != "") {
		view.Evidence = "worker status"
	}
	if status.Source == SourceNative {
		view.Evidence = "native agy"
		if n := status.Native; n != nil {
			if !status.Interaction.Request() {
				view.Label = n.State
				if n.State == "tool_use" {
					view.Label = "using tool"
				}
				if n.State == "error" {
					view.Sign = SignError
				}
			}
			reported := n.ObservedAt.UTC().Format(time.RFC3339)
			if !now.IsZero() && !n.ObservedAt.After(now) {
				reported = displaytext.Countdown(n.ObservedAt.Sub(now), now)
			}
			view.Detail = "last reported " + reported
			if n.Model != "" {
				view.Detail += " · " + n.Model
			}
			if n.Effort != "" {
				view.Detail += " · " + n.Effort
			}
			if u := n.ContextUsedPercent; u != nil {
				view.Detail += " · context " + strconv.FormatFloat(*u, 'f', -1, 64) + "% used"
			}
		}
	}
	if view.WorkContinues {
		if view.Detail != "" {
			view.Detail += " · "
		}
		view.Detail += "work continues"
	}
	switch status.Reason {
	case ReasonLayoutUnknown:
		view.Reason = "stock terminal layout unrecognized"
	case ReasonRecognized:
		if status.Source == SourceNative {
			view.Reason = "native activity reported"
		} else {
			view.Reason = "agent status available"
		}
	case ReasonNativeUnobserved:
		view.Reason = "waiting for native activity"
	case ReasonProviderUnrecognized:
		view.Reason = "ordinary terminal"
	case ReasonRemoteContext:
		view.Reason = "remote shell; agent status unknown"
	case ReasonObservationTimeout:
		view.Reason = "terminal observation timed out"
	case ReasonWorkerStatusFailed:
		view.Reason = "worker status could not be read"
	case ReasonWorkerUnavailable:
		view.Reason = "worker reported " + attentionLabel
	case ReasonProcessFailed:
		view.Reason = "foreground process could not be identified"
	}
	if view.Sign == SignUnknown {
		view.Reason += "; open the terminal to inspect"
	}
	return view
}
