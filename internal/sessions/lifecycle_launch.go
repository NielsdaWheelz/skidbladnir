package sessions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workload"
)

// Persist the selected effects in the same transaction that arms dispatch.
type newThreadLaunch struct {
	Profile    string                  `json:"profile"`
	Account    string                  `json:"enrollmentScope"`
	Model      *string                 `json:"model,omitempty"`
	Effort     *string                 `json:"effort,omitempty"`
	Permission string                  `json:"permission"`
	Remember   *api.NewThreadSelection `json:"remember,omitempty"`
}

type LifecycleLaunchPermit struct {
	Destination      *tmux.RecoveryDestination `json:"destination,omitempty"`
	RecoverySettings *RecoveryLaunchSettings   `json:"recoverySettings,omitempty"`
	NewThread        *newThreadLaunch          `json:"newThread,omitempty"`
	Background       bool                      `json:"background,omitempty"`
	TrustOperation   string                    `json:"trustOperation,omitempty"`
	AssignmentCaller string                    `json:"assignmentCaller,omitempty"`
	Generation       string                    `json:"generation"`
	Conversation     *api.AgentConversation    `json:"conversation,omitempty"`
	NativeThread     string                    `json:"nativeThread,omitempty"`
	Admission        *api.ChildAdmission       `json:"admission,omitempty"`
	Source           *api.LiveTarget           `json:"source,omitempty"`
	SourceProvider   string                    `json:"sourceProvider,omitempty"`
	Incarnation      api.StoreIncarnation      `json:"incarnation,omitempty"`
	Server           tmux.ServerIdentity       `json:"server"`
}

// AutomaticWorkload covers host recovery, admitted children (including asides)
// and native assignments. Direct user launches use the ordinary work slice.
func (p *LifecycleLaunchPermit) AutomaticWorkload() bool {
	return p != nil && (p.Background || p.Admission != nil || p.AssignmentCaller != "")
}

func (m *Manager) ObserveWorkloadStart(ctx context.Context, permit LifecycleLaunchPermit) (workload.Start, error) {
	if permit.Server.Epoch == "" {
		return workload.AutomaticStart(ctx, workload.Managed, permit.Generation)
	}
	start, err := workload.AutomaticStart(ctx, workload.Shell, permit.Generation)
	if err != nil || !start.Missing {
		return start, err
	}
	// The exact tmux anchor can exist before its launcher submits the unit.
	// Previously unscoped shells have no automatic workload tag.
	_, raw, err := m.observeLifecycleTerminal(ctx, permit)
	if errors.Is(err, tmux.ErrLaunchUnwitnessed) || errors.Is(err, tmux.ErrTargetChanged) || errors.Is(err, tmux.WorkspaceSourceChanged) {
		return start, nil
	}
	if err == nil {
		start.Registering = raw.AutomaticWorkload
	}
	return start, err
}

