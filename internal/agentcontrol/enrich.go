package agentcontrol

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
)

// ObserveNativeScreens updates terminal facts without waiting for profile commands.
func (service *Service) ObserveNativeScreens(ctx context.Context, rows []sessions.Session) {
	var group sync.WaitGroup
	for i, row := range rows {
		group.Go(func() {
			target := service.claudeTarget(ctx, row)
			rows[i] = service.observeNative(ctx, row, target, nil, true)
		})
	}
	group.Wait()
}

// ObserveNativeBatch shares a provider query across all its panes. The caller
// can publish each profile independently by passing that profile's rows.
func (service *Service) ObserveNativeBatch(ctx context.Context, rows []sessions.Session) {
	targets := make([]claudeTarget, len(rows))
	var selections sync.WaitGroup
	for i, row := range rows {
		selections.Go(func() { targets[i] = service.claudeTarget(ctx, row) })
	}
	selections.Wait()
	lists := make(map[agentruntime.Profile]func() []claudeEntry)
	for _, target := range targets {
		if target.thread != "" && lists[target.profile] == nil {
			lists[target.profile] = sync.OnceValue(func() []claudeEntry { return service.claudeList(ctx, target.profile) })
		}
	}
	var probes sync.WaitGroup
	for i, row := range rows {
		probes.Go(func() {
			target := targets[i]
			var entries []claudeEntry
			if target.thread != "" {
				entries = lists[target.profile]()
			}
			rows[i] = service.observeNative(ctx, row, target, entries, false)
		})
	}
	probes.Wait()
}

func (service *Service) observeNative(ctx context.Context, row sessions.Session, target claudeTarget, entries []claudeEntry, screenOnly bool) sessions.Session {
	row.ObservedClaudeThread = ""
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
		read, _, err := service.readNativeFrame(ctx, row, target, entries, screenOnly)
		if err != nil {
			row.TerminalStatus = api.UnknownStatus(api.ReasonProcessFailed)
		} else {
			row.TerminalStatus, row.Selection, row.ObservedClaudeThread = read.status(), read.selection, target.thread
		}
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

// ObserveManaged reads status and optional settings from the exact registry writer.
func (service *Service) ObserveManaged(ctx context.Context, row sessions.Session, binding api.ManagedBinding) (sessions.Session, bool) {
	deadline, _ := ctx.Deadline()
	budget := int(max(0, time.Until(deadline).Milliseconds()))
	a := row.Agent
	if a == nil || a.WorkerSocket == "" {
		return row, false
	}
	reply, err := managedworker.CallWriter(ctx, a.WorkerSocket, a.PID, a.StartIdentity,
		managedworker.Request{Op: "status", StatusBudgetMS: &budget})
	if err != nil || reply.SessionProtocol != api.ManagedSessionProtocol ||
		reply.ExecutionBackend != managedworker.ExecutionBackend ||
		reply.Thread != binding.Conversation || reply.Epoch != binding.Epoch {
		return row, false
	}
	predates := false
	if reply.State == "needs-input" && reply.Request == nil {
		version, err := managedworker.BoundSessionHandshake(ctx, a.WorkerSocket, a.PID, a.StartIdentity)
		predates = err == nil && version.Requests != api.RequestsCapability
	}
	row.TerminalStatus = workerStatus(reply, row.ConversationAccount, predates)
	row.Selection = sessionselection.Selection{}
	if reply.Selection != nil {
		row.Selection = *reply.Selection
	}
	return row, true
}
