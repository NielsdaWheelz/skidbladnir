package sessions

import (
	"context"
	"errors"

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
}

func (manager *Manager) AdmitTerminal(ctx context.Context, live api.LiveTarget) (TerminalVisit, error) {
	visit, _, err := manager.observeTerminalVisit(ctx, live)
	return visit, err
}

// Checkout uses the selected pane's live cwd and requires it to remain active.
func (manager *Manager) CheckoutTerminal(ctx context.Context, live api.LiveTarget) (Session, error) {
	visit, row, err := manager.observeTerminalVisit(ctx, live)
	if err != nil {
		return Session{}, err
	}
	if visit.inactiveRaw || row.Connection != nil {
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
		if row.PaneID != bound.PaneID {
			return TerminalVisit{}, Session{}, ErrTerminalTargetChanged
		}
		owned, err := manager.tmux.HasRawAnchor(ctx, server, bound.TmuxID)
		if err != nil {
			return TerminalVisit{}, Session{}, terminalAdmissionError(err)
		}
		if owned {
			return TerminalVisit{}, Session{}, ErrTerminalTargetChanged
		}
		visit.binding, visit.cwd = terminal.ImportedBinding(binding.Birth), row.CWD
	}
	session := enrichOwnedSession(server, row, manager.settings.Load(), owners)
	if session.Agent != nil && session.Agent.WorkerSocket != "" {
		return TerminalVisit{}, Session{}, managedworker.ErrSessionProtocol
	}
	if session.ForegroundFailed() {
		return TerminalVisit{}, Session{}, ErrTerminalUnavailable
	}
	if bound.Root != "" && (session.Open().Kind != "direct" || session.directRoot != bound.Root) {
		return TerminalVisit{}, Session{}, ErrTerminalTargetChanged
	}
	visit.rootPID = session.directPID
	visit.agent, visit.foreground = session.Agent, session.foreground
	return visit, session, nil
}

func terminalAdmissionError(err error) error {
	if errors.Is(err, tmuxclient.WorkspaceSourceChanged) {
		return ErrTerminalTargetChanged
	}
	return err
}

// OpenTerminal uses the admitted pane even if the active pane changed after
// the upgrade. Tmux rejects a replaced pane or changed server before Ready.
func (manager *Manager) OpenTerminal(lifetime, startup context.Context, visit TerminalVisit, size terminal.Resize, touch bool) (*tmuxclient.Attachment, error) {
	var owner *tmuxclient.RawOwner
	target := visit.target.paneTarget()
	target.ProcessID = visit.rootPID
	switch selected := visit.binding.(type) {
	case terminal.OwnedBinding:
		// The exact outer pane read already proves the server lifetime.
		// Reuse that observation for native service admission.
		current, err := manager.tmux.ReadRawPane(startup, target.Server, target.SessionID, target.PaneID, string(selected))
		if err != nil {
			return nil, terminalAdmissionError(err)
		}
		if err := manager.requireManaged(startup, tmuxclient.ServerObservation{Identity: target.Server, SessionCount: 1}, true); err != nil {
			return nil, err
		}
		owner = current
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
