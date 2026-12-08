package tmux

import (
	"context"
	"fmt"
	"strings"
)

// The outer workspace cannot vouch for an inner shell whose permanent anchor
// has disappeared. It can still own a provider even when nobody can attach.
func (c Client) CheckRawLaunchCensus(ctx context.Context, owners map[string][]RawOwner) error {
	raw := c.rawServer()
	server, present, err := raw.InspectServer(ctx)
	if err != nil {
		return err
	}
	known := map[string]RawOwner{}
	for _, rows := range owners {
		for _, o := range rows {
			known[o.InnerPane] = o
		}
	}
	if !present {
		if len(known) > 0 {
			return WorkspaceSourceChanged
		}
		return nil
	}
	panes, _, err := raw.readOuterPaneProcesses(ctx, server.Identity, "", "")
	if err != nil {
		return err
	}
	for _, p := range panes {
		o, ok := known[p.PaneID]
		if !ok || o.InnerServer != server.Identity || o.InnerSession != p.SessionID || o.ShellPID != p.PID {
			return fmt.Errorf("private tmux pane %s has no exact outer anchor", p.PaneID)
		}
		delete(known, p.PaneID)
	}
	if len(known) != 0 {
		return WorkspaceSourceChanged
	}
	return nil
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
