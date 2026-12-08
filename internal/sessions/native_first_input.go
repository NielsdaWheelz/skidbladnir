package sessions

import (
	"context"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

type NativeFirstInputOrigin struct {
	PID        process.PID
	Start      process.StartIdentity
	Home       string
	Subscriber string
}

// SendNativeFirstInput spends a launch's untouched terminal hold. The claim
// commits the exact checked origin after buffering and before sending any bytes.
func (m *Manager) SendNativeFirstInput(ctx context.Context, target api.LiveTarget, key api.OperationKey, text string, claim func(NativeFirstInputOrigin) error) (ready bool, err error) {
	binding, owned := target.Binding.(api.OwnedBinding)
	address, valid := target.BindingTarget()
	if !owned || !valid {
		return false, ErrTerminalTargetChanged
	}
	birth, err := m.readBirth(binding.Generation)
	if err != nil || birth.Receipt.FirstInputID != key.ID || birth.Receipt.State != "created" ||
		birth.Receipt.Target == nil || *birth.Receipt.Target != address || birth.Settings == nil || birth.FirstInputRoot == nil {
		return false, ErrTerminalTargetChanged
	}
	pane := TerminalTargetFrom(address)
	owner, err := m.rawOwner(ctx, pane, binding.Generation)
	if err != nil || owner.CWD != birth.Settings.CWD || process.PID(owner.ShellPID) != birth.FirstInputRoot.PID {
		return false, ErrTerminalTargetChanged
	}
	origin := func() (NativeFirstInputOrigin, bool, error) {
		pid := process.PID(owner.ShellPID)
		front, err := process.ObserveForeground(pid)
		if err != nil {
			return NativeFirstInputOrigin{}, false, nil
		}
		if front.PID != pid {
			return NativeFirstInputOrigin{}, false, nil
		}
		if front.StartIdentity != birth.FirstInputRoot.Start {
			return NativeFirstInputOrigin{}, false, ErrTerminalTargetChanged
		}
		actor, stock := agentruntime.Classify(front)
		if !stock || actor.Provider != agentruntime.ProviderAntigravity {
			return NativeFirstInputOrigin{}, false, nil // the held launch may still be exec'ing its router
		}
		sample, ok := agynative.Read(address.IdentityToken, address.PaneID, pid, front.StartIdentity)
		if !ok || sample.Status.State != "idle" || sample.Status.Interaction() != api.InteractionNone || sample.StarterSubscriber() == "" {
			return NativeFirstInputOrigin{}, false, nil
		}
		if sample.Status.ConversationID != "" {
			return NativeFirstInputOrigin{}, false, ErrTerminalTargetChanged
		}
		profile, ok := m.Profile(agentruntime.ProfileKey(birth.Settings.Profile))
		if !ok || profile.Provider != agentruntime.ProviderAntigravity {
			return NativeFirstInputOrigin{}, false, ErrTerminalTargetChanged
		}
		env, err := process.ObserveForegroundEnvironment(pid, front)
		if err != nil {
			return NativeFirstInputOrigin{}, false, nil
		}
		if !filepath.IsAbs(env["HOME"]) {
			return NativeFirstInputOrigin{}, false, ErrTerminalTargetChanged
		}
		home, err := filepath.EvalSymlinks(filepath.Join(env["HOME"], ".gemini"))
		if err != nil || home != profile.Home {
			return NativeFirstInputOrigin{}, false, ErrTerminalTargetChanged
		}
		return NativeFirstInputOrigin{PID: pid, Start: front.StartIdentity, Home: home, Subscriber: api.BriefSHA256(sample.StarterSubscriber())}, true, nil
	}
	want, ready, err := origin()
	if err != nil || !ready {
		return ready, err
	}
	return true, m.tmux.SubmitFirstPrompt(ctx, *owner, string(want.Start), text, key.Incarnation, func() error {
		current, ready, err := origin()
		if err != nil || !ready || current != want {
			return ErrTerminalTargetChanged
		}
		return claim(want)
	})
}

// Observation belongs to the bound original process even when a reply was
// lost. The last sample for a replaced foreground fails this origin check.
func (m *Manager) ObserveNativeFirstInput(ctx context.Context, target api.LiveTarget, origin NativeFirstInputOrigin, thread, digest string) (string, agynative.FirstInputProof) {
	address, valid := target.BindingTarget()
	if !valid {
		return "", agynative.FirstInputPending
	}
	if thread == "" {
		sample, ok := agynative.Read(address.IdentityToken, address.PaneID, origin.PID, origin.Start)
		if !ok || api.BriefSHA256(sample.StarterSubscriber()) != origin.Subscriber || !api.ValidUUID(sample.Status.ConversationID) {
			return "", agynative.FirstInputPending
		}
		thread = sample.Status.ConversationID
	}
	return thread, agynative.VerifyFirstInput(ctx, origin.Home, thread, digest)
}

func (m *Manager) ReleaseNativeFirstInput(ctx context.Context, target api.LiveTarget, key api.OperationKey, origin NativeFirstInputOrigin) error {
	binding, owned := target.Binding.(api.OwnedBinding)
	address, valid := target.BindingTarget()
	if !owned || !valid {
		return ErrTerminalTargetChanged
	}
	owner, err := m.rawOwner(ctx, TerminalTargetFrom(address), binding.Generation)
	if err != nil || owner.ShellPID != int(origin.PID) {
		return ErrTerminalTargetChanged
	}
	front, err := process.ObserveForeground(origin.PID)
	if err != nil || front.PID != origin.PID || front.StartIdentity != origin.Start {
		return ErrTerminalTargetChanged
	}
	return m.tmux.ReleaseFirstPrompt(ctx, *owner, key.Incarnation)
}