// An observed grant belongs to the slot, not a picker request. The caller
// passes only the enrolled scope and immutable settings read from that slot.
func (m *Manager) PrepareRecoveryAgent(ctx context.Context, key api.OperationKey, generation string, mode api.LaunchMode, saved api.AgentConversation, expectedNative string, observedTitle RecoveryTitle, settings RecoveryLaunchSettings) (LifecycleLaunchPermit, api.AgentLaunchRequest, error) {
	var permit LifecycleLaunchPermit
	var request api.AgentLaunchRequest
	profile, ok := m.Profile(agentruntime.ProfileKey(settings.Profile))
	if !ok || !settings.exactReopenAllowed() || !profile.Supports(mode) ||
		!saved.MatchesAccount(profile.Provider.String(), saved.Account) || !validWorkspacePath(settings.CWD) ||
		settings.RecoveryRouteDigest != launchRouteDigest(mode, profile, saved.Account, "") {
		return permit, request, ErrRetainedUnavailable
	}
	accountScope := agentruntime.AccountScope
	if settings.ActiveAntigravity {
		// This is permission to resume the saved chat in its original home,
		// not permission to pick a different chat or use the login for input.
		if mode != api.LaunchManaged || profile.Provider != agentruntime.ProviderAntigravity || !api.ValidUUID(expectedNative) {
			return permit, request, ErrRetainedUnavailable
		}
		accountScope = agentruntime.ActiveAntigravityScope
	}
	scope, err := accountScope(profile)
	if err != nil || scope != saved.Account {
		return permit, request, ErrRetainedUnavailable
	}
	request = api.AgentLaunchRequest{
		LaunchProtocol: api.AgentLaunchProtocol, Interface: mode, Conversation: &saved, ExpectedAccount: scope,
		Profile: settings.Profile, CWD: settings.CWD, Model: settings.Model, Effort: settings.Effort,
	}
	if mode == api.LaunchManaged {
		request.SessionProtocol = api.ManagedSessionProtocol
		request.AdditionalDirectories = settings.AdditionalDirectories
	}
	permit, err = m.PrepareLifecycleAgent(ctx, key.Incarnation, generation, request, true, false)
	if err != nil {
		return permit, request, err
	}
	if permit.Conversation == nil || expectedNative != "" && permit.NativeThread != expectedNative ||
		settings.ActiveAntigravity && *permit.Conversation != saved {
		return permit, request, ErrRetainedUnavailable
	}
	if observedTitle.Text != "" {
		if mode != api.LaunchNative || profile.Provider != agentruntime.ProviderCodex || !api.ValidUUID(expectedNative) {
			return permit, request, ErrRecoveryTitleChanged
		}
		resolved, reason := m.recoveryCodexTitle(ctx, profile, scope, observedTitle)
		if reason != "" || resolved != expectedNative {
			return permit, request, ErrRecoveryTitleChanged
		}
	}
	request.Conversation = permit.Conversation
	if mode == api.LaunchNative {
		settings.RouteDigest = launchRouteDigest(mode, profile, scope, permit.NativeThread)
	}
	permit.RecoverySettings = &settings
	return permit, request, nil
}

func (m *Manager) PrepareLifecycleTerminal(ctx context.Context, incarnation api.StoreIncarnation, generation string) (LifecycleLaunchPermit, error) {
	if !api.ValidUUID(generation) || !api.ValidUUID(string(incarnation)) {
		return LifecycleLaunchPermit{}, errors.New("invalid launch generation")
	}
	observed, present, err := m.tmux.InspectServer(ctx)
	if err != nil {
		return LifecycleLaunchPermit{}, err
	}
	server, err := m.admitServer(ctx, observed, present)
	return LifecycleLaunchPermit{Generation: generation, Incarnation: incarnation, Server: server}, err
}

func (m *Manager) FenceLifecycleTerminalDispatch(ctx context.Context, incarnation string) error {
	observed, present, err := m.tmux.InspectServer(ctx)
	if err != nil || !present {
		return err
	}
	server, err := m.admitServer(ctx, observed, present)
	if err != nil {
		return err
	}
	return m.tmux.FenceLaunches(ctx, server, incarnation)
}

// Restore runs with the old gateway excluded. Both socket owners must
// acknowledge the new incarnation, even when the outer owner has exited.
func (m *Manager) FenceLifecycleTerminalEffects(ctx context.Context, incarnation string) error {
	if !api.ValidUUID(incarnation) {
		return errors.New("invalid terminal effect incarnation")
	}
	if err := m.FenceLifecycleTerminalDispatch(ctx, incarnation); err != nil {
		return err
	}
	return m.tmux.FenceRawEffects(ctx, incarnation)
}

// Only the lifecycle service supplies an admission, after checking its
// destination and recording the matching parent grant under its writer gate.
func (p LifecycleLaunchPermit) parent() (*api.SessionRef, string, error) {
	if p.Admission == nil {
		return nil, "", nil
	}
	a := p.Admission
	if !a.Parent.Valid() || !api.ValidUUID(a.ID) || !a.Launch.Valid() {
		return nil, "", errors.New("invalid child launch admission")
	}
	target, ok := a.Parent.BindingTarget()
	if !ok {
		managed, ok := a.Parent.Binding.(api.ManagedBinding)
		if !ok {
			return nil, "", errors.New("invalid parent binding")
		}
		target = api.Target{ConversationID: managed.Conversation}
	}
	ref := target.SessionRef(a.Parent.Address.Host)
	return &ref, strings.ReplaceAll(a.ID, "-", ""), nil
}

