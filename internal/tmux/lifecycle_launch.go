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

// FenceLaunches installs the restored incarnation on the surviving effect
// owner. Its queue orders this write against every held launch command.
func (client Client) FenceLaunches(ctx context.Context, server ServerIdentity, incarnation string) error {
	if server.Epoch == "" || !api.ValidUUID(incarnation) {
		return WorkspaceProtocolInvalid
	}
	action := commandText("set-option", "-s", launchEpochOption, incarnation) + " ; " +
		commandText("display-message", "-p", "#{"+launchEpochOption+"}")
	output, err := client.Output(ctx, "fence-launches", "if-shell", "-F", andFormatConditions(serverLifetimeConditions(server)),
		action, commandText("display-message", "-p", "-l", identityMismatchMarker))
	if err == nil && output != incarnation {
		err = WorkspaceSourceChanged
	}
	return err
}

// PinLaunchSource joins the sampled process birth to the tmux pane generation.
func (client Client) PinLaunchSource(ctx context.Context, target PaneTarget) (LaunchSource, error) {
	window, serial, err := client.paneSpawn(ctx, target)
	if err != nil {
		return LaunchSource{}, err
	}
	if serial == "" {
		return LaunchSource{}, ErrAttachmentCapabilityMissing
	}
	return LaunchSource{target: target, window: window, serial: serial}, nil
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
	epoch := "#{" + launchEpochOption + "}"
	conditions = append(conditions, "#{||:#{==:"+epoch+",},#{==:"+epoch+","+incarnation+"}}", "#{==:#{"+slot+"},}")
	commands := append([]string{"-s", launchEpochOption, incarnation, ";", "set-option", "-s", slot, "consumed", ";", "new-session"}, args...)
	commands = append(commands, ";", "set-option", "-sF", "-t", "="+name+":", slot, "#{session_id}|#{pane_id}")
	return client.create(ctx, directory, target, andFormatConditions(conditions), "set-option", commands)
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
