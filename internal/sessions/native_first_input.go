package sessions

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

type NativeFirstInputOrigin struct {
	PID        process.PID
	Start      process.StartIdentity
	Home       string
	Scope      string
	Boot       string
	Subscriber string
	Settings   agynative.EffectiveSettings
}

var ErrNativeFirstInputNotSent = errors.New("the terminal received no first input")
var ErrNativeSettingsChanged = errors.New("the native agent selected different launch settings")

func (m *Manager) nativeFirstInputBirth(target api.LiveTarget, key api.OperationKey) (agentBirth, api.Target, error) {
	binding, owned := target.Binding.(api.OwnedBinding)
	address, valid := target.BindingTarget()
	if !owned || !valid {
		return agentBirth{}, api.Target{}, ErrTerminalTargetChanged
	}
	birth, err := m.readBirth(binding.Generation)
	if err != nil || birth.Receipt.FirstInputID != key.ID || birth.Receipt.State != "created" ||
		birth.Receipt.Target == nil || *birth.Receipt.Target != address || birth.Settings == nil || birth.FirstInputRoot == nil {
		return agentBirth{}, api.Target{}, ErrTerminalTargetChanged
	}
	return birth, address, nil
}

// SendNativeFirstInput spends a launch's untouched terminal hold. The claim
// commits the exact checked origin after buffering and before sending any bytes.
func (m *Manager) SendNativeFirstInput(ctx context.Context, target api.LiveTarget, key api.OperationKey, text string, claim func(NativeFirstInputOrigin) error) (ready bool, err error) {
	birth, address, err := m.nativeFirstInputBirth(target, key)
	if err != nil {
		return false, err
	}
	pane := TerminalTargetFrom(address)
	owner, err := m.rawOwner(ctx, pane, birth.Receipt.LaunchID)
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
		if !ok || !sample.Ready() || sample.StarterSubscriber() == "" {
			return NativeFirstInputOrigin{}, false, nil
		}
		settings := sample.EffectiveSettings()
		if settings.ModelID == "" {
			return NativeFirstInputOrigin{}, false, nil
		}
		if birth.Settings.Model != nil && *birth.Settings.Model != settings.ModelID ||
			birth.Settings.Effort != nil && *birth.Settings.Effort != settings.Effort {
			return NativeFirstInputOrigin{}, false, ErrNativeSettingsChanged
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
		scope, err := agentruntime.ActiveAntigravityScope(profile)
		if err != nil || scope != birth.Account || birth.Settings.RouteDigest != launchRouteDigest(api.LaunchNative, profile, scope, "") {
			return NativeFirstInputOrigin{}, false, ErrTerminalTargetChanged
		}
		boot, err := process.BootIdentity()
		if err != nil {
			return NativeFirstInputOrigin{}, false, err
		}
		return NativeFirstInputOrigin{PID: pid, Start: front.StartIdentity, Home: home, Scope: scope, Boot: boot,
			Subscriber: api.BriefSHA256(sample.StarterSubscriber()), Settings: settings}, true, nil
	}
	want, ready, err := origin()
	if err != nil || !ready {
		return ready, err
	}
	err = m.tmux.SubmitFirstPrompt(ctx, *owner, string(want.Start), text, key.Incarnation, func() error {
		current, ready, err := origin()
		if err != nil {
			return err
		}
		if !ready || current != want {
			return ErrTerminalTargetChanged
		}
		return claim(want)
	})
	// A sole outer refusal marker, unlike a partially completed queue or a
	// lost tmux reply, proves neither Paste nor Enter ran.
	if errors.Is(err, tmux.ErrTargetChanged) || errors.Is(err, tmux.ErrUnavailable) {
		err = errors.Join(ErrNativeFirstInputNotSent, err)
	}
	return true, err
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

// BindNativeFirstInput publishes the already accepted native thread through
// the same birth and writer records used by exact native reopen.
func (m *Manager) BindNativeFirstInput(ctx context.Context, target api.LiveTarget, key api.OperationKey, origin NativeFirstInputOrigin, conversation api.AgentConversation) error {
	if err := m.acquire(ctx); err != nil {
		return err
	}
	defer m.release()
	birth, address, err := m.nativeFirstInputBirth(target, key)
	if err != nil || !api.ValidUUID(conversation.Thread) || !conversation.MatchesAccount(birth.Provider, birth.Account) ||
		origin.Scope != birth.Account || origin.Settings.ModelID == "" || origin.Boot == "" ||
		origin.PID != birth.FirstInputRoot.PID || origin.Start != birth.FirstInputRoot.Start {
		return errWriterUnavailable
	}
	if birth.Conversation != nil {
		if !birth.matchesConversation(conversation) || birth.ResumeThread != conversation.Thread ||
			birth.Settings.NativeAGYSettings == nil || *birth.Settings.NativeAGYSettings != origin.Settings {
			return errWriterUnavailable
		}
		return nil
	}
	claim := agentWriter{Conversation: conversation, NativeThread: conversation.Thread, NativeGeneration: birth.Receipt.LaunchID,
		LaunchID: birth.Receipt.LaunchID, Boot: origin.Boot, PID: origin.PID, Start: origin.Start, Target: &address}
	if held, err := m.readWriter(conversation); err == nil {
		if held.NativeGeneration != claim.NativeGeneration || held.NativeThread != claim.NativeThread || held.Target == nil ||
			*held.Target != address || held.PID != claim.PID || held.Start != claim.Start || held.Boot != claim.Boot {
			return errWriterUnavailable
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if err := m.writeWriter(claim); err != nil {
		return err
	}
	birth.Conversation, birth.ResumeThread = &conversation, conversation.Thread
	birth.Settings.NativeAGYSettings = &origin.Settings
	return m.writeBirth(birth)
}

func (m *Manager) ReleaseNativeFirstInput(ctx context.Context, target api.LiveTarget, key api.OperationKey) error {
	birth, address, err := m.nativeFirstInputBirth(target, key)
	if err != nil {
		return err
	}
	root := *birth.FirstInputRoot
	observed, err := process.Observe(root.PID)
	if errors.Is(err, process.ErrProcessAbsent) || err == nil && observed.StartIdentity != root.Start {
		return ErrTerminalTargetChanged
	}
	if err != nil {
		return err
	}
	owner, err := m.rawOwner(ctx, TerminalTargetFrom(address), birth.Receipt.LaunchID)
	if err != nil {
		return err
	}
	if owner.ShellPID != int(root.PID) {
		return ErrTerminalTargetChanged
	}
	return m.tmux.ReleaseFirstPrompt(ctx, *owner, key.Incarnation)
}