func (m *Manager) CreateLifecycleTerminal(ctx context.Context, permit LifecycleLaunchPermit, input TerminalInput) (ObservedSession, error) {
	if !api.ValidUUID(permit.Generation) || permit.Server.Epoch == "" {
		return ObservedSession{}, errors.New("invalid terminal launch permit")
	}
	if input.Parent != nil || input.Admission != "" {
		return ObservedSession{}, errors.New("parent requires lifecycle admission")
	}
	var err error
	input.Parent, input.Admission, err = permit.parent()
	if err != nil {
		return ObservedSession{}, err
	}
	return m.create(ctx, createInput{TerminalInput: input, launchPermit: &permit, nativeGeneration: permit.Generation, holdInput: input.BeforeBirth != nil})
}

func (m *Manager) ObserveLifecycleTerminal(ctx context.Context, permit LifecycleLaunchPermit) (api.OwnedBinding, error) {
	binding, _, err := m.observeLifecycleTerminal(ctx, permit)
	return binding, err
}

func (m *Manager) ObserveLifecycleTerminalDisplay(ctx context.Context, permit LifecycleLaunchPermit) (api.OwnedBinding, Session, error) {
	binding, raw, err := m.observeLifecycleTerminal(ctx, permit)
	if err != nil {
		return binding, Session{}, err
	}
	target := api.LiveTarget{Binding: binding}
	native, _ := target.BindingTarget()
	_, row, err := m.resolve(ctx, native.TmuxID, native.IdentityToken)
	if err != nil {
		return binding, Session{CWD: raw.CWD}, nil
	}
	return binding, Session{TmuxName: row.Name, CWD: raw.CWD, Group: group.DecodeMetadata(row.LocalSession.Group)}, nil
}

func (m *Manager) observeLifecycleTerminal(ctx context.Context, permit LifecycleLaunchPermit) (api.OwnedBinding, *tmux.RawOwner, error) {
	session, pane, err := m.tmux.ObserveLaunch(ctx, permit.Server, permit.Generation)
	if err != nil {
		return api.OwnedBinding{}, nil, err
	}
	raw, err := m.tmux.ReadRawPane(ctx, permit.Server, session, pane, permit.Generation)
	if err != nil {
		return api.OwnedBinding{}, raw, err
	}
	target := api.Target{IdentityToken: permit.Server.SessionToken(session), TmuxID: session, PaneID: pane}
	return api.NewOwnedBinding(target, permit.Generation), raw, nil
}

// True proves this executor can never create its terminal/provider writer.
// Archive, scratch and worktree outcomes remain independent receipts.
func (m *Manager) RevokeLifecycleLaunch(ctx context.Context, permit LifecycleLaunchPermit) (bool, error) {
	if !api.ValidUUID(permit.Generation) {
		return false, errors.New("invalid launch generation")
	}
	if permit.Server != (tmux.ServerIdentity{}) {
		return m.tmux.RevokeLaunch(ctx, permit.Server, permit.Generation)
	}
	dir := managedworker.ResultDirectory(filepath.Dir(m.recovery.path))
	if err := os.MkdirAll(dir, 0700); err != nil {
		return false, err
	}
	path := filepath.Join(dir, "birth-"+permit.Generation+".permit")
	disposition, err := sealLaunchValue(path, "revoked\n")
	if err != nil {
		return false, err
	}
	switch disposition {
	case "revoked\n":
		return true, nil
	case "consumed\n":
		return false, nil
	default:
		return false, errors.New("managed launch permit disposition is unknown")
	}
}

// One permanent name has one value. A lost write or device barrier cannot
// authorize a different value. A reader of its own value seals it before use.
func sealLaunchValue(path, value string) (string, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err == nil {
		_, err = file.WriteString(value)
		if err = errors.Join(err, file.Close()); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}
	data, err := privatefile.Read(path, 64)
	if err == nil && string(data) == value {
		err = privatefile.SealAuthority(path)
	}
	return string(data), err
}

