package sessions

import (
	"context"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// TerminalVisit captures the authorized selection before upgrade. It grants
// no effect until OpenTerminal checks the exact native pane incarnation.
type TerminalVisit struct {
	target  TerminalTarget
	binding terminal.Binding
	rootPID int
}

func (manager *Manager) AdmitTerminal(ctx context.Context, id, identity, pane string, binding terminal.Binding) (TerminalVisit, error) {
	server, row, err := manager.resolve(ctx, id, identity)
	if err != nil {
		return TerminalVisit{}, err
	}
	target := TerminalTarget{TmuxID: id, IdentityToken: identity, PaneID: pane}
	var owners []tmuxclient.RawOwner
	switch selected := binding.(type) {
	case terminal.OwnedBinding:
		owner, err := manager.tmux.ReadRawPane(ctx, server, id, pane, string(selected))
		if err != nil {
			return TerminalVisit{}, err
		}
		if row.PaneID != pane {
			return TerminalVisit{target: target, binding: selected}, nil
		}
		owners = []tmuxclient.RawOwner{*owner}
	case terminal.ImportedBinding:
		target.Root = string(selected)
		_, pinned, err := manager.observeImportedView(ctx, server, row, target)
		if err != nil {
			return TerminalVisit{}, err
		}
		return TerminalVisit{target: target, binding: selected, rootPID: pinned.ProcessID}, nil
	default:
		return TerminalVisit{}, ErrTerminalTargetChanged
	}
	session := enrichOwnedSession(server, row, manager.settings.Load(), owners)
	if session.Agent != nil && session.Agent.WorkerSocket != "" {
		return TerminalVisit{}, managedworker.ErrSessionProtocol
	}
	if session.ForegroundFailed() {
		return TerminalVisit{}, ErrTerminalUnavailable
	}
	return TerminalVisit{target: target, binding: binding, rootPID: session.directPID}, nil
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
	if s.ForegroundFailed() {
		return Session{}, tmuxclient.PaneTarget{}, ErrTerminalUnavailable
	}
	if s.directRoot != target.Root || s.Open().Kind != "direct" {
		root, err := process.Observe(process.PID(row.PanePID))
		if err != nil || target.Root != strconv.Itoa(row.PanePID)+"."+string(root.StartIdentity) ||
			s.Agent != nil || s.Connection != nil || s.foreground == nil ||
			(root.ExecutableBase() != "bash" && root.ExecutableBase() != "zsh") ||
			s.foreground.SessionID != root.SessionID || s.foreground.TerminalDevice != root.TerminalDevice ||
			!process.InteractiveShellProcess(root, root.Executable) {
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
		current, err := manager.rawOwner(startup, visit.target, string(selected))
		if err != nil {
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
