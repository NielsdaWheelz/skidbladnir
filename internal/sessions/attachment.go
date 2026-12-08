package sessions

import (
	"context"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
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

// observeTerminalSession reads the selected workspace and its pane owners
// without resolving detached conversations or normalizing inventory metadata.
func (manager *Manager) observeTerminalSession(ctx context.Context, id, identity string) (Session, tmuxclient.InventoryRow, error) {
	server, row, err := manager.resolve(ctx, id, identity)
	if err != nil {
		return Session{}, tmuxclient.InventoryRow{}, err
	}
	owners, err := manager.tmux.ReadRawPanes(ctx, server)
	if err != nil {
		return Session{}, tmuxclient.InventoryRow{}, ErrTerminalUnavailable
	}
	return enrichOwnedSession(server, row, manager.settings.Load(), owners[id]), row, nil
}

func (manager *Manager) AdmitTerminal(ctx context.Context, id, identity, pane string, binding terminal.Binding) (TerminalVisit, error) {
	session, _, err := manager.observeTerminalSession(ctx, id, identity)
	if err != nil {
		return TerminalVisit{}, err
	}
	if session.ActivePaneID == pane {
		if session.Agent != nil && session.Agent.WorkerSocket != "" {
			return TerminalVisit{}, managedworker.ErrSessionProtocol
		}
		if session.ForegroundFailed() {
			return TerminalVisit{}, ErrTerminalUnavailable
		}
	}
	target := TerminalTarget{TmuxID: id, IdentityToken: identity, PaneID: pane}
	switch selected := binding.(type) {
	case terminal.ImportedBinding:
		if session.Open().Kind == "direct" && session.ActivePaneID == pane && session.directRoot == string(selected) {
			target.Root = string(selected)
			return TerminalVisit{target: target, binding: selected, rootPID: session.directPID}, nil
		}
	case terminal.OwnedBinding:
		for _, owner := range session.RawPanes {
			if owner.PaneID == pane && owner.Generation == string(selected) {
				return TerminalVisit{target: target, binding: selected}, nil
			}
		}
	}
	return TerminalVisit{}, ErrTerminalTargetChanged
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
	owners, err := manager.tmux.ReadRawPanes(ctx, server)
	if err != nil {
		return nil, err
	}
	for _, owner := range owners[target.TmuxID] {
		if owner.PaneID == target.PaneID && owner.Generation == generation {
			return &owner, nil
		}
	}
	return nil, ErrTerminalTargetChanged
}

func (manager *Manager) ReadShellGrid(ctx context.Context, target TerminalTarget, generation string) (api.TerminalGrid, error) {
	owner, err := manager.rawOwner(ctx, target, generation)
	if err != nil {
		return api.TerminalGrid{}, err
	}
	return manager.tmux.CaptureShellGrid(ctx, *owner)
}

// RunCreatedShell sends one reviewed command to the exact raw shell just created.
func (manager *Manager) RunCreatedShell(ctx context.Context, created ObservedSession, cwd, command string, validate func() error) error {
	row := created.Session
	if len(row.RawPanes) != 1 {
		return ErrTerminalTargetChanged
	}
	pane := row.RawPanes[0]
	target := TerminalTarget{TmuxID: row.TmuxID, IdentityToken: row.IdentityToken, PaneID: pane.PaneID}
	owner, err := manager.rawOwner(ctx, target, pane.Generation)
	if err != nil {
		return err
	}
	if owner.CWD != cwd {
		return ErrTerminalTargetChanged
	}
	return manager.tmux.RunShellCommand(ctx, *owner, command, func() error {
		current, err := manager.rawOwner(ctx, target, pane.Generation)
		if err != nil {
			return err
		}
		if current.CWD != cwd || current.InnerServer != owner.InnerServer || current.InnerPane != owner.InnerPane {
			return ErrTerminalTargetChanged
		}
		return validate()
	})
}
