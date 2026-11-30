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

// OpenTerminal attaches to the token's lifetime; the attachment's own tmux queue
// enforces it, and one read classifies a refusal or failure whose session is
// gone.
func (manager *Manager) OpenTerminal(lifetimeCtx, startupCtx context.Context, input OpenTerminalInput) (*tmuxclient.Attachment, error) {
	server, err := parseLifetime(input.TmuxID, input.IdentityToken)
	if err != nil {
		return nil, err
	}
	if err := manager.requireManagedLifetime(startupCtx, server); err != nil {
		return nil, err
	}
	runtime, err := manager.tmux.StartAttachment(lifetimeCtx, startupCtx, tmuxclient.AttachmentSpec{
		SourceID: input.TmuxID,
		Columns:  input.Columns, Rows: input.Rows, Server: server,
	})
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
