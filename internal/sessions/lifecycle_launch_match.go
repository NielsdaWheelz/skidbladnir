package sessions

import (
	"context"
	"errors"
	"reflect"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

// MatchLifecycleWriter observes the incumbent named by a registered writer
// claim. It cannot reserve, replace or dispatch a writer. The caller rechecks
// the active claim and binding when it records the resulting visit.
func (m *Manager) MatchLifecycleWriter(ctx context.Context, p LifecycleLaunchPermit, r api.AgentLaunchRequest, binding api.SessionBinding) (api.AgentLaunchReceipt, error) {
	var receipt api.AgentLaunchReceipt
	c := p.Conversation
	if !api.ValidUUID(p.Generation) || c == nil || !api.ValidUUID(p.NativeThread) ||
		p.Admission != nil || p.AssignmentCaller != "" || !r.ValidInterface() || r.Conversation == nil ||
		!r.Conversation.MatchesAccount(c.Provider, c.Account) || r.Conversation.Thread != c.Thread && r.Conversation.Thread != p.NativeThread {
		return receipt, errWriterUnavailable
	}
	// These fields identify a saved visit. Any additional requested effect
	// or launch setting needs a new writer and cannot be fulfilled by a visit.
	selection := api.AgentLaunchRequest{LaunchProtocol: r.LaunchProtocol, SessionProtocol: r.SessionProtocol,
		Interface: r.Interface, Profile: r.Profile, ExpectedAccount: r.ExpectedAccount, EnrollmentScope: r.EnrollmentScope,
		CWD: r.CWD, Conversation: r.Conversation,
		SelectedRetained: r.SelectedRetained, DefaultsRevision: r.DefaultsRevision, ResumeFrom: r.ResumeFrom, RunAs: r.RunAs}
	if !reflect.DeepEqual(r, selection) {
		return receipt, errors.New("the existing session already has its own launch settings and parent")
	}

	w, err := m.readWriter(*c)
	if err != nil || w.Target == nil {
		return receipt, errWriterUnavailable
	}
	mode := r.Interface
	if r.ResumeFrom != "" {
		if !r.ValidExactResume(p.Generation) {
			return receipt, ErrAgentLaunchProtocol
		}
		prior, err := m.readBirth(r.ResumeFrom)
		if err != nil || prior.Assignment != nil {
			return receipt, ErrRetainedUnavailable
		}
		original, err := prior.exactSettings(*c, p.NativeThread)
		if err != nil {
			return receipt, err
		}
		mode = prior.Receipt.Interface
		incumbent := w.birthID()
		if mode == api.LaunchNative {
			incumbent = w.NativeGeneration
		}
		current, err := m.exactLaunchSettings(incumbent, *c)
		if err != nil || !original.matches(*current) || original.NativeCodexExplicitBypass != current.NativeCodexExplicitBypass {
			return receipt, errors.New("live_writer_launch_settings_unverified")
		}
	} else {
		profile, ok := m.Profile(agentruntime.ProfileKey(r.Profile))
		if !ok || !profile.Supports(mode) || profile.Provider.String() != c.Provider || r.ExpectedAccount != "" && r.ExpectedAccount != c.Account {
			return receipt, ErrRetainedUnavailable
		}
		account, err := agentruntime.AccountScope(profile)
		if mode == api.LaunchManaged && r.RunAs.UsesSelectedLogin() && profile.Provider == agentruntime.ProviderAntigravity {
			account, err = agentruntime.ActiveAntigravityScope(profile)
		}
		if err != nil || account != c.Account {
			return receipt, ErrRetainedUnavailable
		}
		if r.SelectedRetained {
			r.Conversation = c
			if err := m.checkRetainedSelection(ctx, profile, r.CWD, r); err != nil {
				return receipt, err
			}
		}
	}
	var open api.SessionOpen
	switch b := binding.(type) {
	case api.ManagedBinding:
		if mode != api.LaunchManaged || w.Socket == "" || b.Conversation != c.Thread || b.Account.Scope() != c.Account {
			return receipt, errWriterUnavailable
		}
		open = api.SessionOpen{Kind: "managed", Target: w.Target}
	case api.OwnedBinding:
		if mode != api.LaunchNative || w.NativeGeneration == "" || api.NewOwnedBinding(*w.Target, w.NativeGeneration) != b {
			return receipt, errWriterUnavailable
		}
		server, err := parseLifetime(w.Target.TmuxID, w.Target.IdentityToken)
		if err != nil || server != p.Server {
			return receipt, errWriterUnavailable
		}
		open = api.SessionOpen{Kind: "terminal", PaneID: b.Pane, Generation: b.Generation}
	default:
		return receipt, errWriterUnavailable
	}
	boot, err := process.BootIdentity()
	if err != nil {
		return receipt, err
	}
	// The common process, peer, journal and alias proof covers both adopted
	// workers and workers born in this store.
	proof := m.qualifyLegacyWriter(ctx, boot, w)
	if proof.Phase != "active" || proof.Binding != binding || proof.Conversation != *c || proof.NativeThread != p.NativeThread {
		return receipt, errWriterUnavailable
	}
	return api.AgentLaunchReceipt{LaunchID: p.Generation, State: "reattached", Interface: mode, Target: w.Target, Open: &open}, nil
}
