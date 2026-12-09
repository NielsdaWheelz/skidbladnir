package tmux

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type LaunchSource struct {
	target PaneTarget
	window string
	serial string
}

const launchEpochOption = "@skid_lifecycle_incarnation"

// The exclusive offline restore owner rotates this surviving server. A queued
// compare-and-set from an earlier read cannot undo a later barrier.
func (client Client) FenceLaunches(ctx context.Context, server ServerIdentity, incarnation string) error {
	if server.Epoch == "" || !api.ValidUUID(incarnation) {
		return WorkspaceProtocolInvalid
	}
	previous, err := client.Output(ctx, "read-effect-incarnation", "if-shell", "-F", andFormatConditions(serverLifetimeConditions(server)), commandText("display-message", "-p", "#{"+launchEpochOption+"}"), commandText("display-message", "-p", "-l", identityMismatchMarker))
	if err != nil {
		return err
	}
	if previous != "" && !api.ValidUUID(previous) {
		return WorkspaceSourceChanged
	}
	return client.swapEffectEpoch(ctx, server, previous, incarnation)
}

func effectEpoch(incarnation string) string {
	return "#{==:#{" + launchEpochOption + "}," + formatLiteral(incarnation) + "}"
}

func (client Client) swapEffectEpoch(ctx context.Context, server ServerIdentity, previous, next string) error {
	if server.Epoch == "" || !api.ValidUUID(next) || previous != "" && !api.ValidUUID(previous) {
		return WorkspaceProtocolInvalid
	}
	condition := andFormatConditions(append(serverLifetimeConditions(server), effectEpoch(previous)))
	action := commandText("set-option", "-s", launchEpochOption, next) + " ; " + commandText("display-message", "-p", "#{"+launchEpochOption+"}")
	output, err := client.Output(ctx, "fence-terminal-effects", "if-shell", "-F", condition, action, commandText("display-message", "-p", "-l", identityMismatchMarker))
	if err == nil && output != next {
		return WorkspaceSourceChanged
	}
	return err
}

// Adopt an untagged server under first use. This write can never replace an
// established epoch. Each effect separately requires exact equality in tmux.
func (client Client) admitEffectEpoch(ctx context.Context, server ServerIdentity, incarnation string) error {
	if server.Epoch == "" || !api.ValidUUID(incarnation) {
		return ErrTargetChanged
	}
	condition := andFormatConditions(append(serverLifetimeConditions(server), "#{||:"+effectEpoch("")+","+effectEpoch(incarnation)+"}"))
	action := commandText("set-option", "-soq", launchEpochOption, incarnation) + " ; " + commandText("display-message", "-p", "#{"+launchEpochOption+"}")
	got, err := client.Output(ctx, "admit-terminal-effect", "if-shell", "-F", condition, action, commandText("display-message", "-p", "-l", identityMismatchMarker))
	if err == nil && got != incarnation {
		return ErrTargetChanged
	}
	return err
}

func (client Client) FenceRawEffects(ctx context.Context, incarnation string) error {
	raw := client.rawServer()
	server, present, err := raw.InspectServer(ctx)
	if err != nil || !present {
		return err
	}
	return raw.FenceLaunches(ctx, server.Identity, incarnation)
}

// PinLaunchSource joins the sampled process birth to the tmux pane generation.
func (client Client) PinLaunchSource(ctx context.Context, target PaneTarget) (LaunchSource, error) {
	spawn, err := client.paneSpawn(ctx, target)
	if err != nil {
		return LaunchSource{}, err
	}
	if spawn.serial == "" {
		return LaunchSource{}, ErrAttachmentCapabilityMissing
	}
	return LaunchSource{target: target, window: spawn.window, serial: spawn.serial}, nil
}

// This server option survives the pane and the requesting client. Its lifetime
// is exactly the stamped tmux server. No observation on a successor is proof.
func launchOption(server ServerIdentity, generation string) (string, error) {
	if _, err := ParseServerIdentity(server.Epoch, server.PID, server.StartTime); err != nil || server.Epoch == "" || !api.ValidUUID(generation) {
		return "", WorkspaceProtocolInvalid
	}
	return "@skid_birth_" + strings.ReplaceAll(generation, "-", ""), nil
}

// CreateLaunchSession consumes the permit before even a failing new-session.
// A lost client reply is recoverable through the session/pane witness written
// in the same queue. A consumed permit without a witness stays uncertain.
func (client Client) CreateLaunchSession(ctx context.Context, directory, parent string, source *LaunchSource, server ServerIdentity, incarnation, generation, name string, args []string) (string, bool, error) {
	slot, err := launchOption(server, generation)
	if err != nil {
		return "", false, err
	}
	if !api.ValidUUID(incarnation) {
		return "", false, WorkspaceProtocolInvalid
	}
	conditions := serverLifetimeConditions(server)
	target := parent
	if parent != "" {
		conditions = append(conditions, sessionIDCondition(parent))
	}
	if source != nil {
		pane := source.target
		target = pane.SessionID + ":" + source.window + "." + pane.PaneID
		conditions = append(conditions, sessionIDCondition(pane.SessionID),
			"#{==:#{pane_id},"+pane.PaneID+"}",
			"#{==:#{pane_pid},"+strconv.Itoa(pane.ProcessID)+"}",
			"#{==:#{pane_dead},0}",
			"#{==:#{pane_spawn_serial},"+source.serial+"}")
	}
	birth := commandList("new-session", args) + " ; " + commandText("set-option", "-sF", "-t", "="+name+":", slot, "#{session_id}|#{pane_id}")
	return client.consumeLaunch(ctx, directory, target, conditions, incarnation, slot, birth)
}

