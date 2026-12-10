package agentcontrol

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// terminalStatus handles inventory rows that have no local managed worker.
func terminalStatus(session sessions.Session) (api.TerminalStatus, bool) {
	switch {
	case session.ActiveProcessFailed():
		return api.UnknownStatus(api.ReasonProcessFailed), true
	case session.Connection != nil:
		return api.UnknownStatus(api.ReasonRemoteContext), true
	case session.Agent != nil && session.Agent.Provider == agentruntime.ProviderAntigravity && session.Agent.WorkerSocket == "":
		if sample, found := agynative.Read(session.IdentityToken, session.ActivePaneID, session.Agent.PID, session.Agent.StartIdentity); found {
			return sample.Status.TerminalStatus(), true
		}
		return api.UnknownStatus(api.ReasonNativeUnobserved), true
	case session.Agent == nil:
		return api.UnknownStatus(api.ReasonProviderUnrecognized), true
	default:
		return api.TerminalStatus{}, false
	}
}

func (service *Service) observe(ctx context.Context, session sessions.Session, target *api.ReviewTarget, review, explain bool) api.Inspect {
	var inspected api.Inspect
	if review && target != nil {
		inspected.Review = &api.ReviewControls{Target: *target, Activity: "unknown", AvailableModes: []string{}}
	}
	if explain {
		inspected.Diagnostics = &api.Diagnostics{Rules: []string{}}
	}
	if status, ok := terminalStatus(session); ok {
		inspected.TerminalStatus = status
		return inspected
	}

	if session.Agent.WorkerSocket == "" {
		read, status := service.readNative(ctx, session)
		inspected.TerminalStatus = status
		if explain && len(read.rules) != 0 {
			inspected.Diagnostics.Rules = read.rules
		}
		return inspected
	}
	op := "status"
	eligible := review && target != nil && target.Profile != ""
	if eligible {
		op = "review-controls"
	}
	socket := session.Agent.WorkerSocket
	value, err := managedworker.Call(ctx, socket, managedworker.Request{Op: op})
	if err != nil {
		inspected.TerminalStatus = workerObservationFailure(ctx, err)
		return inspected
	}
	var composition managedworker.ReviewComposition
	var handshakeOK bool
	if value.State == "needs-input" && value.Request == nil || eligible && value.Thread != "" && value.State != "unavailable" {
		probe, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		version, err := managedworker.BoundSessionHandshake(probe, socket, session.Agent.PID, session.Agent.StartIdentity)
		cancel()
		composition, handshakeOK = version, err == nil
		if err != nil && eligible {
			inspected.Review = nil
			inspected.TerminalStatus = workerObservationFailure(ctx, err)
			return inspected
		}
	}
	serves := handshakeOK && composition.ServesRequests(value.Thread) && composition.Epoch == value.Epoch
	predates := handshakeOK && composition.Requests != api.RequestsCapability
	if eligible && handshakeOK && !predates && !serves {
		inspected.Review = nil
		inspected.TerminalStatus = api.UnknownStatus(api.ReasonWorkerStatusFailed)
		return inspected
	}
	if eligible && serves && value.State == "needs-input" && value.Request == nil && len(value.Awaiting.Requests) != 0 {
		pending := value.Awaiting.Requests[0]
		value.Request = &api.PendingRequest{
			Handle: pending.Handle, Kind: pending.Kind,
			Summary: api.RequestName(pending.Display.Summary), Requester: api.RequestName(pending.Requester.Label),
		}
	}
	inspected.TerminalStatus = workerStatus(value, predates)
	// Keep the old decision carrier until attention and the observer migrate together.
	if p := value.PendingInteraction; predates && target != nil && p != nil && p.ResponseMode != "message" && inspected.TerminalStatus.Interaction.Request() {
		decision := api.PendingDecision{Account: target.Account, Thread: value.Thread, Epoch: value.Epoch, ID: p.ID, RequestID: p.RequestID}
		if decision.Valid() {
			inspected.TerminalStatus.Decision = decision
		}
	}
	available := inspected.TerminalStatus.Source != api.SourceUnavailable
	if explain && (available || inspected.TerminalStatus.Attention.Kind != "") {
		inspected.Diagnostics.Rules = []string{"worker.status"}
	}
	if !eligible {
		return inspected
	}

	controls := inspected.Review
	controls.UnavailableModes = value.UnavailableModes
	if available && value.Thread != "" {
		controls.Activity, controls.Target.Thread = value.State, value.Thread
		controls.CurrentRoot, controls.EditorRevision = value.CurrentRoot, value.EditorRevision
		controls.Epoch = value.Epoch
		if value.EnvironmentID != "" {
			controls.EnvironmentID = value.EnvironmentID
			controls.Capabilities = []string{api.ReviewSideChatCapability, api.ReviewThreadReferencesCapability}
		}
		controls.Editor = value.Editor
		controls.PendingInteraction, controls.PendingInteractions = value.PublicInteractions()
		controls.Awaiting = value.Awaiting
		current := handshakeOK && composition.Protocol == api.ManagedSessionProtocol && composition.ExecutionBackend == managedworker.ExecutionBackend
		if serves {
			controls.Capabilities = append(controls.Capabilities, api.RequestsCapability)
		}
		if value.SessionProtocol == api.ManagedSessionProtocol || current {
			controls.SessionProtocol = api.ManagedSessionProtocol
		}
		controls.Work = value.PublicWork()
		if controls.SessionProtocol == api.ManagedSessionProtocol {
			controls.AvailableActions = value.AvailableActions
			controls.OrchestrationModes = value.OrchestrationModes
		}
		if api.ValidUUID(controls.Epoch) {
			controls.Commands = value.Commands
		}
		if value.AvailableModes != nil {
			controls.AvailableModes = value.AvailableModes
		}
	}
	return inspected
}

