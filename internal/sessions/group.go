package sessions

import (
	"context"
	"errors"

	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// ErrGroupDispatchUnknown means the assignment may have executed. Never replay it.
var ErrGroupDispatchUnknown = errors.New("group assignment completion is unknown")

func (manager *Manager) SetGroup(ctx context.Context, input SetGroupInput) error {
	if err := manager.acquire(ctx); err != nil {
		return err
	}
	var confirmed tmuxclient.ServerIdentity
	defer manager.finishMutation(ctx, &confirmed)

	server, err := parseLifetime(input.TmuxID, input.IdentityToken)
	if err != nil {
		return err
	}
	if err := manager.requireManagedLifetime(ctx, server); err != nil {
		return err
	}
	assigned, err := manager.tmux.SetSessionGroupIfIdentity(ctx, input.TmuxID, input.Group, server)
	if err != nil {
		return ErrGroupDispatchUnknown
	}
	if !assigned {
		return manager.refused(ctx, input.TmuxID)
	}
	confirmed = server
	return nil
}
