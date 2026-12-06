package sessions

import (
	"context"
	"errors"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"

	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// The attachment sentinels are tmux's own; consumers keep these names.
var (
	ErrTerminalCleanupFailed            = tmuxclient.ErrAttachmentCleanupFailed
	ErrTerminalConfigurationUnsupported = tmuxclient.ErrAttachmentConfigurationUnsupported
)

// OpenTerminal attaches while the admitted pane is current in the token's
// lifetime. The tmux startup queue checks both before attaching.
func (manager *Manager) OpenTerminal(lifetimeCtx, startupCtx context.Context, input OpenTerminalInput) (*tmuxclient.Attachment, error) {
	if input.Generation == "" {
		current, err := manager.ResolveTerminal(startupCtx, input.TerminalTarget)
		if err != nil {
			return nil, err
		}
		if current.Open().Kind != "direct" || current.directStart != input.Root {
			return nil, ErrTerminalTargetChanged
		}
		pane := input.paneTarget()
		pane.ProcessID = current.directPID
		return manager.tmux.AttachDirect(lifetimeCtx, startupCtx, pane, input.Columns, input.Rows)
	}
	selected, err := manager.rawOwner(startupCtx, input.TerminalTarget, input.Generation)
	if err != nil {
		return nil, err
	}
	runtime, err := manager.tmux.AttachRawPane(lifetimeCtx, startupCtx, input.paneTarget(), *selected, input.Columns, input.Rows)
	if err != nil {
		// err itself carries the configuration and cleanup sentinels; a
		// replacement classification carries cleanup forward.
		var classified error
		switch {
		case errors.Is(err, tmuxclient.ErrAttachmentIdentityMismatch):
			classified = manager.refused(startupCtx, input.TmuxID)
		case errors.Is(err, ErrTerminalConfigurationUnsupported):
			return nil, err
		default:
			var sessionErr *Error
			_, _, resolveErr := manager.resolve(startupCtx, input.TmuxID, input.IdentityToken)
			if !errors.As(resolveErr, &sessionErr) || sessionErr.Code != ErrorSessionNotFound {
				return nil, err
			}
			classified = resolveErr
		}
		if errors.Is(err, ErrTerminalCleanupFailed) {
			classified = errors.Join(classified, ErrTerminalCleanupFailed)
		}
		return nil, classified
	}
	return runtime, nil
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
