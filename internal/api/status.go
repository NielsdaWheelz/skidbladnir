package api

import (
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

// TerminalStatus describes one agent observation or why it is unknown.
// Activity and interaction do not settle work.
type TerminalStatus struct {
	Native      *NativeStatus   `json:"native,omitempty"`
	Activity    Activity        `json:"activity"`
	Interaction Interaction     `json:"interaction"`
	Notice      Notice          `json:"notice,omitempty"`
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
	ActivityStarting Activity = "starting"
	ActivityWorking  Activity = "working"
	ActivityIdle     Activity = "idle"
	ActivityUnknown  Activity = "unknown"
)

type Interaction string

const (
	InteractionNone         Interaction = "none"
	InteractionPermission   Interaction = "permission"
	InteractionQuestion     Interaction = "question"
	InteractionConfirmation Interaction = "confirmation"
	InteractionInput        Interaction = "input"
	InteractionSetup        Interaction = "setup"
	InteractionMenu         Interaction = "menu"
	InteractionUnknown      Interaction = "unknown"
)

func (interaction Interaction) Request() bool {
	switch interaction {
	case InteractionPermission, InteractionQuestion, InteractionConfirmation, InteractionInput, InteractionSetup:
		return true
	default:
		return false
	}
}

func (interaction Interaction) RequestText() string {
	switch interaction {
	case InteractionPermission:
		return "needs permission"
	case InteractionQuestion:
		return "needs answer"
	case InteractionConfirmation:
		return "needs review"
	case InteractionInput:
		return "needs input"
	case InteractionSetup:
		return "needs setup"
	default:
		panic("request without content")
	}
}

// Notice is an abnormal end displayed in the latest native turn.
type Notice string

const (
	NoticeError       Notice = "error"
	NoticeInterrupted Notice = "interrupted"
)

// Text names a displayed notice.
func (n Notice) Text() string {
	switch n {
	case NoticeError:
		return "error shown"
	case NoticeInterrupted:
		return "interruption shown"
	default:
		return ""
	}
}

type StatusSource string

const (
	SourceNative      StatusSource = "native"
	SourceScreen      StatusSource = "screen"
	SourceCodexPane   StatusSource = "codex_pane"
	SourceClaude      StatusSource = "claude"
	SourceTerminal    StatusSource = "terminal"
	SourceUnavailable StatusSource = "unavailable"
)

type StatusReason string

const (
	ReasonLayoutUnknown        StatusReason = "layout_unknown"
	ReasonNativeUnobserved     StatusReason = "native_unobserved"
	ReasonRecognized           StatusReason = "recognized"
	ReasonPartial              StatusReason = "partial"
	ReasonEvidenceClipped      StatusReason = "evidence_clipped"
	ReasonEvidenceConflict     StatusReason = "evidence_conflict"
	ReasonProviderConflict     StatusReason = "provider_conflict"
	ReasonProviderStatusFailed StatusReason = "provider_status_failed"
	ReasonObservationMissing   StatusReason = "observation_missing"
	ReasonProviderUnrecognized StatusReason = "provider_unrecognized"
	ReasonRemoteContext        StatusReason = "remote_context"
	ReasonObservationTimeout   StatusReason = "observation_timeout"
	ReasonProcessFailed        StatusReason = "process_failed"
	ReasonWorkerStatusFailed   StatusReason = "worker_status_failed"
	ReasonWorkerUnavailable    StatusReason = "worker_unavailable"
)

// Valid checks the closed public status contract before a client acts on it.
func (status TerminalStatus) Valid() bool {
	if status.Source == SourceScreen || status.Source == SourceCodexPane || status.Source == SourceClaude {
		if status.Native != nil || status.Attention != (Attention{}) || status.Decision != (PendingDecision{}) {
			return false
		}
		switch status.Activity {
		case ActivityStarting:
			if status.Source != SourceScreen {
				return false
			}
		case ActivityWorking, ActivityIdle, ActivityUnknown:
		default:
			return false
		}
		if status.Interaction != InteractionNone && status.Interaction != InteractionUnknown &&
			status.Interaction != InteractionMenu && !status.Interaction.Request() {
			return false
		}
		if status.Notice != "" && status.Notice != NoticeError && status.Notice != NoticeInterrupted {
			return false
		}
		activity, interaction := status.Activity != ActivityUnknown, status.Interaction != InteractionUnknown
		switch status.Reason {
		case ReasonRecognized:
			return activity && interaction
		case ReasonPartial:
			return activity != interaction
		case ReasonLayoutUnknown:
			return !activity && !interaction
		case ReasonEvidenceClipped, ReasonEvidenceConflict:
			return !activity || !interaction
		case ReasonProviderConflict:
			return status.Source == SourceClaude && !activity && status.Interaction == InteractionInput
		case ReasonProviderStatusFailed:
			return status.Source == SourceClaude && !activity
		}
		return false
	}
	if status.Notice != "" {
		return false
	}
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
	workerRequest := status.Interaction == InteractionPermission || status.Interaction == InteractionQuestion
	if status.Decision != (PendingDecision{}) && (!status.Decision.Valid() || !workerRequest) {
		return false
	}
	switch status.Reason {
	case ReasonRecognized:
		return status.Source == SourceTerminal &&
			(status.Activity == ActivityIdle || status.Activity == ActivityWorking) &&
			(status.Interaction == InteractionNone || workerRequest) &&
			attention.valid()
	case ReasonWorkerUnavailable:
		return status.Source == SourceUnavailable && status.Activity == ActivityUnknown &&
			status.Interaction == InteractionUnknown && attention.valid() && attention.Kind != ""
	case ReasonProviderUnrecognized, ReasonRemoteContext, ReasonLayoutUnknown:
		if status.Source != SourceTerminal {
			return false
		}
	case ReasonObservationMissing, ReasonObservationTimeout, ReasonProcessFailed, ReasonWorkerStatusFailed:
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
	case ReasonObservationMissing, ReasonObservationTimeout, ReasonProcessFailed, ReasonWorkerStatusFailed:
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
func PresentStatus(status TerminalStatus, localAgent bool, open SessionOpen, now time.Time) StatusPresentation {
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
		if open.Kind == "managed" {
			view.Label = "worker status unavailable"
		}
	case !localAgent:
		view.Sign, view.Label = SignTerminal, "terminal"
	case status.Interaction.Request():
		view.Sign, view.Label, view.WorkContinues = SignRequest, status.Interaction.RequestText(), working
		if attentionLabel != "" {
			view.Detail = status.Attention.Text()
		} else if status.Notice != "" {
			view.Detail = status.Notice.Text()
		}
	case status.Notice != "":
		view.Sign, view.Label, view.WorkContinues = SignTerminal, status.Notice.Text(), working
		if status.Notice == NoticeError {
			view.Sign = SignError
		}
		if status.Interaction == InteractionMenu {
			view.Detail = "menu open"
		}
	case status.Interaction == InteractionMenu:
		view.Sign, view.Label, view.WorkContinues = SignTerminal, "menu open", working
	case working || status.Activity == ActivityStarting:
		view.Sign, view.Label = SignWorking, string(status.Activity)
	case status.Activity == ActivityIdle && status.Interaction == InteractionNone:
		view.Sign, view.Label = SignIdle, "idle"
	case status.Activity == ActivityIdle && status.Interaction == InteractionUnknown:
		view.Sign, view.Label, view.Detail = SignUnknown, "idle", "input state unknown"
	case (status.Source == SourceScreen || status.Source == SourceCodexPane || status.Source == SourceClaude) && status.Interaction == InteractionNone:
		view.Sign, view.Label = SignUnknown, "activity unknown"
	default:
		view.Sign, view.Label = SignUnknown, "status unknown"
	}
	if localAgent && (status.Source == SourceScreen || status.Source == SourceTerminal || attentionLabel != "") {
		if status.Source != SourceScreen && open.Kind == "managed" {
			view.Evidence = "worker status"
		} else {
			view.Evidence = "inferred from terminal"
		}
	}
	if localAgent && status.Source == SourceCodexPane {
		view.Evidence = "native codex pane"
	}
	if localAgent && status.Source == SourceClaude {
		view.Evidence = "claude session status"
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
	case ReasonPartial:
		view.Reason = "only part of the terminal status is visible"
	case ReasonEvidenceClipped:
		view.Reason = "required screen region clipped"
	case ReasonEvidenceConflict:
		view.Reason = "current screen signals conflict"
	case ReasonProviderConflict:
		view.Reason = "claude and the terminal show different requests"
	case ReasonProviderStatusFailed:
		view.Reason = "claude did not report this foreground session"
	case ReasonObservationMissing:
		view.Reason = "waiting for a current terminal observation"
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
