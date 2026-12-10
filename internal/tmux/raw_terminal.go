package tmux

import (
	"context"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/workload"
)

// DisableLegacyRawDetachHook retires the exact embedded old hook on an
// already running private server. New servers never install it.
func (c Client) DisableLegacyRawDetachHook(ctx context.Context) error {
	const index = "client-detached[0]"
	const legacy = `if-shell -F "#{==:#{hook_client},#{SKID_RAW_ANCHOR}}" { kill-session }`
	raw := c.rawServer()
	server, data, err := raw.batch(ctx, commandText("show-hooks", "-g", "-F", "#{option_value}", index))
	if err != nil || strings.TrimSuffix(string(data), "\n") != legacy {
		return err
	}
	if server.Epoch == "" {
		return WorkspaceSourceChanged
	}
	condition := andFormatConditions(append(serverLifetimeConditions(server), "#{==:#{"+index+"},"+formatLiteral(legacy)+"}"))
	remove := commandText("set-hook", "-gu", index) + " ; " + commandText("display-message", "-p", "-l", appliedMarker)
	result, err := raw.Output(ctx, "retire-legacy-raw-detach-hook", "if-shell", "-F", condition, remove, commandText("display-message", "-p", "-l", identityMismatchMarker))
	if err == nil && result != appliedMarker {
		return WorkspaceSourceChanged
	}
	return err
}

// RawTerminal observes the private pane, independently of any workspace
// client. The embedded RawOwner does not assert an outer anchor PID.
type RawTerminal struct {
	RawOwner
	TTY string
}

func (t RawTerminal) SameBinding(other RawTerminal) bool {
	return t.shellTarget() == other.shellTarget() && t.PaneID == other.PaneID && t.TTY == other.TTY
}

func (c Client) ListRawTerminals(ctx context.Context) ([]RawTerminal, error) {
	return c.readRawTerminals(ctx, "")
}

// ResolveRawTerminal returns nil only when the generation is absent from the
// private namespace. It does not assert a provider exited or a close occurred.
func (c Client) ResolveRawTerminal(ctx context.Context, outerPane, generation string) (*RawTerminal, error) {
	if !ValidID(outerPane, '%') || !api.ValidUUID(generation) {
		return nil, ErrTargetChanged
	}
	rows, err := c.readRawTerminals(ctx, generation)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	if rows[0].PaneID != outerPane {
		return nil, ErrTargetChanged
	}
	return &rows[0], nil
}

func (c Client) readRawTerminals(ctx context.Context, generation string) ([]RawTerminal, error) {
	fields := inventoryFields("session_id", "session_name", "pane_id", "pane_pid", "pane_tty", "pane_spawn_serial", "SKID_RAW_PANE", "SKID_RAW_ANCHOR",
		"session_windows", "window_panes", "pane_dead", "window_linked", "session_grouped", "pane_current_path", "pane_current_command", "pane_title", "SKID_RAW_WORKLOAD")
	args := []string{"-a", "-F", fields}
	if generation != "" {
		args = append(args, "-f", "#{==:#{session_name},"+generation+"}")
	}
	server, data, err := c.rawServer().batch(ctx, commandText("if-shell", "-F", "#{server_sessions}", commandText("list-panes", args...), ""))
	if err != nil || len(data) == 0 {
		return nil, err
	}
	var rows []RawTerminal
	seen := map[string]bool{}
	for len(data) != 0 {
		f, next, err := parseInventoryFields(data, 17, "raw_terminal")
		if err != nil {
			return nil, err
		}
		data = next
		pid, pidErr := strconv.Atoi(f[3])
		if server.Epoch == "" || !ValidID(f[0], '$') || !api.ValidUUID(f[1]) || generation != "" && f[1] != generation || seen[f[1]] ||
			!ValidID(f[2], '%') || pidErr != nil || pid <= 0 || !validRawTTY(f[4]) || !positivePattern.MatchString(f[5]) || !ValidID(f[6], '%') || !validRawTTY(f[7]) || f[4] == f[7] ||
			f[8] != "1" || f[9] != "1" || f[10] != "0" || f[11] != "0" || f[12] != "0" {
			return nil, WorkspaceProtocolInvalid
		}
		seen[f[1]] = true
		rows = append(rows, RawTerminal{TTY: f[4], RawOwner: RawOwner{
			RawPane:  api.RawPane{Generation: f[1], PaneID: f[6], CWD: f[13], Command: f[14]},
			ShellPID: pid, InnerServer: server, InnerSession: f[0], InnerPane: f[2], serial: f[5], Title: f[15], AutomaticWorkload: f[16] == workload.Shell.Unit(f[1]),
		}})
	}
	return rows, nil
}
