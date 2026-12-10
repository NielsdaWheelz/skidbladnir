package sessions

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// Install this authority before StartRecovery. The instance registered after
// recovering an old terminal has a new lifetime even when its display is reused.
type LifecycleWorkspaceRecovery interface {
	BeginWorkspaceRestore(context.Context, string, map[string]WorkspacePaneSource) (map[string]WorkspacePanePlan, error)
	CancelWorkspaceRestore(context.Context, string) error
	FinishWorkspaceRestore(context.Context, string, map[string]api.SessionBinding, map[string]tmux.RecoveryDestination) error
	PrepareWorkspaceCommit(context.Context, string, map[string]api.SessionBinding, map[string]tmux.RecoveryDestination, []byte) error
	PendingWorkspaceCommit(context.Context) (string, map[string]api.SessionBinding, map[string]tmux.RecoveryDestination, []byte, error)
}

func (m *Manager) SetLifecycleRecovery(authority LifecycleWorkspaceRecovery) {
	m.recovery.lifecycle = authority
}

type WorkspacePanePlan struct {
	Instance    api.InstanceID `json:"instance"`
	Reservation string         `json:"reservation,omitempty"`
}

type WorkspacePaneSource struct {
	Origin                     RecoverySource
	Window, EmptySerial, Nonce string
	Sessions                   []string
	RawGenerations             []string
	Owned                      bool
}

// The checkpoint owns one physical window and pane even when several sessions
// link to it. SQLite owns the exact registered session that names each pane.
func workspacePaneSources(c *checkpoint) map[string]WorkspacePaneSource {
	windows := map[string][]tmux.WorkspacePane{}
	for _, w := range c.Windows {
		windows[w.Key] = w.Panes
	}
	sources := map[string]WorkspacePaneSource{}
	for _, s := range c.Sessions {
		token := c.Source.Server.SessionToken(s.Key)
		for _, l := range s.Links {
			for _, p := range windows[l.WindowKey] {
				source := sources[p.Key]
				source.Origin, source.Window, source.EmptySerial, source.Nonce = c.Source, l.WindowKey, p.EmptySerial, p.Nonce
				source.Owned = p.OwnedShell
				source.Sessions = append(source.Sessions, token)
				sources[p.Key] = source
			}
		}
	}
	return sources
}

