package sessions

import (
	"context"
	"errors"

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
	server, err := parseLifetime(input.TmuxID, input.IdentityToken)
	if err != nil {
		return nil, err
	}
	if err := manager.requireManagedLifetime(startupCtx, server); err != nil {
		return nil, err
	}
	owners, err := manager.tmux.ReadRawPanes(startupCtx, server)
	if err != nil {
		return nil, err
	}
	var selected *tmuxclient.RawOwner
	for _, owner := range owners[input.TmuxID] {
		if owner.PaneID == input.PaneID && owner.Generation == input.Generation {
			selected = &owner
			break
		}
	}
	if selected == nil {
		return nil, ErrTerminalTargetChanged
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
