package tmux

import (
	"context"
	"fmt"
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
