package tmux

import (
	"context"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// The selected raw shell's anchor is the root of exactly one outer pane.
// A respawn that keeps the pane id changes its launch command or anchor pid.
// Include the actual terminal-own generation in the same queue as kill-session.
func (client Client) CloseOwnedSession(ctx context.Context, server ServerIdentity, id, pane, generation string, anchor int, operation, instance string) (bool, error) {
	slot := closeOption(operation, instance)
	return client.guardOwnedClose(ctx, server, id, pane, generation, anchor, operation, instance, "armed",
		commandText("kill-session", "-t", id)+" ; "+commandText("set-option", "-s", slot, generation))
}

func (client Client) guardOwnedClose(ctx context.Context, server ServerIdentity, id, pane, generation string, anchor int, operation, instance, expected, action string) (bool, error) {
	if !ValidID(id, '$') || !ValidID(pane, '%') || !api.ValidUUID(generation) || anchor <= 0 || !api.ValidUUID(operation) || !api.ValidUUID(instance) {
		return false, ErrTargetChanged
	}
	return client.guarded(ctx, id, server, []string{
		"#{==:#{" + closeOption(operation, instance) + "}," + expected + "}",
		soleSessionPane,
		"#{==:#{pane_id}," + pane + "}",
		"#{==:#{pane_pid}," + strconv.Itoa(anchor) + "}",
		"#{m:*terminal-own*" + generation + "*,#{pane_start_command}}",
		"#{==:#{window_linked},0}",
	}, action)
}

func closeOption(operation, instance string) string {
	return "@skid_close_" + strings.ReplaceAll(operation+instance, "-", "")
}

// A missing option or a different server is inconclusive. An observed positive
// option was written after kill-session in the exact command queue.
func (c Client) ObserveOwnedClose(ctx context.Context, server ServerIdentity, generation, operation, instance string) bool {
	if !api.ValidUUID(operation) || !api.ValidUUID(instance) || !api.ValidUUID(generation) {
		return false
	}
	value, err := c.Output(ctx, "observe-exact-close", "if-shell", "-F", andFormatConditions(serverLifetimeConditions(server)), commandText("display-message", "-p", "#{"+closeOption(operation, instance)+"}"), commandText("display-message", "-p", "-l", identityMismatchMarker))
	return err == nil && value == generation
}

// Arm precedes any interrupt as well as the kill. Revocation and arming are
// opposite transitions from an empty capability in the same tmux server.
func (c Client) ArmOwnedClose(ctx context.Context, server ServerIdentity, id, pane, generation string, anchor int, operation, instance string) (bool, error) {
	return c.guardOwnedClose(ctx, server, id, pane, generation, anchor, operation, instance, "",
		commandText("set-option", "-s", closeOption(operation, instance), "armed"))
}
func (c Client) RevokeUnarmedClose(ctx context.Context, server ServerIdentity, operation, instance string) bool {
	if !api.ValidUUID(operation) || !api.ValidUUID(instance) {
		return false
	}
	slot := closeOption(operation, instance)
	revoke := commandText("if-shell", "-F", "#{==:#{"+slot+"},}", commandText("set-option", "-s", slot, "revoked"))
	result, err := c.Output(ctx, "revoke-unarmed-close", "if-shell", "-F", andFormatConditions(serverLifetimeConditions(server)),
		revoke+" ; "+commandText("display-message", "-p", "#{"+slot+"}"), commandText("display-message", "-p", "-l", identityMismatchMarker))
	return err == nil && result == "revoked"
}