func filterLifecycleCheckpoint(source *checkpoint, live map[string]WorkspacePanePlan) (*checkpoint, error) {
	plan := *source
	plan.Sessions = nil
	plan.Windows = nil
	byPane := map[string]WorkspacePanePlan{}
	for k, id := range live {
		_, pane, ok := strings.Cut(k, "/")
		if !ok || id.Instance != "" && !api.ValidUUID(string(id.Instance)) || id.Reservation != "" && (!api.ValidUUID(id.Reservation) || id.Instance == "") {
			return nil, errors.New("invalid checkpoint pane plan")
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
			if id.Instance != "" {
				active++
			}
		}
		if active == 0 {
			continue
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
		s.Family = ""
		if !active {
			s.ActiveWindowIndex = links[0].Index
		}
		s.Links = links
		plan.Sessions = append(plan.Sessions, s)
	}
	return &plan, nil
}

func (m *Manager) workspaceBindings(ctx context.Context, dest tmux.ServerIdentity, wanted map[string]bool) (map[string]api.SessionBinding, error) {
	owners, e := m.tmux.ReadRawPanes(ctx, dest)
	if e != nil {
		return nil, e
	}
	panes, e := m.tmux.ReadPaneProcesses(ctx, dest)
	if e != nil {
		return nil, e
	}
	physicalOwners := map[string]tmux.RawOwner{}
	for _, bySession := range owners {
		for _, o := range bySession {
			physicalOwners[o.PaneID] = o
		}
	}
	bindings := map[string]api.SessionBinding{}
	for _, p := range panes {
		token := dest.SessionToken(p.SessionID)
		t := api.Target{TmuxID: p.SessionID, IdentityToken: token, PaneID: p.PaneID}
		key := token + "/" + p.PaneID
		wantOwned, asked := wanted[key]
		if !asked {
			continue
		}
		o, owned := physicalOwners[p.PaneID]
		if owned != wantOwned || (owned && o.ShellPID != p.PID) {
			return nil, fmt.Errorf("custody kind changed for recovered pane %s", p.PaneID)
		}
		if wantOwned {
			bindings[key] = api.NewOwnedBinding(t, o.Generation)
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

func (m *Manager) restoredBindings(ctx context.Context, source *checkpoint, dest tmux.ServerIdentity, mapping *tmux.WorkspaceMapping, adjudicated map[string]WorkspacePanePlan) (map[string]api.SessionBinding, map[string]tmux.RecoveryDestination, error) {
	destinations := map[string]tmux.RecoveryDestination{}
	wanted := map[string]bool{}
	keys := map[string]string{}
	owned := map[string]bool{}
	for _, w := range source.Windows {
		for _, p := range w.Panes {
			owned[p.Key] = p.OwnedShell
		}
	}
	sessions := map[string]string{}
	for _, s := range source.Sessions {
		sessions[source.Source.Server.SessionToken(s.Key)] = mapping.Sessions[s.Key]
	}
	for old, id := range adjudicated {
		if id.Instance == "" {
			continue
		}
		token, pane, ok := strings.Cut(old, "/")
		session, newPane := sessions[token], mapping.Panes[pane]
		if !ok || session == "" || newPane == "" {
			return nil, nil, tmux.WorkspaceSourceChanged
		}
		if id.Reservation != "" {
			d := mapping.Reservations[pane]
			d.Session = session
			if d.Nonce != id.Reservation || d.Server != dest || d.Pane != newPane {
				return nil, nil, tmux.WorkspaceSourceChanged
			}
			if err := m.tmux.RequireRecoveryDestination(ctx, d); err != nil {
				return nil, nil, err
			}
			destinations[old] = d
			continue
		}
		key := dest.SessionToken(session) + "/" + newPane
		wanted[key] = owned[pane]
		keys[old] = key
	}
	observed, e := m.workspaceBindings(ctx, dest, wanted)
	if e != nil {
		return nil, nil, e
	}
	result := map[string]api.SessionBinding{}
	for old, key := range keys {
		b := observed[key]
		if b == nil {
			return nil, nil, fmt.Errorf("recovered pane %s lacks its exact binding", key)
		}
		result[old] = b
	}
	return result, destinations, nil
}

// A positive birth witness and the validated successor recipe survived the
// gateway. Replay only the file/registry commit, never the tmux creation.
func (m *Manager) resumeWorkspaceCommit(ctx context.Context) (bool, error) {
	recovery := m.recovery.lifecycle
	if recovery == nil {
		return false, nil
	}
	op, bindings, destinations, data, err := recovery.PendingWorkspaceCommit(ctx)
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
		wanted := map[string]bool{}
		for _, b := range bindings {
			switch v := b.(type) {
			case api.OwnedBinding:
				wanted[v.Session+"/"+v.Pane] = true
			case api.ImportedBinding:
				wanted[v.Session+"/"+v.Pane] = false
			default:
				return true, tmux.WorkspaceSourceChanged
			}
		}
		actual, err := m.workspaceBindings(ctx, saved.Source.Server, wanted)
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
	for _, d := range destinations {
		if d.Server != saved.Source.Server {
			return true, tmux.WorkspaceSourceChanged
		}
		if err := m.tmux.RequireRecoveryDestination(ctx, d); err != nil {
			return true, err
		}
	}
	if f := m.writeCheckpoint(saved); f != nil {
		return true, errors.New("could not install recovered checkpoint")
	}
	if err := recovery.FinishWorkspaceRestore(ctx, op, bindings, destinations); err != nil {
		return true, err
	}
	m.commitCheckpoint(saved, api.RecoveryRecovered, nil)
	return true, nil
}
