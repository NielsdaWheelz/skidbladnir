package sessions

import (
	"context"
	"errors"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// Joined to a server-bracketed tmux census by its caller.
func observeRecoverySource(server tmux.ServerIdentity) (RecoverySource, error) {
	pid, err := strconv.Atoi(server.PID)
	if err != nil {
		return RecoverySource{}, err
	}
	ob, err := process.Observe(process.PID(pid))
	if err != nil {
		return RecoverySource{}, err
	}
	boot, err := process.BootIdentity()
	if err != nil {
		return RecoverySource{}, err
	}
	source := RecoverySource{Server: server, BootID: boot, ProcessStartIdentity: string(ob.StartIdentity)}
	if !source.Valid() {
		return RecoverySource{}, tmux.WorkspaceProtocolInvalid
	}
	return source, nil
}

type RecoveryPanePresence string

const (
	RecoverySourceLost      RecoveryPanePresence = "source_lost"
	RecoveryPanePresent     RecoveryPanePresence = "pane_present"
	RecoveryPaneAbsent      RecoveryPanePresence = "pane_absent"
	RecoveryPresenceUnknown RecoveryPanePresence = "unverified"
)

// An absent pane on its still-running source is distinct from server loss.
// Only the caller's recorded removal/close evidence establishes deliberate exit.
func (m *Manager) RecoveryPanePresence(ctx context.Context, source RecoverySource, pane string) (RecoveryPanePresence, error) {
	if !source.Valid() || !tmux.ValidID(pane, '%') {
		return RecoveryPresenceUnknown, tmux.WorkspaceProtocolInvalid
	}
	gone, failure := sourceGone(source)
	if failure != nil {
		return RecoveryPresenceUnknown, errors.New(failure.operation)
	}
	if gone {
		return RecoverySourceLost, nil
	}
	exists, err := m.tmux.PaneExists(ctx, source.Server, pane)
	if err != nil {
		return RecoveryPresenceUnknown, err
	}
	if exists {
		return RecoveryPanePresent, nil
	}
	return RecoveryPaneAbsent, nil
}
