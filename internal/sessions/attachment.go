package sessions

import (
	"context"
	"errors"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// TerminalVisit captures the authorized selection before upgrade. It grants
// no effect until OpenTerminal checks the exact native pane incarnation.
type TerminalVisit struct {
	target      TerminalTarget
	binding     terminal.Binding
	rootPID     int
	cwd         string
	panePID     processinfo.PID
	inactiveRaw bool
	agent       *agentruntime.Agent
	foreground  *processinfo.Observation
	raw         *tmuxclient.RawTerminal
}

func (manager *Manager) AdmitTerminal(ctx context.Context, live api.LiveTarget) (TerminalVisit, error) {
	if binding, ok := live.Binding.(api.OwnedBinding); ok {
		session, raw, err := manager.observeBoundRawTerminal(ctx, binding)
		if err != nil {
			return TerminalVisit{}, err
		}
		target, _ := live.BindingTarget()
		return TerminalVisit{target: TerminalTargetFrom(target), binding: terminal.OwnedBinding(binding.Generation),
			panePID: processinfo.PID(raw.ShellPID), cwd: session.CWD, agent: session.Agent, foreground: session.activeProcess, raw: raw}, nil
	}
	visit, _, err := manager.observeTerminalVisit(ctx, live)
	return visit, err
}

// ResolveOwnedTerminal inspects an already admitted lifecycle binding, never a
// generation supplied to the old workspace route by itself.
func (manager *Manager) ResolveOwnedTerminal(ctx context.Context, binding api.OwnedBinding) (Session, error) {
	session, _, err := manager.observeBoundRawTerminal(ctx, binding)
	return session, err
}

func (manager *Manager) observeBoundRawTerminal(ctx context.Context, binding api.OwnedBinding) (Session, *tmuxclient.RawTerminal, error) {
	bound, ok := (api.LiveTarget{Binding: binding}).BindingTarget()
	if !ok {
		return Session{}, nil, ErrTerminalTargetChanged
	}
	raw, err := manager.tmux.ResolveRawTerminal(ctx, binding.Pane, binding.Generation)
	if err != nil {
		return Session{}, nil, terminalAdmissionError(err)
	}
	if raw == nil {
		return Session{}, nil, ErrTerminalTargetChanged
	}
	server, err := parseLifetime(bound.TmuxID, bound.IdentityToken)
	if err != nil {
		return Session{}, nil, err
	}
	row := tmuxclient.InventoryRow{ID: bound.TmuxID, PaneID: bound.PaneID, PanePID: raw.ShellPID, CWD: raw.CWD}
	session := enrichSession(server, row, manager.settings.Load())
	if session.Agent != nil && session.Agent.WorkerSocket != "" {
		return Session{}, nil, managedworker.ErrSessionProtocol
	}
	if session.ActiveProcessFailed() {
		return Session{}, nil, ErrTerminalUnavailable
	}
	session.activeRawOwner = &raw.RawOwner
	session.RawPanes = []api.RawPane{raw.RawPane}
	return session, raw, nil
}

// Checkout uses the selected pane's live cwd and requires it to remain active.
func (manager *Manager) CheckoutTerminal(ctx context.Context, live api.LiveTarget) (Session, error) {
	visit, row, err := manager.observeTerminalVisit(ctx, live)
	if err != nil {
		return Session{}, err
	}
	if visit.inactiveRaw || visit.cwd == "" || row.Connection != nil {
		return Session{}, ErrTerminalTargetChanged
	}
	row.CWD = visit.cwd
	return row, nil
}

func (manager *Manager) observeTerminalVisit(ctx context.Context, live api.LiveTarget) (TerminalVisit, Session, error) {
	bound, ok := live.BindingTarget()
	if !ok {
		return TerminalVisit{}, Session{}, ErrTerminalTargetChanged
	}
	server, row, err := manager.resolve(ctx, bound.TmuxID, bound.IdentityToken)
	if err != nil {
		return TerminalVisit{}, Session{}, err
	}
	visit := TerminalVisit{target: TerminalTargetFrom(bound), panePID: processinfo.PID(row.PanePID)}
	var owners []tmuxclient.RawOwner
	switch binding := live.Binding.(type) {
	case api.OwnedBinding:
		owner, err := manager.tmux.ReadRawPane(ctx, server, bound.TmuxID, bound.PaneID, binding.Generation)
		if err != nil {
			return TerminalVisit{}, Session{}, terminalAdmissionError(err)
		}
		visit.binding, visit.cwd = terminal.OwnedBinding(binding.Generation), owner.CWD
		visit.panePID = processinfo.PID(owner.ShellPID)
		if row.PaneID != bound.PaneID {
			visit.inactiveRaw = true
			return visit, Session{}, nil
		}
		owners = []tmuxclient.RawOwner{*owner}
	case api.ImportedBinding:
		session, pinned, err := manager.observeImportedView(ctx, server, row, visit.target)
		if err != nil {
			return TerminalVisit{}, Session{}, terminalAdmissionError(err)
		}
		visit.binding, visit.rootPID = terminal.ImportedBinding(binding.Birth), pinned.ProcessID
		// An alternate shell can attach, but supplies no launch or checkout setup.
		if session.Open().Kind != "direct" || session.directRoot != bound.Root {
			return visit, Session{}, nil
		}
		visit.cwd, visit.agent, visit.foreground = row.CWD, session.Agent, session.activeProcess
		return visit, session, nil
	default:
		return TerminalVisit{}, Session{}, ErrTerminalTargetChanged
	}
	session := enrichOwnedSession(server, row, manager.settings.Load(), owners)
	if session.Agent != nil && session.Agent.WorkerSocket != "" {
		return TerminalVisit{}, Session{}, managedworker.ErrSessionProtocol
	}
	if session.ActiveProcessFailed() {
		return TerminalVisit{}, Session{}, ErrTerminalUnavailable
	}
	visit.rootPID = session.directPID
	visit.agent, visit.foreground = session.Agent, session.activeProcess
	return visit, session, nil
}

func terminalAdmissionError(err error) error {
	if errors.Is(err, tmuxclient.WorkspaceSourceChanged) {
		return ErrTerminalTargetChanged
	}
	return err
}

// Read and attach can navigate another exact interactive shell without making
// it the configured launch shell or changing the programmatic control surface.
func (manager *Manager) observeImportedView(ctx context.Context, server tmuxclient.ServerIdentity, row tmuxclient.InventoryRow, target TerminalTarget) (Session, tmuxclient.PaneTarget, error) {
	if row.PaneID != target.PaneID || target.Root == "" {
		return Session{}, tmuxclient.PaneTarget{}, ErrTerminalTargetChanged
	}
	owned, err := manager.tmux.HasRawAnchor(ctx, server, row.ID)
	if err != nil {
		return Session{}, tmuxclient.PaneTarget{}, err
	}
	if owned {
		return Session{}, tmuxclient.PaneTarget{}, ErrTerminalTargetChanged
	}
	s := enrichOwnedSession(server, row, manager.settings.Load(), nil)
	if s.Agent != nil && s.Agent.WorkerSocket != "" {
		return Session{}, tmuxclient.PaneTarget{}, managedworker.ErrSessionProtocol
	}
	if s.ActiveProcessFailed() {
		return Session{}, tmuxclient.PaneTarget{}, ErrTerminalUnavailable
	}
	if s.directRoot != target.Root || s.Open().Kind != "direct" {
		root, err := processinfo.Observe(processinfo.PID(row.PanePID))
		if err != nil || target.Root != strconv.Itoa(row.PanePID)+"."+string(root.StartIdentity) ||
			s.Agent != nil || s.Connection != nil || s.activeProcess == nil ||
			(root.ExecutableBase() != "bash" && root.ExecutableBase() != "zsh") ||
			s.activeProcess.SessionID != root.SessionID || s.activeProcess.TerminalDevice != root.TerminalDevice ||
			!processinfo.InteractiveShellProcess(root, root.Executable) {
			return Session{}, tmuxclient.PaneTarget{}, ErrTerminalTargetChanged
		}
	}
	pane := target.paneTarget()
	pane.ProcessID = row.PanePID
	return s, pane, nil
}

// OpenTerminal uses the admitted pane even if the active pane changed after
// the upgrade. Tmux rejects a replaced pane or changed server before Ready.
func (manager *Manager) OpenTerminal(lifetime, startup context.Context, visit TerminalVisit, size terminal.Resize, touch bool) (*tmuxclient.Attachment, error) {
	var owner *tmuxclient.RawOwner
	target := visit.target.paneTarget()
	target.ProcessID = visit.rootPID
	switch selected := visit.binding.(type) {
	case terminal.OwnedBinding:
		current, err := manager.tmux.ResolveRawTerminal(startup, target.PaneID, string(selected))
		if err != nil {
			return nil, terminalAdmissionError(err)
		}
		if current == nil || visit.raw == nil || !current.SameBinding(*visit.raw) {
			return nil, ErrTerminalTargetChanged
		}
		owner = &current.RawOwner
		// Outer presence can improve counts, but it confers no visit authority.
		if anchor, err := manager.tmux.ReadRawPane(startup, target.Server, target.SessionID, target.PaneID, string(selected)); err == nil &&
			anchor.InnerServer == owner.InnerServer && anchor.InnerSession == owner.InnerSession &&
			anchor.InnerPane == owner.InnerPane && anchor.ShellPID == owner.ShellPID {
			owner.OuterPID = anchor.OuterPID
		}
	case terminal.ImportedBinding:
		if err := manager.requireManagedLifetime(startup, target.Server); err != nil {
			return nil, err
		}
	default:
		return nil, ErrTerminalTargetChanged
	}
	return manager.tmux.AttachPane(lifetime, startup, target, owner, size.Columns, size.Rows, touch)
}

func (manager *Manager) rawOwner(ctx context.Context, target TerminalTarget, generation string) (*tmuxclient.RawOwner, error) {
	server, err := parseLifetime(target.TmuxID, target.IdentityToken)
	if err != nil {
		return nil, err
	}
	if err := manager.requireManagedLifetime(ctx, server); err != nil {
		return nil, err
	}
	return manager.tmux.ReadRawPane(ctx, server, target.TmuxID, target.PaneID, generation)
}

func (manager *Manager) ReadShellGrid(ctx context.Context, target TerminalTarget, generation string) (api.TerminalGrid, error) {
	owner, err := manager.rawOwner(ctx, target, generation)
	if err != nil {
		return api.TerminalGrid{}, err
	}
	return manager.tmux.CaptureShellGrid(ctx, *owner)
}

func (manager *Manager) RunReviewedShell(ctx context.Context, incarnation api.StoreIncarnation, binding api.OwnedBinding, cwd, command string, validate func() error) error {
	if !api.ValidUUID(string(incarnation)) {
		return ErrTerminalTargetChanged
	}
	address, ok := (api.LiveTarget{Binding: binding}).BindingTarget()
	if !ok {
		return ErrTerminalTargetChanged
	}
	target := TerminalTarget{TmuxID: address.TmuxID, IdentityToken: address.IdentityToken, PaneID: address.PaneID}
	owner, err := manager.rawOwner(ctx, target, binding.Generation)
	if err != nil {
		return err
	}
	if owner.CWD != cwd {
		return ErrTerminalTargetChanged
	}
	check := func() error {
		current, err := manager.rawOwner(ctx, target, binding.Generation)
		if err != nil {
			return err
		}
		if current.CWD != cwd || current.InnerServer != owner.InnerServer || current.InnerPane != owner.InnerPane {
			return ErrTerminalTargetChanged
		}
		return validate()
	}
	return manager.tmux.PasteFirstInput(ctx, *owner, owner.ShellPID, cwd, command, incarnation, check)
}
