package agentcontrol

import (
	"context"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// Inventory collects worker status under one deadline, then checks that the
// inventory's tmux lifetime still holds.
func (service *Service) Inventory(parent context.Context) (sessions.Inventory, []ObservationFailure, error) {
	inventory, err := service.sessions.List(parent)
	if err != nil || len(inventory.Sessions) == 0 {
		return inventory, nil, err
	}
	startedAt := time.Now()
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	observed := inventory.Sessions
	elapsed := make([]time.Duration, len(observed))
	defects := make([]string, len(observed))
	var work sync.WaitGroup
	for index, session := range observed {
		if session.Agent == nil {
			observed[index] = service.enrichInventoryRow(ctx, session)
			continue
		}
		work.Go(func() {
			defer func() {
				if defect := recover(); defect != nil {
					defects[index] = fmt.Sprintf("%v\n\n%s", defect, debug.Stack())
				}
			}()
			observed[index] = service.enrichInventoryRow(ctx, session)
			elapsed[index] = time.Since(startedAt)
		})
	}
	work.Wait()
	for _, defect := range defects {
		if defect != "" {
			panic(defect) // propagate on the request goroutine with the worker stack
		}
	}
	for _, row := range observed {
		if row.TmuxID != "" {
			if err := service.sessions.RequireServer(parent, inventory.Server); err != nil {
				return sessions.Inventory{}, nil, err
			}
			break
		}
	}
	var failures []ObservationFailure
	for index, session := range observed {
		if read := session.TerminalStatus; read.Source == api.SourceUnavailable {
			failures = append(failures, ObservationFailure{TmuxID: session.TmuxID, Reason: read.Reason, Elapsed: elapsed[index]})
		}
	}
	return inventory, failures, nil
}

// EnrichCreated sets the created session's terminal facts from one per-pane
// observation under a two-second deadline. Status never fails creation.
func (service *Service) EnrichCreated(parent context.Context, created sessions.Session) sessions.Session {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	return service.enrichInventoryRow(ctx, created)
}

func (service *Service) enrichInventoryRow(ctx context.Context, row sessions.Session) sessions.Session {
	if a := row.Agent; a != nil && a.Provider == agentruntime.ProviderAntigravity && a.WorkerSocket == "" {
		row.TerminalStatus = api.UnknownStatus(api.ReasonNativeUnobserved)
		sample, found := agynative.Read(row.IdentityToken, row.ActivePaneID, a.PID, a.StartIdentity)
		if found {
			row.TerminalStatus = sample.Status.TerminalStatus()
			if profile, ok := service.sessions.Profile(a.CandidateProfile); ok && profile.Supports(api.LaunchNative) &&
				profile.AccountEmail != "" && strings.EqualFold(profile.AccountEmail, sample.Login) {
				a.Profile = profile.Key
				row.AgentLabel = profile.Label
			}
		}
		return row
	}
	if row.Agent != nil && row.Agent.WorkerSocket == "" {
		row.TerminalStatus = service.observe(ctx, row, nil, false, false).TerminalStatus
		return row
	}
	var actor *api.ReviewTarget
	if row.Agent != nil {
		target, err := service.ReviewTarget("", row)
		if err != nil || row.ForegroundFailed() || row.Connection != nil ||
			target.Account == "" || !api.ValidPeerForeground(target.Foreground) {
			row.Agent = nil
		} else if err := managedworker.CheckSessionProtocol(ctx, row.Agent.WorkerSocket); err != nil {
			// A transport failure says nothing about the protocol already
			// negotiated by this exact process. An incompatible reply does.
			if !managedworker.SessionProtocolUnanswered(err) || !service.sessions.ConfirmedWorker(row, target.Account) {
				row.Agent = nil
			}
			row.TerminalStatus = workerObservationFailure(ctx, err)
			return row
		} else {
			actor = &target
		}
	}
	row.TerminalStatus = service.observe(ctx, row, actor, false, false).TerminalStatus
	return row
}