func (service *Service) readNative(ctx context.Context, session sessions.Session) (reading, api.TerminalStatus) {
	frame, err := service.sessions.ObserveNativeScreen(ctx, session)
	if err != nil {
		return reading{}, api.UnknownStatus(api.ReasonProcessFailed)
	}
	read := readProvider(session.Agent.Provider, frame)
	return read, read.status()
}

func workerObservationFailure(ctx context.Context, err error) api.TerminalStatus {
	if ctx.Err() != nil {
		return api.UnknownStatus(api.ReasonObservationTimeout)
	}
	if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
		return api.UnknownStatus(api.ReasonObservationTimeout)
	}
	return api.UnknownStatus(api.ReasonWorkerStatusFailed)
}

// ReviewTarget binds a resolved pane to the configured provider account. A
// provider without a matching profile has no review write authority.
func (service *Service) ReviewTarget(machine string, session sessions.Session) (api.ReviewTarget, error) {
	target := api.ReviewTarget{
		Session: api.SessionRef{Machine: machine, ConversationID: session.ConversationID, TmuxID: session.TmuxID, IdentityToken: session.IdentityToken},
		PaneID:  session.ActivePaneID, Thread: session.ConversationID,
	}
	a := session.Agent
	if a == nil || a.WorkerSocket == "" {
		return target, nil
	}
	profile, found := service.sessions.Profile(a.Profile)
	if !found {
		return target, nil
	}
	account := session.ConversationAccount
	if account == "" {
		var err error
		account, err = agentruntime.AccountScope(profile)
		if err != nil {
			return target, err
		}
	}
	target.Foreground = api.PeerForeground{Provider: a.Provider.String(), PID: int64(a.PID), StartIdentity: string(a.StartIdentity)}
	target.Profile, target.Account = string(a.Profile), account
	return target, nil
}

// TerminalInspect admits an exact target and observes it within two seconds.
// Admission errors and a changed target are errors. A failed observation is
// an unavailable status, independently of a review account lookup failure.
func (service *Service) TerminalInspect(parent context.Context, target sessions.TerminalTarget, machine string, review, explain bool) (api.Inspect, error) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	session, err := service.sessions.ResolveTerminal(ctx, target)
	if err != nil {
		return api.Inspect{}, err
	}
	var actor *api.ReviewTarget
	var accountErr error
	if review {
		var bound api.ReviewTarget
		bound, accountErr = service.ReviewTarget(machine, session)
		actor = &bound
	}
	return service.observe(ctx, session, actor, review, explain), accountErr
}

// ManagedInspect reads the current conversation writer's controls by app address.
func (service *Service) ManagedInspect(parent context.Context, thread, machine string) (api.Inspect, error) {
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	session, err := service.sessions.ResolveManaged(ctx, thread)
	if err != nil {
		return api.Inspect{}, err
	}
	target, err := service.ReviewTarget(machine, session)
	if err != nil {
		return api.Inspect{}, err
	}
	out := service.observe(ctx, session, &target, true, true)
	if out.Review.Target.Thread != thread {
		return api.Inspect{}, sessions.ErrTerminalTargetChanged
	}
	return out, nil
}
