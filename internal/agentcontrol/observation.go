package agentcontrol

import (
	"context"
	"errors"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// ObservationFailure is a content-free record of one failed inventory
// observation: its unavailable reason and elapsed time.
type ObservationFailure struct {
	TmuxID  string
	Reason  api.StatusReason
	Elapsed time.Duration
}

// unobserved is the status of a session whose screen is never read:
// process_failed, remote_context or provider_unrecognized; false for a
// recognized local agent. A failed foreground sample leaves Agent and
// Connection unknown, not absent, so it is decided before them.
func unobserved(session sessions.Session) (detection, bool) {
	switch {
	case session.ForegroundFailed():
		return detection{status: api.UnknownStatus(api.ReasonProcessFailed)}, true
	case session.Connection != nil:
		return detection{status: api.UnknownStatus(api.ReasonRemoteContext)}, true
	case session.Agent == nil:
		return detection{status: api.UnknownStatus(api.ReasonProviderUnrecognized)}, true
	}
	return detection{}, false
}

// failedDetection is the unavailable status of a failed observation stage. An
// expired ctx outranks the stage, whose error is then the deadline's doing.
func failedDetection(ctx context.Context, err error) detection {
	reason := api.ReasonCaptureFailed
	switch {
	case ctx.Err() != nil:
		reason = api.ReasonObservationTimeout
	case errors.Is(err, sessions.ErrTerminalObservationChanged):
		reason = api.ReasonForegroundChanged
	case errors.Is(err, sessions.ErrTerminalProcessFailed):
		reason = api.ReasonProcessFailed
	}
	return detection{status: api.UnknownStatus(reason)}
}

// A sample's status, rules, and optional review controls describe one actor
// observed at one point in time. A failed observation offers no input mode.
type observation struct {
	detection
	review *api.ReviewControls
}

func (service *Service) sample(ctx context.Context, session sessions.Session) (detection, error) {
	observed, err := service.observe(ctx, session, nil)
	return observed.detection, err
}

func (service *Service) observe(ctx context.Context, session sessions.Session, target *api.ReviewTarget) (observation, error) {
	var observed observation
	if target != nil {
		observed.review = &api.ReviewControls{Target: *target, Activity: "unknown", AvailableModes: []string{}}
	}
	if read, ok := unobserved(session); ok {
		observed.detection = read
		return observed, nil
	}
	eligible := target != nil && target.Profile != ""
	if socket := session.Agent.WorkerSocket; socket != "" {
		op := "status"
		if eligible {
			op = "review-controls"
		}
		value, err := managedworker.Call(ctx, socket, managedworker.Request{Op: op})
		if err != nil {
			observed.detection = failedDetection(ctx, err)
			return observed, nil
		}
		observed.detection = workerDetection(value)
		if eligible && observed.status.Source != api.SourceUnavailable && value.Thread != "" {
			controls := observed.review
			controls.Activity, controls.Target.Thread = value.State, value.Thread
			controls.CurrentRoot, controls.EditorRevision = value.CurrentRoot, value.EditorRevision
			controls.Epoch = value.Epoch
			controls.Editor = value.Editor
			controls.PendingInteraction = value.PendingInteraction
			if value.AvailableModes != nil {
				controls.AvailableModes = value.AvailableModes
			}
		}
		return observed, nil
	}
	frame, err := service.sessions.ObservePane(ctx, session)
	if err != nil {
		if ctx.Err() == nil && errors.Is(err, sessions.ErrTerminalTargetChanged) {
			return observation{}, err
		}
		observed.detection = failedDetection(ctx, err)
		return observed, nil
	}
	provider := session.Agent.Provider
	screen := parseScreen(frame)
	read := readProvider(provider, screen)
	observed.detection = read.detection()
	if eligible {
		observed.review.Activity = string(read.activity)
		if draft, ok := read.nativeEditor(provider, frame, screen); ok {
			observed.review.EditorRevision = draft.revision()
			observed.review.AvailableModes = []string{"insert"}
		}
	}
	return observed, nil
}

// ReviewTarget binds a resolved pane to the configured provider account. A
// provider without a matching profile has no review write authority.
func (service *Service) ReviewTarget(machine string, session sessions.Session) (api.ReviewTarget, error) {
	target := api.ReviewTarget{Session: api.SessionRef{Machine: machine, TmuxID: session.TmuxID, IdentityToken: session.IdentityToken}, PaneID: session.ActivePaneID}
	a := session.Agent
	if a == nil {
		return target, nil
	}
	profile, found := service.sessions.Profile(a.Profile)
	if !found {
		return target, nil
	}
	account, err := agentruntime.AccountScope(profile)
	if err != nil {
		return target, err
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
	read, err := service.observe(ctx, session, actor)
	if err != nil {
		return api.Inspect{}, err
	}
	inspected := api.Inspect{TerminalStatus: read.status, Review: read.review}
	if explain {
		if read.rules == nil {
			read.rules = []string{}
		}
		inspected.Diagnostics = &api.Diagnostics{Rules: read.rules}
	}
	return inspected, accountErr
}
