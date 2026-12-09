// Package fleetview is the cli's and the tui's wording of fleetclient's decoded facts: a
// row's status with the client's stale and ready overlays, recovery notices, failure and
// receipt messages and group headings. Nothing here reaches the wire; the host's copy is api's.
package fleetview

import (
	"fmt"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
)

// InventoryProblem describes the read, including any snapshot the caller still displays.
func InventoryProblem(peer fleetclient.Peer, now time.Time) string {
	switch peer.Error.Code {
	case "Unauthenticated":
		return "pairing required"
	case "MachineIdentityMismatch":
		return "machine identity changed"
	case "SessionStoreChanged":
		return "session store changed · refreshing sessions"
	case "LifecycleProtocolMismatch":
		return "update required"
	}
	message := "could not load sessions"
	if !peer.ReceivedAt.IsZero() {
		message = "could not refresh sessions"
	}
	if peer.Error.Code == "read_timeout" {
		message = "session list timed out"
	}
	if !peer.ReceivedAt.IsZero() {
		seconds := max(0, int(now.Sub(peer.ReceivedAt)/time.Second))
		message += fmt.Sprintf(" · last updated %d s ago", seconds)
	}
	return message
}

// QueueRank orders the needs-input collection. A negative rank excludes the sign.
func QueueRank(sign api.StatusSign) int {
	switch sign {
	case api.SignRequest:
		return 0
	case api.SignError:
		return 1
	case api.SignReady:
		return 2
	default:
		return -1
	}
}

// StatusView is the status shared by the cli and the desktop browser. State
// joins the label, detail and evidence for surfaces with room for all three.
type StatusView struct {
	Sign          api.StatusSign
	WorkContinues bool
	Label, Detail string
	State         string
	Reason        string
}

// ProjectStatus adds inventory freshness and the hub's pending ready to the
// host's projection. A stale view keeps its last observed words.
func ProjectStatus(session fleetclient.Session, fresh, ready bool, now time.Time) StatusView {
	host := api.PresentStatus(session.TerminalStatus, session.Agent != nil && session.Connection == nil, session.Open, now)
	view := StatusView{
		Sign: host.Sign, WorkContinues: host.WorkContinues,
		Label: host.Label, Detail: host.Detail, Reason: host.Reason,
	}
	switch {
	case !fresh:
		view.Sign, view.WorkContinues, view.Label = api.SignUnknown, false, host.Label+" · stale"
	case host.Sign == api.SignIdle && ready:
		view.Sign, view.Label = api.SignReady, "ready"
	}
	view.State = view.Label
	for _, fact := range []string{view.Detail, host.Evidence} {
		if fact != "" {
			view.State += " · " + fact
		}
	}
	return view
}

// RecoveryNotice only projects fresh inventory; retained rows make no recovery
// claim. The host words the notice; the client adds its label and the save
// time in the local zone.
func RecoveryNotice(peer fleetclient.Peer) (text string, failure bool) {
	if !peer.OK || peer.Recovery == nil {
		return "", false
	}
	notice := peer.Recovery.Notice()
	if notice == nil {
		return "", false
	}
	text = peer.Label + ": " + notice.Summary
	if notice.Action != "" {
		save := "no confirmed save"
		if savedAt := peer.Recovery.SavedAt; savedAt != nil {
			save = "last confirmed save: " + savedAt.In(time.Local).Format("2006-01-02 15:04:05 utc-07:00")
		}
		text += ". " + save + ". " + notice.Action
	}
	return text, peer.Recovery.State == api.RecoveryBroken
}

// NamingErrorMessage returns the gateway's wording for a confirmed naming refusal.
func NamingErrorMessage(failure fleetclient.Failure) string {
	if failure.Dispatch != "not_sent" {
		return ""
	}
	switch failure.Code {
	case "SessionNameInvalid", "SessionNameConflict", "SessionNameChanged":
		return strings.TrimSpace(displaytext.SingleLine(failure.Message))
	default:
		return ""
	}
}

// ErrorMessage is shared by command output and the desktop browser.
func ErrorMessage(failure fleetclient.Failure, request fleetclient.Request) string {
	if (request.Operation == "start" || request.Operation == "shell") && !failure.Target.IsZero() {
		return "terminal was created (" + failure.Target.Handle() + "); creation follow-up failed. refresh to inspect it."
	}
	switch failure.Code {
	case "ManagedCloseBlocked":
		return "the agent could not confirm it stopped. inspect current work, then close the session."
	case "ManagedCloseUnconfirmed":
		return "native stop unconfirmed. the terminal remains open; inspect current work before closing again."
	case "ManagedWriterExitUnconfirmed":
		return "the terminal closed. local agent exit is unconfirmed."
	}
	if failure.Dispatch == "unknown" {
		if request.Operation == "rename" {
			return "name change outcome unknown. checking tmux."
		}
		if request.Operation == "group" {
			return "group change outcome unknown. checking tmux."
		}
		if request.Operation == "start" || request.Operation == "shell" {
			return "could not confirm terminal creation. refresh before taking another action."
		}
		if request.Operation == "set-parent" {
			return "parent change unconfirmed."
		}
		if request.Operation == "settle-parent" {
			return "parent change settlement unconfirmed."
		}
		if request.Operation == "close" {
			if request.TerminalOnly {
				return "could not confirm terminal deletion. refresh before taking another action."
			}
			return "could not confirm the close. refresh and inspect the selected sessions before taking another action."
		}
		return "could not confirm terminal input. inspect the terminal before trying again."
	}
	if message := NamingErrorMessage(failure); message != "" {
		return message
	}
	if message := api.ProfileUnavailableText(failure.Code); message != "" {
		return message
	}
	switch failure.Code {
	case "TerminalTargetChanged", "SessionIdentityMismatch", "SessionNotFound":
		return "the terminal changed. refresh before trying again."
	case "TerminalUnavailable":
		return "terminal action unavailable. open the terminal or refresh before trying again."
	case "ParentUnavailable":
		return "run from a skid terminal or select an existing session with --parent."
	case "BranchChanged":
		if failure.Message != "" {
			return failure.Message
		}
		return "the branch changed. open a fresh preview."
	case "BranchPending", "BranchUnresolved":
		if failure.Message != "" {
			return failure.Message
		}
		return "branch membership is unresolved. inspect the involved machines."
	case "BranchProtocolMismatch", "BranchCycle", "ParentEditPending", "PassageProtocolMismatch", "PassageWorkerMismatch":
		if failure.Message != "" {
			return failure.Message
		}
		return failure.Code + " (" + failure.Dispatch + ")"
	case "ParentEditAborted":
		return "parent change canceled. review before saving again."
	case "BranchConfirmationRequired":
		return "confirm the complete branch from an interactive terminal or the session browser."
	default:
		return failure.Code + " (" + failure.Dispatch + ")"
	}
}

func WriteText(operation string, receipt api.WriteResult) string {
	if receipt.Outcome == "unknown" {
		return "could not confirm terminal input. inspect the terminal before trying again."
	}
	switch operation {
	case "stop":
		return "interrupt key sent; stopping is unconfirmed."
	case "text", "send":
		return "text sent; acceptance is unconfirmed."
	default:
		return "keys sent; acceptance is unconfirmed."
	}
}

func GroupHeading(label group.Label) string {
	if label.IsUnassigned() {
		return "unassigned"
	}
	return label.String()
}
