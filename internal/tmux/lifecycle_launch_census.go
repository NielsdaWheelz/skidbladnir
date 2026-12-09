package tmux

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// UnanchoredRawPane is a physical private pane, not an outer attachment or writer grant.
type UnanchoredRawPane struct {
	Server     ServerIdentity
	Pane       PaneProcess
	Generation string
	OuterPane  string
	TTY        string
}

// ReadRawLaunchCensus checks existing owners and optionally observes private
// shells with no anchor. The caller must establish their process disposition.
func (c Client) ReadRawLaunchCensus(ctx context.Context, owners map[string][]RawOwner, retainUnanchored bool) ([]UnanchoredRawPane, error) {
	raw := c.rawServer()
	server, present, err := raw.InspectServer(ctx)
	if err != nil {
		return nil, err
	}
	known := map[string]RawOwner{}
	for _, rows := range owners {
		for _, o := range rows {
			if prior, exists := known[o.InnerPane]; exists && (prior.shellTarget() != o.shellTarget() ||
				prior.PaneID != o.PaneID || prior.ShellPID != o.ShellPID || prior.OuterPID != o.OuterPID) {
				return nil, WorkspaceSourceChanged
			}
			known[o.InnerPane] = o
		}
	}
	if !present {
		if len(known) > 0 {
			return nil, WorkspaceSourceChanged
		}
		return nil, nil
	}
	fields := inventoryFields("session_id", "pane_id", "pane_pid", "window_id", "window_index", "pane_index", "session_attached",
		"session_name", "session_windows", "window_panes", "pane_dead", "window_linked", "session_grouped", "SKID_RAW_PANE", "SKID_RAW_ANCHOR", "pane_tty")
	list := commandText("list-panes", "-a", "-F", fields)
	observed, transcript, err := raw.batch(ctx, commandText("if-shell", "-F", "#{server_sessions}", list, ""))
	if err != nil {
		return nil, err
	}
	if observed != server.Identity {
		return nil, WorkspaceSourceChanged
	}
	seenPanes, seenSessions := map[string]bool{}, map[string]bool{}
	var unanchored []UnanchoredRawPane
	for len(transcript) != 0 {
		f, rest, err := parseInventoryFields(transcript, 16, "raw_launch_census")
		if err != nil {
			return nil, err
		}
		transcript = rest
		pid, pidErr := strconv.Atoi(f[2])
		window, windowErr := strconv.Atoi(f[4])
		index, indexErr := strconv.Atoi(f[5])
		clients, clientsErr := strconv.Atoi(f[6])
		if !ValidID(f[0], '$') || !ValidID(f[1], '%') || !ValidID(f[3], '@') ||
			pidErr != nil || pid < 0 || windowErr != nil || window < 0 || indexErr != nil || index < 0 || clientsErr != nil || clients < 0 {
			return nil, WorkspaceProtocolInvalid
		}
		if seenPanes[f[1]] {
			return nil, WorkspaceSourceChanged
		}
		seenPanes[f[1]], seenSessions[f[0]] = true, true
		if o, ok := known[f[1]]; ok {
			if o.InnerServer != observed || o.InnerSession != f[0] || o.ShellPID != pid ||
				o.Generation != f[7] || o.PaneID != f[13] || clients == 0 || f[8] != "1" || f[9] != "1" || f[10] != "0" {
				return nil, fmt.Errorf("private tmux pane %s has no exact outer anchor", f[1])
			}
			delete(known, f[1])
			continue
		}
		if !retainUnanchored || observed.Epoch == "" || pid == 0 || clients != 0 || !api.ValidUUID(f[7]) ||
			f[8] != "1" || f[9] != "1" || f[10] != "0" || f[11] != "0" || f[12] != "0" ||
			!ValidID(f[13], '%') || !validRawTTY(f[14]) || !validRawTTY(f[15]) || f[14] == f[15] {
			return nil, fmt.Errorf("private tmux pane %s has no exact outer anchor", f[1])
		}
		unanchored = append(unanchored, UnanchoredRawPane{
			Server: observed, Generation: f[7], OuterPane: f[13], TTY: f[15],
			Pane: PaneProcess{SessionID: f[0], PaneID: f[1], PID: pid, WindowID: f[3], WindowIndex: window, PaneIndex: index},
		})
	}
	if len(known) != 0 || len(seenSessions) != server.SessionCount {
		return nil, WorkspaceSourceChanged
	}
	slices.SortFunc(unanchored, func(a, b UnanchoredRawPane) int { return cmp.Compare(a.Pane.PaneID, b.Pane.PaneID) })
	return unanchored, nil
}

func validRawTTY(path string) bool {
	suffix, ok := strings.CutPrefix(path, "/dev/pts/")
	if !ok {
		suffix, ok = strings.CutPrefix(path, "/dev/ttys")
	}
	return ok && suffix != "" && strings.Trim(suffix, "0123456789") == ""
}

// An outer anchor process can still be starting its private pane. Its PID may
// currently name skid itself; counting that as an ordinary imported shell
// would miss an executor which can create a provider after the census.
func (c Client) CheckPendingRawAnchors(ctx context.Context, expected ServerIdentity, owners map[string][]RawOwner) error {
	list := commandText("list-panes", "-a", "-f", "#{m:* terminal-own *,#{pane_start_command}}", "-F", "#{pane_id}")
	server, data, err := c.batch(ctx, commandText("if-shell", "-F", "#{server_sessions}", list, ""))
	if err != nil {
		return err
	}
	if server != expected {
		return WorkspaceSourceChanged
	}
	known := map[string]bool{}
	for _, rows := range owners {
		for _, o := range rows {
			known[o.PaneID] = true
		}
	}
	for _, p := range strings.Fields(string(data)) {
		if !ValidID(p, '%') || !known[p] {
			return fmt.Errorf("outer terminal anchor %s is not fully born", p)
		}
	}
	return nil
}
