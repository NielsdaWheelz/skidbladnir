package sessions

import (
	"context"
	"errors"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// NativeLaunchSetup pairs the admitted pane's cwd and current foreground
// with its launch profile, if proved.
func (m *Manager) NativeLaunchSetup(ctx context.Context, target api.LiveTarget) (api.NativeLaunchSetup, error) {
	visit, _, err := m.observeTerminalVisit(ctx, target)
	if err != nil {
		return api.NativeLaunchSetup{}, err
	}
	setup := api.NativeLaunchSetup{Target: target, CWD: visit.cwd}
	settings := m.settings.Load()
	agent, foreground := visit.agent, visit.foreground
	if visit.inactiveRaw {
		agent, foreground, err = observeAgent(visit.panePID, settings.profiles, false)
		if err != nil {
			return api.NativeLaunchSetup{}, ErrTerminalUnavailable
		}
	}
	if foreground != nil {
		if connectionTransport(*foreground) != "" {
			return api.NativeLaunchSetup{}, ErrTerminalUnavailable
		}
		// A native agent can return to its login shell without ending the pane.
		if agent == nil && process.InteractiveRootShell(visit.panePID, *foreground, settings.shellPath) {
			return setup, nil
		}
	}
	if binding, owned := target.Binding.(api.OwnedBinding); owned {
		birth, err := m.readBirth(binding.Generation)
		if err == nil {
			if foreground != nil && agent == nil {
				return api.NativeLaunchSetup{}, ErrTerminalUnavailable
			}
			setup.Profile, setup.Provider = nativeBirthProfile(binding, birth), birth.Provider
			profile, known := settings.byKey[agentruntime.ProfileKey(setup.Profile)]
			if !known || !profile.Supports(api.LaunchNative) || setup.Provider != profile.Provider.String() ||
				agent != nil && (birth.Provider != "" && birth.Provider != agent.Provider.String() ||
					agent.Profile != "" && string(agent.Profile) != setup.Profile) {
				return api.NativeLaunchSetup{}, ErrTerminalUnavailable
			}
			return setup, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return api.NativeLaunchSetup{}, ErrTerminalUnavailable
		}
	}
	if foreground == nil || agent != nil && (agent.Profile == "" || agent.WorkerSocket != "") {
		return api.NativeLaunchSetup{}, ErrTerminalUnavailable
	}
	if agent != nil {
		setup.Profile, setup.Provider = string(agent.Profile), agent.Provider.String()
	}
	return setup, nil
}

func nativeBirthProfile(binding api.OwnedBinding, birth agentBirth) string {
	r := birth.Receipt
	target, _ := (api.LiveTarget{Binding: binding}).BindingTarget()
	if r.Interface != api.LaunchNative || r.State != "created" || r.Target == nil || r.Open == nil ||
		r.Open.Kind != "terminal" || r.Open.PaneID != binding.Pane || r.Open.Generation != binding.Generation || *r.Target != target {
		return ""
	}
	if birth.Assignment != nil {
		return birth.Assignment.Profile
	}
	if birth.Settings != nil {
		return birth.Settings.Profile
	}
	return ""
}
