package agentcontrol

import (
	"context"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
)

// ObserveNative observes only the captured terminal and its foreground.
func (service *Service) ObserveNative(ctx context.Context, row sessions.Session) sessions.Session {
	a := row.Agent
	if a != nil && a.WorkerSocket != "" {
		return row
	}
	switch {
	case row.ActiveProcessFailed(), row.Connection != nil, a == nil:
		row.TerminalStatus, _ = terminalStatus(row)
	case a.Provider == agentruntime.ProviderAntigravity:
		row.TerminalStatus = api.UnknownStatus(api.ReasonNativeUnobserved)
		if sample, found := agynative.Read(row.IdentityToken, row.ActivePaneID, a.PID, a.StartIdentity); found {
			row.TerminalStatus = sample.Status.TerminalStatus()
			if profile, ok := service.sessions.Profile(a.CandidateProfile); ok && profile.Supports(api.LaunchNative) &&
				profile.AccountEmail != "" && strings.EqualFold(profile.AccountEmail, sample.Login) {
				a.Profile = profile.Key
				row.AgentLabel = profile.Label
			}
		}
	default:
		read, status := service.readNative(ctx, row)
		row.TerminalStatus, row.Selection = status, read.selection
	}
	return row
}

// ObserveAgySelection reads the renderer on the selected foreground. Activity
// and account attribution come from the separate agy callback.
func (service *Service) ObserveAgySelection(ctx context.Context, row sessions.Session) sessionselection.Selection {
	frame, err := service.sessions.ObserveNativeScreen(ctx, row)
	if err != nil {
		return sessionselection.Selection{}
	}
	return agySelection(parseScreen(frame))
}

// ObserveManaged reads one selection and status from the exact registry writer.
func (service *Service) ObserveManaged(ctx context.Context, row sessions.Session, binding api.ManagedBinding) (sessions.Session, bool) {
	deadline, _ := ctx.Deadline()
	budget := int(max(0, time.Until(deadline).Milliseconds()))
	a := row.Agent
	if a == nil || a.WorkerSocket == "" || row.ConversationID != binding.Conversation || row.ConversationAccount != binding.Account.Scope() {
		return row, false
	}
	reply, err := managedworker.CallWriter(ctx, a.WorkerSocket, a.PID, a.StartIdentity,
		managedworker.Request{Op: "status", StatusBudgetMS: &budget})
	if err != nil || reply.SessionProtocol != api.ManagedSessionProtocol ||
		reply.ExecutionBackend != managedworker.ExecutionBackend || reply.Selection == nil ||
		reply.Thread != binding.Conversation || reply.Epoch != binding.Epoch {
		return row, false
	}
	row.Selection = *reply.Selection
	row.TerminalStatus = workerStatus(reply, false)
	if request := reply.Request; request != nil {
		if reply.State != "needs-input" || !request.Valid() {
			row.TerminalStatus = api.UnknownStatus(api.ReasonWorkerStatusFailed)
		} else {
			row.TerminalStatus.Decision = api.RequestDecision{
				Account: binding.Account.Scope(), Thread: binding.Conversation, Handle: request.Handle,
				Summary: request.Summary, Requester: request.Requester,
			}
		}
	}
	return row, true
}
