package tmux

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// CleanupRawAnchor is best-effort housekeeping after the private pane's
// proven close. It cannot close a replacement, linked, or shared outer pane.
func (c Client) CleanupRawAnchor(ctx context.Context, outer ServerIdentity, session string, owner RawOwner, key api.OperationKey) (bool, error) {
	if !ValidID(session, '$') || !ValidID(owner.PaneID, '%') || !api.ValidUUID(owner.Generation) || owner.OuterPID <= 0 || !key.Valid() {
		return false, ErrTargetChanged
	}
	if err := c.admitEffectEpoch(ctx, outer, string(key.Incarnation)); err != nil {
		return false, err
	}
	return c.guarded(ctx, session, outer, []string{
		effectEpoch(string(key.Incarnation)), soleSessionPane,
		"#{==:#{pane_id}," + owner.PaneID + "}",
		"#{==:#{pane_pid}," + strconv.Itoa(owner.OuterPID) + "}",
		"#{m:*terminal-own*" + owner.Generation + "*,#{pane_start_command}}",
		"#{==:#{window_linked},0}", "#{==:#{session_grouped},0}",
	}, commandText("kill-session", "-t", session))
}

func closeOption(operation, instance string) string {
	return "@skid_close_" + strings.ReplaceAll(operation+instance, "-", "")
}

// ReadCloseMarker is an observation from the same server lifetime that ran
// the command. A disconnected or replaced server supplies no receipt.
func (c Client) ReadCloseMarker(ctx context.Context, server ServerIdentity, operation, instance string) (string, error) {
	if !api.ValidUUID(operation) || !api.ValidUUID(instance) {
		return "", ErrTargetChanged
	}
	return c.Output(ctx, "observe-exact-close", "if-shell", "-F", andFormatConditions(serverLifetimeConditions(server)), commandText("display-message", "-p", "#{"+closeOption(operation, instance)+"}"), commandText("display-message", "-p", "-l", identityMismatchMarker))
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

// Arm precedes both interrupt and kill. Revocation and arming can only
// transition from an empty marker on the same private server lifetime.
func (c Client) ArmRawClose(ctx context.Context, t RawTerminal, key api.OperationKey, instance string) (bool, error) {
	raw := c.rawServer()
	if err := raw.admitEffectEpoch(ctx, t.InnerServer, string(key.Incarnation)); err != nil {
		return false, err
	}
	slot := closeOption(key.ID, instance)
	return raw.guardRawClose(ctx, t, key, instance, "", commandText("set-option", "-s", slot, "armed"))
}

func (c Client) InterruptRawTerminal(ctx context.Context, t RawTerminal, key api.OperationKey, instance string) (bool, error) {
	slot := closeOption(key.ID, instance)
	action := commandText("send-keys", "-t", t.InnerPane, "C-c") + " ; " + commandText("set-option", "-s", slot, "interrupted")
	return c.rawServer().guardRawClose(ctx, t, key, instance, "armed", action,
		"#{==:#{pane_in_mode},0}", "#{==:#{pane_input_off},0}", "#{==:#{synchronize-panes},0}")
}

func (c Client) CloseRawTerminal(ctx context.Context, t RawTerminal, key api.OperationKey, instance string, interrupted bool) (bool, error) {
	expected := "armed"
	if interrupted {
		expected = "interrupted"
	}
	slot := closeOption(key.ID, instance)
	return c.rawServer().guardRawClose(ctx, t, key, instance, expected,
		commandText("kill-session", "-t", t.InnerSession)+" ; "+commandText("set-option", "-s", slot, t.Generation))
}

func (raw Client) guardRawClose(ctx context.Context, t RawTerminal, key api.OperationKey, instance, expected, action string, guards ...string) (bool, error) {
	if !key.Valid() || !api.ValidUUID(instance) || !api.ValidUUID(t.Generation) || !ValidID(t.PaneID, '%') ||
		!ValidID(t.InnerSession, '$') || !ValidID(t.InnerPane, '%') || t.ShellPID <= 0 || !validRawTTY(t.TTY) || !positivePattern.MatchString(t.serial) {
		return false, ErrTargetChanged
	}
	return raw.guarded(ctx, t.InnerSession, t.InnerServer, append(guards,
		effectEpoch(string(key.Incarnation)), "#{==:#{"+closeOption(key.ID, instance)+"},"+expected+"}",
		soleSessionPane, "#{==:#{pane_id},"+t.InnerPane+"}", "#{==:#{pane_pid},"+strconv.Itoa(t.ShellPID)+"}",
		"#{==:#{pane_spawn_serial},"+t.serial+"}", "#{==:#{session_name},"+t.Generation+"}",
		"#{==:#{SKID_RAW_PANE},"+t.PaneID+"}", "#{==:#{pane_tty},"+formatLiteral(t.TTY)+"}",
		"#{==:#{window_linked},0}", "#{==:#{session_grouped},0}", "#{==:#{pane_dead},0}",
	), action)
}

func (c Client) ObserveRawClose(ctx context.Context, server ServerIdentity, operation, instance string) (string, error) {
	return c.rawServer().ReadCloseMarker(ctx, server, operation, instance)
}

func (c Client) RevokeUnarmedRawClose(ctx context.Context, server ServerIdentity, operation, instance string) bool {
	return c.rawServer().RevokeUnarmedClose(ctx, server, operation, instance)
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
	spawn, err := c.paneSpawn(ctx, pane)
	if err != nil {
		return ImportedCloseTarget{}, err
	}
	if spawn.serial == "" {
		return ImportedCloseTarget{}, ErrAttachmentCapabilityMissing
	}
	conditions := []string{
		"#{==:#{pane_spawn_serial}," + spawn.serial + "}",
		"#{==:#{pane_id}," + pane.PaneID + "}", "#{==:#{pane_pid}," + strconv.Itoa(pane.ProcessID) + "}",
		soleSessionPane, "#{==:#{window_linked},0}", "#{==:#{session_grouped},0}", "#{==:#{pane_dead},0}",
	}
	if interrupt {
		conditions = append(conditions, "#{==:#{pane_in_mode},0}", "#{==:#{pane_input_off},0}", "#{==:#{synchronize-panes},0}")
	}
	return ImportedCloseTarget{pane, conditions, interrupt}, nil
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