// The draft names the folder and trust decision before an instance exists.
// Bind that selection to only one executor even across store replacement.
func (m *Manager) bindLaunchSelection(p LifecycleLaunchPermit) error {
	if !api.ValidUUID(p.TrustOperation) || !api.ValidUUID(p.Generation) {
		return ErrWorkspaceTrustInvalid
	}
	if _, err := m.readBirth(p.TrustOperation); err == nil {
		return ErrWorkspaceTrustConflict
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	selected, err := sealLaunchValue(m.launchSelectionPath(p.TrustOperation), p.Generation+"\n")
	if err != nil {
		return err
	}
	if selected != p.Generation+"\n" {
		return ErrWorkspaceTrustConflict
	}
	return nil
}

func (m *Manager) launchSelectionPath(id string) string {
	return filepath.Join(filepath.Dir(m.recovery.path), "launch-selection-"+id+".generation")
}

// Resolve both identities in the same account, workspace and catalog read.
func (m *Manager) resolveLaunchConversation(ctx context.Context, mode api.LaunchMode, c api.AgentConversation, cwd string, requireOpen bool) (*api.AgentConversation, string, error) {
	var app, native string
	var err error
	if mode == api.LaunchNative {
		app, native, err = m.nativeConversationIDs(ctx, c, cwd, requireOpen)
	} else {
		app, native, err = m.conversationIDs(ctx, c.Provider, c.Account, cwd, c.Thread, requireOpen)
	}
	if err != nil {
		return nil, "", err
	}
	c.Thread = app
	return &c, native, nil
}

// Exact reopen inherits its original interface. Resolve it before arming to
// choose the right effect owner, then recheck the immutable receipt at dispatch.
func (m *Manager) PrepareLifecycleAgent(ctx context.Context, incarnation api.StoreIncarnation, generation string, request api.AgentLaunchRequest, background, aside bool) (LifecycleLaunchPermit, error) {
	if !api.ValidUUID(generation) || !request.ValidInterface() || background && request.RunAs.UsesSelectedLogin() ||
		request.Assignment != nil && !request.ValidAssignment(generation) {
		return LifecycleLaunchPermit{}, ErrAgentLaunchProtocol
	}
	if request.EnrollmentScope != "" {
		profile, ok := m.Profile(agentruntime.ProfileKey(request.Profile))
		if !ok || api.EnrollmentScope(agentruntime.ConfiguredAccountScope(profile)) != request.EnrollmentScope {
			return LifecycleLaunchPermit{}, errors.New("the selected profile account changed")
		}
		if request.FirstInputID != "" && profile.Provider != agentruntime.ProviderAntigravity {
			return LifecycleLaunchPermit{}, ErrAgentLaunchProtocol
		}
	}
	var prior agentBirth
	var err error
	mode := request.Interface
	if request.ResumeFrom != "" {
		if !request.ValidExactResume(generation) {
			return LifecycleLaunchPermit{}, ErrAgentLaunchProtocol
		}
		prior, err = m.readBirth(request.ResumeFrom)
		if err != nil || prior.Assignment != nil || prior.Settings == nil {
			return LifecycleLaunchPermit{}, ErrRetainedUnavailable
		}
		mode, request.CWD = prior.Receipt.Interface, prior.Settings.CWD
	}
	p := LifecycleLaunchPermit{Generation: generation, Background: background}
	if c := request.Conversation; c != nil {
		p.Conversation, p.NativeThread, err = m.resolveLaunchConversation(ctx, mode, *c, request.CWD, !request.RestoreArchive)
		if err != nil {
			return LifecycleLaunchPermit{}, err
		}
		if request.ResumeFrom != "" {
			settings, err := prior.exactSettings(*p.Conversation, p.NativeThread)
			if err != nil {
				return LifecycleLaunchPermit{}, err
			}
			if mode == api.LaunchNative && settings.ActiveAntigravity && !request.RunAs.UsesSelectedLogin() {
				return LifecycleLaunchPermit{}, errors.New("account_unverified")
			}
		}
	}
	if mode == api.LaunchNative {
		terminal, err := m.PrepareLifecycleTerminal(ctx, incarnation, generation)
		terminal.Conversation, terminal.NativeThread, terminal.Background = p.Conversation, p.NativeThread, background
		return terminal, err
	}
	if mode != api.LaunchManaged {
		return LifecycleLaunchPermit{}, ErrAgentLaunchProtocol
	}
	if p.Conversation == nil {
		if !background && !aside && request.ForkFrom == nil && request.DelegationModes == nil {
			permission, remember, err := m.resolveNewThread(&request)
			if err != nil {
				return p, err
			}
			p.NewThread = &newThreadLaunch{
				Profile: request.Profile, Account: request.ExpectedAccount, Model: request.Model, Effort: request.Effort,
				Permission: permission, Remember: remember,
			}
		}
		profile, ok := m.Profile(agentruntime.ProfileKey(request.Profile))
		if !ok {
			return p, errors.New("selected profile unavailable")
		}
		placements := profile.Placements(mode)
		if request.Scratch && !slices.Contains(placements, api.PlacementScratch) ||
			request.NewWorktree && !slices.Contains(placements, api.PlacementWorktree) {
			return p, errors.New(api.WorkspacePlacementUnavailable)
		}
		scope := agentruntime.AccountScope
		if request.RunAs.UsesSelectedLogin() && profile.Provider == agentruntime.ProviderAntigravity {
			scope = agentruntime.ActiveAntigravityScope
		}
		account, err := scope(profile)
		if err != nil {
			return p, err
		}
		p.Conversation = &api.AgentConversation{Provider: profile.Provider.String(), Account: account, Thread: generation}
	}
	return p, nil
}

// RecoveredNativeSelection is the successor's current foreground proof.
type RecoveredNativeSelection struct {
	Source    RecoverySource
	Selection RecoverySelection
}

type LifecycleAgentResult struct {
	CWD                string // effective workspace recorded by the launcher; empty if unavailable
	RecoveredNative    *RecoveredNativeSelection
	Receipt            api.AgentLaunchReceipt
	Binding            api.SessionBinding
	Conversation       *api.AgentConversation
	NativeThread       string
	AwaitProviderUntil time.Time
}

func (m *Manager) CreateLifecycleAside(ctx context.Context, permit LifecycleLaunchPermit, request api.AgentLaunchRequest, aside api.ReviewAsideLaunch) (LifecycleAgentResult, error) {
	parent, admission, err := permit.parent()
	fork := permit.NativeThread
	needsFork := aside.SideChatFrom != nil && !aside.Setup.EmptyFork
	if err != nil || parent == nil || *parent != aside.Setup.Supervisor || permit.Conversation == nil ||
		permit.Conversation.Thread != permit.Generation || !permit.Conversation.MatchesAccount(aside.Setup.Provider, aside.Setup.Account) ||
		needsFork && !api.ValidUUID(fork) || !needsFork && fork != "" {
		return LifecycleAgentResult{}, ErrAgentLaunchProtocol
	}
	request.Parent, request.Admission = parent, admission
	receipt, err := m.launchAgent(ctx, permit.Generation, request, group.Label{}, aside.Setup.Provider, aside.Setup.Account,
		aside.SideChatFrom, fork, aside.Setup.ForkTurn, false, permit)
	if err != nil {
		return LifecycleAgentResult{Receipt: receipt}, err
	}
	return m.lifecycleAgentResult(ctx, permit, receipt)
}

func (m *Manager) CreateLifecycleAgent(ctx context.Context, permit LifecycleLaunchPermit, request api.AgentLaunchRequest, label group.Label) (LifecycleAgentResult, error) {
	if !api.ValidUUID(permit.Generation) || !request.ValidInterface() ||
		(request.ResumeFrom != "" && !request.ValidExactResume(permit.Generation)) {
		return LifecycleAgentResult{}, errors.New("launch permit does not match the requested interface")
	}
	if request.Parent != nil || request.Admission != "" {
		return LifecycleAgentResult{}, errors.New("parent requires lifecycle admission")
	}
	var err error
	if a := request.Assignment; a != nil {
		parent, _, e := permit.parent()
		if e != nil || !request.ValidAssignment(permit.Generation) || permit.Server.Epoch == "" || permit.AssignmentCaller == "" ||
			(a.Parent == nil) != (parent == nil) || (a.Parent != nil && *parent != a.Parent.Session) {
			return LifecycleAgentResult{}, ErrAgentLaunchProtocol
		}
		receipt, e := m.launchAssignment(ctx, permit.Generation, request, permit.AssignmentCaller, &permit)
		if e != nil {
			return LifecycleAgentResult{Receipt: receipt}, e
		}
		return m.lifecycleAgentResult(ctx, permit, receipt)
	}
	if permit.AssignmentCaller != "" {
		return LifecycleAgentResult{}, ErrAgentLaunchProtocol
	}
	request.Parent, request.Admission, err = permit.parent()
	if err != nil {
		return LifecycleAgentResult{}, err
	}
	if permit.Background && request.RunAs.UsesSelectedLogin() {
		return LifecycleAgentResult{}, ErrAgentLaunchProtocol
	}
	receipt, err := m.launchAgent(ctx, permit.Generation, request, label, "", "", nil, "", "", !permit.Background, permit)
	if err != nil {
		return LifecycleAgentResult{Receipt: receipt}, err
	}
	return m.lifecycleAgentResult(ctx, permit, receipt)
}

func (m *Manager) ObserveLifecycleAgent(ctx context.Context, permit LifecycleLaunchPermit) (LifecycleAgentResult, error) {
	if !api.ValidUUID(permit.Generation) {
		return LifecycleAgentResult{}, errors.New("invalid launch generation")
	}
	receipt, err := m.observeLaunch(ctx, permit.Generation, &permit)
	if err != nil {
		return LifecycleAgentResult{Receipt: receipt}, err
	}
	return m.lifecycleAgentResult(ctx, permit, receipt)
}

func (m *Manager) lifecycleAgentResult(ctx context.Context, permit LifecycleLaunchPermit, receipt api.AgentLaunchReceipt) (LifecycleAgentResult, error) {
	result := LifecycleAgentResult{Receipt: receipt, Conversation: permit.Conversation, NativeThread: permit.NativeThread}
	stockCodex := receipt.Interface == api.LaunchNative && permit.Conversation != nil && strings.EqualFold(permit.Conversation.Provider, agentruntime.ProviderCodex.String())
	if stockCodex {
		result.Conversation, result.NativeThread = nil, ""
	}
	if receipt.State != "created" && receipt.State != "reattached" {
		if receipt.State == "unknown" && receipt.Interface == api.LaunchManaged {
			if birth, err := m.readBirth(permit.Generation); err == nil && birth.Receipt.State == "unknown" {
				result.AwaitProviderUntil = birth.AwaitProviderUntil
			}
		}
		return result, nil
	}
	birth, birthErr := m.readBirth(permit.Generation)
	workspaceBirth, workspaceErr := birth, birthErr
	if birthErr == nil && receipt.State == "reattached" {
		// A visit uses the existing session's directory, even if the new
		// request selected a different one.
		generation := birth.ReattachedGeneration
		if receipt.Interface == api.LaunchNative && receipt.Open != nil {
			generation = receipt.Open.Generation
		}
		workspaceBirth, workspaceErr = m.readBirth(generation)
	}
	if workspaceErr == nil && workspaceBirth.Receipt.State == "created" && workspaceBirth.Settings != nil && !workspaceBirth.Settings.PendingCheckout {
		result.CWD = workspaceBirth.Settings.CWD
	}
	if permit.AssignmentCaller != "" {
		if receipt.NativeInput == nil || api.AssignmentLaunchID(receipt.NativeInput.InputID) != permit.Generation ||
			receipt.LaunchID != permit.Generation || receipt.Interface != api.LaunchNative || receipt.State != "created" || receipt.Target == nil {
			return result, errWriterUnavailable
		}
		owned, e := m.ObserveLifecycleTerminal(ctx, permit)
		if e != nil {
			return result, e
		}
		if owned != api.NewOwnedBinding(*receipt.Target, permit.Generation) {
			return result, errWriterUnavailable
		}
		result.Binding = owned
		return result, nil
	}
	if receipt.LaunchID != permit.Generation || receipt.Target == nil || receipt.Open == nil {
		return result, errWriterUnavailable
	}
	if permit.Destination != nil {
		proof, err := m.recoveredNativeSelection(ctx, permit, receipt)
		if err != nil {
			return result, err
		}
		result.Binding = api.NewOwnedBinding(*receipt.Target, permit.Generation)
		result.RecoveredNative = &proof
		return result, nil
	}
	if receipt.Interface == api.LaunchNative {
		if receipt.State == "created" && stockCodex {
			// The terminal was created even if the gateway died before committing
			// the operation or the process has since changed chats or exited.
			binding, proved := birth.codexBirthBinding()
			if birthErr != nil || !proved || !birth.matchesConversation(*permit.Conversation) || birth.ResumeThread != permit.NativeThread ||
				binding != api.NewOwnedBinding(*receipt.Target, permit.Generation) || binding.Session != permit.Server.SessionToken(receipt.Target.TmuxID) {
				return result, errWriterUnavailable
			}
			result.Binding = binding
			return result, nil
		}
		if receipt.Open.Kind != "terminal" {
			return result, errWriterUnavailable
		}
		if receipt.State == "created" {
			owned, err := m.ObserveLifecycleTerminal(ctx, permit)
			if err != nil {
				return result, err
			}
			if owned != api.NewOwnedBinding(*receipt.Target, receipt.Open.Generation) {
				return result, errWriterUnavailable
			}
			result.Binding = owned
			return result, nil
		}
		target := *receipt.Target
		original, err := parseLifetime(target.TmuxID, target.IdentityToken)
		if err != nil || original != permit.Server || receipt.Open.PaneID != target.PaneID {
			return result, errWriterUnavailable
		}
		if _, err := m.tmux.ReadRawPane(ctx, original, target.TmuxID, target.PaneID, receipt.Open.Generation); err != nil {
			return result, err
		}
		result.Binding = api.NewOwnedBinding(target, receipt.Open.Generation)
		return result, nil
	}
	if permit.Server != (tmux.ServerIdentity{}) || receipt.Open.Kind != "managed" {
		return result, errWriterUnavailable
	}
	if birthErr != nil || birth.Settings == nil || birth.Conversation == nil || birth.Conversation.Thread != receipt.Target.ConversationID {
		return result, errWriterUnavailable
	}
	expected := permit.Generation
	if receipt.State == "reattached" {
		expected = birth.ReattachedGeneration
	}
	held, err := m.readWriter(*birth.Conversation)
	if err != nil || !api.ValidUUID(expected) || held.LaunchID != expected || held.NotStarted {
		return result, errWriterUnavailable
	}
	boot, err := process.BootIdentity()
	if err != nil || held.Boot != boot {
		return result, errWriterUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if receipt.State == "reattached" {
		proof := m.qualifyLegacyWriter(ctx, boot, held)
		b, ok := proof.Binding.(api.ManagedBinding)
		if proof.Phase != "active" || !ok || permit.Conversation == nil || *permit.Conversation != held.Conversation || (permit.NativeThread != "" && proof.NativeThread != permit.NativeThread) {
			return result, errWriterUnavailable
		}
		result.Binding, result.NativeThread = b, proof.NativeThread
		return result, nil
	}
	witness, err := managedworker.ObserveBirth(ctx, held.Socket, held.PID, held.Start)
	if err != nil {
		return result, err
	}
	if !witness.Ready || witness.Protocol != api.ManagedSessionProtocol || witness.Generation != expected ||
		!strings.EqualFold(witness.Provider, held.Conversation.Provider) || witness.Thread != held.Conversation.Thread || witness.Account != held.Conversation.Account || !api.ValidUUID(witness.NativeThread) || !api.ValidUUID(witness.Epoch) ||
		permit.Conversation == nil || *permit.Conversation != held.Conversation || (permit.NativeThread != "" && permit.NativeThread != witness.NativeThread) {
		return result, errWriterUnavailable
	}
	account := api.BoundSubscriber(witness.Account)
	if birth.Settings.ActiveAntigravity {
		account = api.BoundOwnerHome(witness.Account)
	}
	result.Binding = api.ManagedBinding{Conversation: witness.Thread, Account: account, Epoch: witness.Epoch}
	result.NativeThread = witness.NativeThread
	return result, nil
}

// A reserved placement settles only on its own new foreground. Stock Codex
// proves a terminal here, while Claude independently identifies its chat.
func (m *Manager) recoveredNativeSelection(ctx context.Context, permit LifecycleLaunchPermit, receipt api.AgentLaunchReceipt) (RecoveredNativeSelection, error) {
	d := permit.Destination
	if !d.Valid() || permit.Server != d.Server || permit.Conversation == nil || !api.ValidUUID(permit.NativeThread) ||
		receipt.Interface != api.LaunchNative || receipt.State != "created" || receipt.Open.Kind != "terminal" || receipt.Open.PaneID != d.Pane ||
		receipt.Target.TmuxID != d.Session || receipt.Target.PaneID != d.Pane || receipt.Target.IdentityToken != d.Server.SessionToken(d.Session) || receipt.Open.Generation != permit.Generation {
		return RecoveredNativeSelection{}, errWriterUnavailable
	}
	live, err := m.observeRecoverySelections(ctx, d.Pane)
	if err != nil {
		return RecoveredNativeSelection{}, err
	}
	held, err := m.readWriter(*permit.Conversation)
	if err != nil || held.NotStarted || held.Boot != live.Source.BootID || held.LaunchID != permit.Generation || held.NativeGeneration != permit.Generation ||
		held.Target == nil || *held.Target != *receipt.Target {
		return RecoveredNativeSelection{}, errors.Join(errWriterUnavailable, err)
	}
	binding := api.NewOwnedBinding(*receipt.Target, permit.Generation)
	for _, sample := range live.Selections {
		if sample.Server != d.Server || sample.Pane != d.Pane || !slices.Contains(sample.Bindings, api.SessionBinding(binding)) ||
			!sample.Observed || sample.Foreground.PID != held.PID || sample.Foreground.StartIdentity != held.Start ||
			!permit.Conversation.MatchesAccount(sample.Provider.String(), sample.Account) {
			continue
		}
		switch sample.Provider {
		case agentruntime.ProviderCodex:
			birth, err := m.readBirth(permit.Generation)
			proved, ok := birth.codexBirthBinding()
			dispatch, _ := m.nativeCodexRoute(permit.Generation)
			if err != nil || !ok || proved != binding || !birth.matchesConversation(*permit.Conversation) || birth.ResumeThread != permit.NativeThread ||
				held.NativeThread != "" || sample.Mode != "title" || sample.Thread != "" || string(sample.Profile) != birth.Settings.Profile ||
				!m.observedCodexTerminal(ctx, birth, held, dispatch, sample.Root.PID) {
				return RecoveredNativeSelection{}, errWriterUnavailable
			}
		case agentruntime.ProviderClaude:
			if sample.Mode != "registry" || sample.Reason != "" || sample.Thread != permit.NativeThread || held.NativeThread != permit.NativeThread {
				return RecoveredNativeSelection{}, errWriterUnavailable
			}
		default:
			return RecoveredNativeSelection{}, errWriterUnavailable
		}
		return RecoveredNativeSelection{Source: live.Source, Selection: sample}, nil
	}
	return RecoveredNativeSelection{}, errWriterUnavailable
}

// PresentCodexOpen only offers the original terminal, never a live chat control.
func (m *Manager) PresentCodexOpen(ctx context.Context, requested api.AgentConversation, receipt api.LifecycleLaunchReceipt) api.LifecycleLaunchReceipt {
	effect := receipt.Effects
	if effect == nil || effect.Interface != api.LaunchNative ||
		effect.State != "created" && effect.State != "reattached" && effect.State != api.LaunchWriterInUse {
		return receipt
	}
	if receipt.Target != nil && effect.Target != nil {
		owned, ok := receipt.Target.Binding.(api.OwnedBinding)
		if ok && owned == api.NewOwnedBinding(*effect.Target, owned.Generation) &&
			m.codexVisitOpen(ctx, requested, "", effect.Target, owned.Generation) {
			current := *effect
			current.Open = &api.SessionOpen{Kind: "terminal", PaneID: owned.Pane, Generation: owned.Generation}
			receipt.Effects = &current
			return receipt
		}
	}
	current := *effect
	current.Target, current.Open, current.Terminal = nil, nil, nil
	receipt.Target, receipt.Effects = nil, &current
	if receipt.Phase == api.LaunchOpened {
		receipt.Phase, receipt.Reason = api.LaunchUnresolved, "the original codex terminal is no longer available"
	}
	return receipt
}
