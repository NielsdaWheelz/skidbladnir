package tmux

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// The selected raw shell's anchor is the root of exactly one outer pane.
// A respawn that keeps the pane id changes its launch command or anchor pid.
// Include the actual terminal-own generation in the same queue as kill-session.
func (client Client) CloseOwnedSession(ctx context.Context, server ServerIdentity, id, pane, generation string, anchor int, key api.OperationKey, instance string) (bool, error) {
	slot := closeOption(key.ID, instance)
	return client.guardOwnedClose(ctx, server, id, pane, generation, anchor, key, instance, "armed",
		commandText("kill-session", "-t", id)+" ; "+commandText("set-option", "-s", slot, generation))
}

func (client Client) guardOwnedClose(ctx context.Context, server ServerIdentity, id, pane, generation string, anchor int, key api.OperationKey, instance, expected, action string) (bool, error) {
	if !ValidID(id, '$') || !ValidID(pane, '%') || !api.ValidUUID(generation) || anchor <= 0 || !key.Valid() || !api.ValidUUID(instance) {
		return false, ErrTargetChanged
	}
	return client.guarded(ctx, id, server, []string{
		effectEpoch(string(key.Incarnation)),
		"#{==:#{" + closeOption(key.ID, instance) + "}," + expected + "}",
		soleSessionPane,
		"#{==:#{pane_id}," + pane + "}",
		"#{==:#{pane_pid}," + strconv.Itoa(anchor) + "}",
		"#{m:*terminal-own*" + generation + "*,#{pane_start_command}}",
		"#{==:#{window_linked},0}", "#{==:#{session_grouped},0}",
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
	value, err := c.ReadCloseMarker(ctx, server, operation, instance)
	return err == nil && value == generation
}

// ReadCloseMarker is an observation from the same server lifetime that ran
// the command. A disconnected or replaced server supplies no receipt.
func (c Client) ReadCloseMarker(ctx context.Context, server ServerIdentity, operation, instance string) (string, error) {
	if !api.ValidUUID(operation) || !api.ValidUUID(instance) {
		return "", ErrTargetChanged
	}
	return c.Output(ctx, "observe-exact-close", "if-shell", "-F", andFormatConditions(serverLifetimeConditions(server)), commandText("display-message", "-p", "#{"+closeOption(operation, instance)+"}"), commandText("display-message", "-p", "-l", identityMismatchMarker))
}

// Arm precedes any interrupt as well as the kill. Revocation and arming are
// opposite transitions from an empty capability in the same tmux server.
func (c Client) ArmOwnedClose(ctx context.Context, server ServerIdentity, id, pane, generation string, anchor int, key api.OperationKey, instance string) (bool, error) {
	if err := c.admitEffectEpoch(ctx, server, string(key.Incarnation)); err != nil {
		return false, err
	}
	return c.guardOwnedClose(ctx, server, id, pane, generation, anchor, key, instance, "",
		commandText("set-option", "-s", closeOption(key.ID, instance), "armed"))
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

// Resolve an already selected foreign shell without changing it. The kernel
// knows its birth and tmux knows its respawns. paneSpawn ties those witnesses
// together. The final queue compares the serial even if the pid is reused.
type ImportedCloseTarget struct {
	pane       PaneTarget
	conditions []string
	interrupt  bool
}

func (c Client) ResolveImportedClose(ctx context.Context, pane PaneTarget, interrupt bool) (ImportedCloseTarget, error) {
	if pane.Root == "" || pane.ProcessID < 1 || !ValidID(pane.PaneID, '%') || !ValidID(pane.SessionID, '$') {
		return ImportedCloseTarget{}, ErrTargetChanged
	}
	_, serial, err := c.paneSpawn(ctx, pane)
	if err != nil {
		return ImportedCloseTarget{}, err
	}
	if serial == "" {
		return ImportedCloseTarget{}, ErrAttachmentCapabilityMissing
	}
	conditions := []string{
		"#{==:#{version}," + PinnedVersion + "}", "#{==:#{pane_spawn_serial}," + serial + "}",
		"#{==:#{pane_id}," + pane.PaneID + "}", "#{==:#{pane_pid}," + strconv.Itoa(pane.ProcessID) + "}",
		soleSessionPane, "#{==:#{window_linked},0}", "#{==:#{session_grouped},0}", "#{==:#{pane_dead},0}",
	}
	if interrupt {
		conditions = append(conditions, "#{==:#{pane_in_mode},0}", "#{==:#{pane_input_off},0}", "#{==:#{synchronize-panes},0}")
	}
	return ImportedCloseTarget{pane, conditions, interrupt}, nil
}

func (c Client) CheckImportedClose(ctx context.Context, t ImportedCloseTarget) bool {
	guard := andFormatConditions(append(sessionLifetimeConditions(t.pane.SessionID, t.pane.Server), t.conditions...))
	value, err := c.Output(ctx, "check-imported-close", "if-shell", "-F", "-t", t.pane.SessionID, guard, commandText("display-message", "-p", "-l", "1"), commandText("display-message", "-p", "-l", "0"))
	return err == nil && value == "1"
}

// Recheck the serial immediately before each effect. tmux's after-set-option
// and after-send-keys hooks may respawn a pane between steps of one command list.
func (c Client) CloseImportedSession(ctx context.Context, t ImportedCloseTarget, key api.OperationKey, instance string) (interrupt, terminal string) {
	if !key.Valid() || !api.ValidUUID(instance) || len(t.conditions) == 0 {
		return "", "not_sent"
	}
	if err := c.admitEffectEpoch(ctx, t.pane.Server, string(key.Incarnation)); err != nil {
		return "", "not_sent"
	}
	t.conditions = append(t.conditions, effectEpoch(string(key.Incarnation)))
	slot := closeOption(key.ID, instance)
	step := func(expected, action string) (bool, error) {
		return c.guarded(ctx, t.pane.SessionID, t.pane.Server, append(t.conditions, "#{==:#{"+slot+"},"+expected+"}"), action)
	}
	// Claim before any effect. A failed claim never sent input or killed a
	// session, even if the marker itself was written and its reply was lost.
	if ok, err := step("", commandText("set-option", "-s", slot, "armed")); !ok || err != nil {
		return "", "not_sent"
	}
	expected := "armed"
	if t.interrupt {
		ok, err := step("armed", commandText("send-keys", "-t", t.pane.PaneID, "C-c")+" ; "+commandText("set-option", "-s", slot, "interrupted"))
		if errors.Is(err, ErrDispatchUnknown) {
			return "unknown", "not_sent"
		}
		if !ok || err != nil {
			return "not_sent", "not_sent"
		}
		interrupt, expected = "written", "interrupted"
	}
	closed, err := step(expected, commandText("kill-session", "-t", t.pane.SessionID)+" ; "+commandText("set-option", "-s", slot, "closed"))
	switch {
	case errors.Is(err, ErrDispatchUnknown):
		return interrupt, "unknown"
	case !closed || err != nil:
		return interrupt, "not_sent"
	default:
		return interrupt, "closed"
	}
}
