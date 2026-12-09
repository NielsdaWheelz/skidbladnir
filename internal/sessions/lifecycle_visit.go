package sessions

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// Registry claims use lowercase provider keys. Runtime writer filenames use
// the canonical provider label as part of the conversation hash.
func registeredProvider(name string) string {
	return agentruntime.ConfiguredProvider(strings.ToLower(name)).String()
}

// ResolveLifecycleManaged reads the runtime record for the already-admitted
// registry claim. The subsequent worker call still verifies its OS socket peer.
func (m *Manager) ResolveLifecycleManaged(ctx context.Context, conversation api.ReviewConversation) (Session, error) {
	return m.ResolveProfileWriter(ctx, conversation, "")
}

// ErrOtherWriterProfile means a proved birth belongs to another profile.
var (
	ErrOtherWriterProfile = errors.New("writer belongs to another profile")
	ErrModelWriterExited  = errors.New("the recorded model writer exited")
)

// ResolveProfileWriter checks the exact birth profile before inspecting liveness.
func (m *Manager) ResolveProfileWriter(ctx context.Context, conversation api.ReviewConversation, expected agentruntime.ProfileKey) (Session, error) {
	conversation.Provider = registeredProvider(conversation.Provider)
	if ctx.Err() != nil || conversation.Provider == "" || !api.ValidUUID(conversation.Thread) || !api.ValidSHA256(conversation.Account) {
		return Session{}, errWriterUnavailable
	}
	held, err := m.readWriter(conversation)
	if err != nil || held.NotStarted || held.Target == nil || held.Target.ConversationID != conversation.Thread || held.PID <= 0 || held.Start == "" {
		return Session{}, errWriterUnavailable
	}
	birth, err := m.readBirth(held.birthID())
	if err != nil || birth.Settings == nil || !birth.matchesConversation(conversation) {
		return Session{}, errWriterUnavailable
	}
	settings := birth.Settings
	if expected != "" && agentruntime.ProfileKey(settings.Profile) != expected {
		return Session{}, ErrOtherWriterProfile
	}
	boot, err := process.BootIdentity()
	if err != nil {
		return Session{}, errWriterUnavailable
	}
	if expected != "" {
		if held.Boot != boot {
			return Session{}, ErrModelWriterExited
		}
		live, e := process.Observe(held.PID)
		if errors.Is(e, process.ErrProcessAbsent) || e == nil && live.StartIdentity != held.Start {
			return Session{}, ErrModelWriterExited
		}
		if e != nil {
			return Session{}, errWriterUnavailable
		}
	}
	if held.Boot != boot {
		return Session{}, errWriterUnavailable
	}
	marker, err := privatefile.Read(m.workerLockPath(held.Socket), 37)
	if err != nil || string(marker) != held.LaunchID+"\n" {
		return Session{}, errWriterUnavailable
	}
	profile, ok := m.Profile(agentruntime.ProfileKey(settings.Profile))
	if !ok || profile.Provider.String() != conversation.Provider {
		return Session{}, errWriterUnavailable
	}
	workspace, err := group.Parse(settings.Group)
	if err != nil {
		return Session{}, err
	}
	name, naming := settings.Label, api.NameManual
	if name == "" {
		name, naming = cmp.Or(profile.Label, string(profile.Key)), api.NameAutomatic
	}
	return Session{ConversationID: conversation.Thread, ConversationAccount: conversation.Account,
		TmuxName: name, NameMode: naming, LaunchProfile: profile.Key, AgentLabel: profile.Label,
		CWD: settings.CWD, Group: workspace, Objective: settings.Objective, family: settings.Family,
		TerminalStatus: api.UnknownStatus(api.ReasonNativeUnobserved),
		Agent:          &agentruntime.Agent{Provider: profile.Provider, Profile: profile.Key, PID: held.PID, StartIdentity: held.Start, WorkerSocket: held.Socket}}, nil
}

