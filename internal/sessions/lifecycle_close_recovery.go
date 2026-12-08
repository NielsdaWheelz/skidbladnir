package sessions

import (
	"context"
	"errors"
	"fmt"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// Install this authority before StartRecovery. The instance registered after
// recovering an old terminal has a new lifetime even when its display is reused.
type LifecycleWorkspaceRecovery interface {
	BeginWorkspaceRestore(context.Context, string, map[string][]string) (map[string]api.InstanceID, error)
	CancelWorkspaceRestore(context.Context, string) error
	FinishWorkspaceRestore(context.Context, string, map[string]api.SessionBinding) error
	PrepareWorkspaceCommit(context.Context, string, map[string]api.SessionBinding, []byte) error
	PendingWorkspaceCommit(context.Context) (string, map[string]api.SessionBinding, []byte, error)
}

func (m *Manager) SetLifecycleRecovery(authority LifecycleWorkspaceRecovery) {
	m.recovery.lifecycle = authority
}

// The checkpoint owns one physical window and pane even when several sessions
// link to it. SQLite owns the exact registered session that names each pane.
func workspacePaneSources(c *checkpoint) map[string][]string {
	windows := map[string][]tmux.WorkspacePane{}
	for _, w := range c.Windows {
		windows[w.Key] = w.Panes
	}
	sources := map[string][]string{}
	for _, s := range c.Sessions {
		token := c.Source.Server.SessionToken(s.Key)
		for _, l := range s.Links {
			for _, p := range windows[l.WindowKey] {
				sources[p.Key] = append(sources[p.Key], token)
			}
		}
	}
	return sources
}

func filterLifecycleCheckpoint(source *checkpoint, live map[string]api.InstanceID) (*checkpoint, error) {
	plan := *source
	plan.Sessions = nil
	plan.Windows = nil
	plan.Agents = map[string]checkpointAgent{}
	byPane := map[string]api.InstanceID{}
	for k, id := range live {
		_, pane, ok := strings.Cut(k, "/")
		if !ok {
			return nil, errors.New("missing checkpoint pane identity")
		}
		if _, dup := byPane[pane]; dup {
			return nil, fmt.Errorf("multiple registrations for pane %s", pane)
		}
		byPane[pane] = id
	}
	windows := map[string]bool{}
	for _, w := range source.Windows {
		active := 0
		for _, p := range w.Panes {
			id, ok := byPane[p.Key]
			if !ok {
				return nil, fmt.Errorf("checkpoint pane %s not adjudicated", p.Key)
			}
			if id != "" {
				active++
				if _, agent := source.Agents[p.Key]; agent {
					return nil, fmt.Errorf("checkpoint pane %s needs provider custody", p.Key)
				}
			}
		}
		if active == 0 {
			continue
		}
		if active != len(w.Panes) {
			return nil, fmt.Errorf("window %s contains both live and ended panes; its saved layout cannot be replayed", w.Key)
		}
		windows[w.Key] = true
		plan.Windows = append(plan.Windows, w)
	}
	for _, s := range source.Sessions {
		links := make([]tmux.WorkspaceLink, 0, len(s.Links))
		active := false
		for _, l := range s.Links {
			if windows[l.WindowKey] {
				links = append(links, l)
				active = active || l.Index == s.ActiveWindowIndex
			}
		}
		if len(links) == 0 {
			continue
		}
		if s.Family != "" {
			return nil, fmt.Errorf("checkpoint session %s requires family reconciliation", s.Key)
		}
		if !active {
			s.ActiveWindowIndex = links[0].Index
		}
		s.Links = links
		plan.Sessions = append(plan.Sessions, s)
	}
	return &plan, nil
}

func (m *Manager) workspaceBindings(ctx context.Context, dest tmux.ServerIdentity) (map[string]api.SessionBinding, error) {
	owners, e := m.tmux.ReadRawPanes(ctx, dest)
	if e != nil {
		return nil, e
	}
	panes, e := m.tmux.ReadPaneProcesses(ctx, dest)
	if e != nil {
		return nil, e
	}
	bindings := map[string]api.SessionBinding{}
	for _, p := range panes {
		token := dest.SessionToken(p.SessionID)
		t := api.Target{TmuxID: p.SessionID, IdentityToken: token, PaneID: p.PaneID}
		key := token + "/" + p.PaneID
		for _, o := range owners[p.SessionID] {
			if o.PaneID == p.PaneID && o.ShellPID == p.PID {
				bindings[key] = api.NewOwnedBinding(t, o.Generation)
				break
			}
		}
		if bindings[key] != nil {
			continue
		}
		root, e := process.Observe(process.PID(p.PID))
		if e != nil {
			return nil, e
		}
		if root.ExecutableBase() == "tmux" {
			return nil, fmt.Errorf("checkpoint pane %s has an unqualified terminal anchor", p.PaneID)
		}
		b := api.NewOwnedBinding(t, "")
		bindings[key] = api.ImportedBinding{Server: b.Server, Session: token, Pane: p.PaneID, Birth: strconv.Itoa(p.PID) + "." + string(root.StartIdentity)}
	}
	return bindings, nil
}

func (m *Manager) restoredBindings(ctx context.Context, source *checkpoint, dest tmux.ServerIdentity, mapping *tmux.WorkspaceMapping, adjudicated map[string]api.InstanceID) (map[string]api.SessionBinding, error) {
	observed, e := m.workspaceBindings(ctx, dest)
	if e != nil {
		return nil, e
	}
	result := map[string]api.SessionBinding{}
	for old, id := range adjudicated {
		if id == "" {
			continue
		}
		token, pane, ok := strings.Cut(old, "/")
		if !ok {
			return nil, tmux.WorkspaceSourceChanged
		}
		session := ""
		for _, s := range source.Sessions {
			if source.Source.Server.SessionToken(s.Key) == token {
				session = mapping.Sessions[s.Key]
				break
			}
		}
		b := observed[dest.SessionToken(session)+"/"+mapping.Panes[pane]]
		if session == "" || mapping.Panes[pane] == "" || b == nil {
			return nil, fmt.Errorf("recovered pane %s lacks its exact registered binding", pane)
		}
		result[old] = b
	}
	return result, nil
}

// A positive birth witness and the validated successor recipe survived the
// gateway. Replay only the file/registry commit, never the tmux creation.
func (m *Manager) resumeWorkspaceCommit(ctx context.Context) (bool, error) {
	recovery := m.recovery.lifecycle
	if recovery == nil {
		return false, nil
	}
	op, bindings, data, err := recovery.PendingWorkspaceCommit(ctx)
	if err != nil || op == "" {
		return false, err
	}
	if len(data) == 0 {
		return true, fmt.Errorf("workspace restore %s has no complete birth witness", op)
	}
	var saved checkpoint
	if err := strictjson.Decode(data, &saved); err != nil {
		return true, err
	}
	if saved.Machine != m.recovery.machine.String() {
		return true, errors.New("saved restore machine changed")
	}
	if len(bindings) > 0 {
		actual, err := m.workspaceBindings(ctx, saved.Source.Server)
		if err != nil {
			return true, err
		}
		observed := map[api.SessionBinding]bool{}
		for _, b := range actual {
			observed[b] = true
		}

		for _, b := range bindings {
			if !observed[b] {
				return true, errors.New("restored binding changed before registration")
			}
		}
	}
	if f := m.writeCheckpoint(saved); f != nil {
		return true, errors.New("could not install recovered checkpoint")
	}
	if err := recovery.FinishWorkspaceRestore(ctx, op, bindings); err != nil {
		return true, err
	}
	m.commitCheckpoint(saved, api.RecoveryRecovered, nil)
	return true, nil
}