// LaunchInRecoveryPane starts a new terminal only in the exact reserved empty
// pane. Native respawn without -k also refuses any live replacement.
func (client Client) LaunchInRecoveryPane(ctx context.Context, directory, incarnation, generation string, d RecoveryDestination, terminal []string) (string, bool, error) {
	if !d.Valid() || !api.ValidUUID(incarnation) {
		return "", false, WorkspaceProtocolInvalid
	}
	slot, err := launchOption(d.Server, generation)
	if err != nil {
		return "", false, err
	}
	target := d.target()
	args := append([]string{"-t", target, "-c", formatLiteral(directory)}, terminal...)
	birth := commandList("respawn-pane", args) + " ; " +
		commandText("set-option", "-sF", "-t", target, slot, "#{session_id}|#{pane_id}") + " ; " +
		commandText("display-message", "-p", "-t", target, "#{session_id}") + " ; " +
		commandText("display-message", "-p", "-t", target, "#{"+ServerEpochOption+"}|#{pid}|#{start_time}|#{session_id}|#{pane_id}")
	return client.consumeLaunch(ctx, directory, target, d.conditions(d.Nonce), incarnation, slot, birth)
}

func (client Client) consumeLaunch(ctx context.Context, directory, target string, conditions []string, incarnation, slot, birth string) (string, bool, error) {
	before := andFormatConditions(append(conditions, "#{||:"+effectEpoch("")+","+effectEpoch(incarnation)+"}", "#{==:#{"+slot+"},}"))
	after := andFormatConditions(append(conditions, effectEpoch(incarnation), "#{==:#{"+slot+"},consumed}"))
	// The consumed marker may run an after-set-option hook. Check the same
	// server, source, incarnation and permit again at the actual new-session.
	claim := []string{"-soq", launchEpochOption, incarnation, ";", "set-option", "-s", slot, "consumed", ";", "if-shell", "-F"}
	if target != "" {
		claim = append(claim, "-t", target)
	}
	claim = append(claim, after, birth, commandText("display-message", "-p", "-l", identityMismatchMarker))
	return client.create(ctx, directory, target, before, "set-option", claim)
}

// RevokeLaunch returns true only if this exact server has sealed an unused
// permit. Repeating a successful revoke is safe. A consumed permit stays so.
func (client Client) RevokeLaunch(ctx context.Context, server ServerIdentity, generation string) (bool, error) {
	slot, err := launchOption(server, generation)
	if err != nil {
		return false, err
	}
	action := commandText("if-shell", "-F", "#{==:#{"+slot+"},}", commandText("set-option", "-s", slot, "revoked"))
	output, err := client.Output(ctx, "revoke-launch", "if-shell", "-F", andFormatConditions(serverLifetimeConditions(server)),
		action+" ; "+commandText("display-message", "-p", "#{"+slot+"}"), commandText("display-message", "-p", "-l", identityMismatchMarker))
	switch {
	case err != nil:
		return false, err
	case output == identityMismatchMarker:
		return false, WorkspaceSourceChanged
	case output == "revoked":
		return true, nil
	case output == "consumed":
		return false, nil
	default:
		_, _, err = parseBirthWitness(output)
		return false, err
	}
}

func parseBirthWitness(value string) (string, string, error) {
	id, pane, ok := strings.Cut(value, "|")
	if !ok || !ValidID(id, '$') || !ValidID(pane, '%') {
		return "", "", WorkspaceProtocolInvalid
	}
	return id, pane, nil
}

var ErrLaunchUnwitnessed = errors.New("terminal launch has no birth witness")

// ObserveLaunch returns the recorded birth even if its pane has since closed.
// A live visit still requires ReadRawPane with the original generation.
func (client Client) ObserveLaunch(ctx context.Context, server ServerIdentity, generation string) (string, string, error) {
	slot, err := launchOption(server, generation)
	if err != nil {
		return "", "", err
	}
	output, err := client.Output(ctx, "observe-launch", "if-shell", "-F", andFormatConditions(serverLifetimeConditions(server)),
		commandText("display-message", "-p", "#{"+slot+"}"), commandText("display-message", "-p", "-l", identityMismatchMarker))
	if err != nil {
		return "", "", err
	}
	switch output {
	case identityMismatchMarker:
		return "", "", WorkspaceSourceChanged
	case "", "consumed", "revoked":
		return "", "", ErrLaunchUnwitnessed
	default:
		return parseBirthWitness(output)
	}
}
