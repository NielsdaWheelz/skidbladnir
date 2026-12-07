package sessions

import (
	"context"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/listeners"
)

func (manager *Manager) ShellListeners(ctx context.Context, target TerminalTarget, generation, selection string) (api.TerminalListeners, error) {
	owner, err := manager.rawOwner(ctx, target, generation)
	if err != nil {
		return api.TerminalListeners{}, err
	}
	return listeners.Read(ctx, owner.ShellPID, generation, selection, func() bool {
		now, err := manager.rawOwner(ctx, target, generation)
		return err == nil && now.ShellPID == owner.ShellPID && now.InnerPane == owner.InnerPane && now.InnerServer == owner.InnerServer
	}), nil
}