// ObserveNativeExit supplies evidence only for an already confirmed binding.
// The caller commits it by exact active-instance CAS. Runtime errors, a
// missing projection row and a temporary loss of the server socket are not
// exit evidence.
func (m *Manager) ObserveNativeExit(ctx context.Context, binding api.SessionBinding) (string, error) {
	target, native := (api.LiveTarget{Binding: binding}).BindingTarget()
	if !native {
		return "", nil
	}
	if owned, ok := binding.(api.OwnedBinding); ok {
		birth, err := m.readBirth(owned.Generation)
		if err == nil && birth.Settings != nil && birth.Settings.ActiveAntigravity {
			if root := birth.FirstInputRoot; root != nil {
				if birth.Receipt.Target == nil || *birth.Receipt.Target != target {
					return "", errWriterUnavailable
				}
				observed, err := process.Observe(root.PID)
				if errors.Is(err, process.ErrProcessAbsent) || err == nil && observed.StartIdentity != root.Start {
					return NativeOwnerWriterExitProof(owned), nil
				}
				return "", err
			}
			if birth.Conversation == nil {
				return "", errWriterUnavailable
			}
			held, err := m.readWriter(*birth.Conversation)
			if err != nil || held.NativeGeneration != owned.Generation || held.Target == nil || *held.Target != target || held.PID <= 0 || held.Start == "" {
				return "", errWriterUnavailable
			}
			boot, err := process.BootIdentity()
			if err == nil && m.previousWriterExited(held, boot) {
				return NativeOwnerWriterExitProof(owned), nil
			}
			return "", err
		}
	}
	expected, err := parseLifetime(target.TmuxID, target.IdentityToken)
	if err != nil {
		return "", err
	}
	capture, err := m.tmux.ReadSession(ctx, target.TmuxID)
	if err != nil {
		return "", err
	}
	if capture.Server != expected {
		pid, err := strconv.Atoi(expected.PID)
		if err != nil {
			return "", err
		}
		_, err = process.Observe(process.PID(pid))
		if errors.Is(err, process.ErrProcessAbsent) {
			return "observed-server-exit:" + target.IdentityToken, nil
		}
		return "", err
	}
	if len(capture.Rows) == 0 {
		return "observed-session-exit:" + target.IdentityToken, nil
	}
	present, err := m.tmux.PaneExists(ctx, expected, target.PaneID)
	if err != nil {
		return "", err
	}
	if !present {
		return "observed-pane-exit:" + target.IdentityToken + ":" + target.PaneID, nil
	}
	if imported, ok := binding.(api.ImportedBinding); ok {
		pidText, start, _ := strings.Cut(imported.Birth, ".")
		pid, err := strconv.Atoi(pidText)
		if err != nil {
			return "", err
		}
		birth, err := process.Observe(process.PID(pid))
		if errors.Is(err, process.ErrProcessAbsent) || err == nil && string(birth.StartIdentity) != start {
			return "observed-imported-root-exit:" + imported.Birth, nil
		}
		return "", err
	}
	return "", nil
}

func NativeOwnerWriterExitProof(binding api.OwnedBinding) string {
	return "observed-native-owner-writer-exit:" + binding.Generation
}

// A qualified saved Codex visit runs the provider as the raw pane's root.
// Its exact process birth must be gone and the provider lease must be free.
// Neither a missing pane nor the lease alone proves retirement.
func (m *Manager) ReleasedCodexWriter(ctx context.Context, binding api.OwnedBinding, c api.AgentConversation, native string) bool {
	birth, err := m.readBirth(binding.Generation)
	got, opened := birth.codexBirthBinding()
	if err != nil || !opened || got != binding || !birth.matchesConversation(c) || birth.ResumeThread != native {
		return false
	}
	held, err := m.readWriter(c)
	if err != nil || held.NotStarted || held.NativeGeneration != binding.Generation || held.LaunchID != binding.Generation ||
		held.NativeThread != native || held.PID <= 0 || held.Start == "" || held.Target == nil || *held.Target != *birth.Receipt.Target {
		return false
	}
	boot, err := process.BootIdentity()
	if err != nil || !m.previousWriterExited(held, boot) {
		return false
	}
	profile, ok := m.Profile(agentruntime.ProfileKey(birth.Settings.Profile))
	if !ok || profile.Provider != agentruntime.ProviderCodex {
		return false
	}
	scope, err := agentruntime.AccountScope(profile)
	if err != nil || scope != c.Account {
		return false
	}
	home, err := filepath.EvalSymlinks(profile.Home)
	if err != nil || !m.codexWriterCoverage(ctx, home) {
		return false
	}
	locks := probeCodexLocks(ctx, home)
	return locks.complete && !locks.held[native] && !locks.unknown[native]
}
