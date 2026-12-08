package sessions

import (
	"context"
	"errors"
	"fmt"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// Install this authority before StartRecovery. The instance registered after
// recovering an old terminal has a new lifetime even when its display is reused.
type LifecycleWorkspaceRecovery interface {
	BeginWorkspaceRestore(context.Context, string, []string) (map[string]api.InstanceID, error)
	CancelWorkspaceRestore(context.Context, string) error
	FinishWorkspaceRestore(context.Context, string, map[string]api.SessionBinding) error
	PrepareWorkspaceCommit(context.Context, string, map[string]api.SessionBinding, []byte) error
	PendingWorkspaceCommit(context.Context) (string, map[string]api.SessionBinding, []byte, error)
}

func (m *Manager) SetLifecycleRecovery(authority LifecycleWorkspaceRecovery) {
	m.recovery.lifecycle = authority
}

// The legacy recipe identifies a session and pane, but carries no managed
// custody or cross-host family proof. Refuse those before a new worker or
// workspace can be born. Omit already closed sessions and their private windows.
func filterLifecycleCheckpoint(source *checkpoint, live map[string]api.InstanceID) (*checkpoint, error) {
	plan := *source
	plan.Sessions = nil
	plan.Windows = nil
	plan.Agents = map[string]checkpointAgent{}
	windows := map[string]bool{}
	for _, s := range source.Sessions {
		id, known := live[source.Source.Server.SessionToken(s.Key)]
		if !known {
			return nil, errors.New("checkpoint session not adjudicated")
		}
		if id == "" {
			continue
		}
		if len(s.Links) != 1 || s.NativeGroup != "" || s.Family != "" || windows[s.Links[0].WindowKey] {
			return nil, fmt.Errorf("checkpoint session %s needs family or linked pane proof", s.Key)
		}
		plan.Sessions = append(plan.Sessions, s)
		windows[s.Links[0].WindowKey] = true
	}
	for _, w := range source.Windows {
		if !windows[w.Key] {
			continue
		}
		if len(w.Panes) != 1 {
			return nil, fmt.Errorf("checkpoint window %s needs multiple binding proofs", w.Key)
		}
		pane := w.Panes[0]
		if _, ok := source.Agents[pane.Key]; ok {
			return nil, fmt.Errorf("checkpoint pane %s needs managed custody proof", pane.Key)
		}
		plan.Windows = append(plan.Windows, w)
	}
	return &plan, nil
}

func (m *Manager) restoredBindings(ctx context.Context, source *checkpoint, dest tmux.ServerIdentity, mapping *tmux.WorkspaceMapping) (map[string]api.SessionBinding, error) {
	inventory, err := m.ObserveCurrentNative(ctx)
	if err != nil || inventory.Server != dest {
		return nil, errors.Join(err, tmux.WorkspaceSourceChanged)
	}
	result := map[string]api.SessionBinding{}
	for _, old := range source.Sessions {
		id, ok := mapping.Sessions[old.Key]
		if !ok {
			return nil, tmux.WorkspaceSourceChanged
		}
		var binding api.SessionBinding
		for _, s := range inventory.Sessions {
			if s.TmuxID != id {
				continue
			}
			target := api.Target{TmuxID: id, IdentityToken: dest.SessionToken(id), PaneID: s.ActivePaneID}
			if len(s.RawPanes) == 1 && s.RawPanes[0].PaneID == target.PaneID {
				binding = api.NewOwnedBinding(target, s.RawPanes[0].Generation)
			} else if s.directRoot != "" && s.Open().Kind == "direct" {
				owned := api.NewOwnedBinding(target, "")
				binding = api.ImportedBinding{Server: owned.Server, Session: owned.Session, Pane: owned.Pane, Birth: s.directRoot}
			}
			break
		}
		if binding == nil {
			return nil, fmt.Errorf("recovered session %s has no exact binding", id)
		}
		result[source.Source.Server.SessionToken(old.Key)] = binding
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
		current, err := m.ObserveCurrentNative(ctx)
		if err != nil {
			return true, err
		}
		if current.Server != saved.Source.Server {
			return true, errors.New("restored server lifetime changed before registration")
		}
		observed := map[api.SessionBinding]bool{}
		for _, s := range current.Sessions {
			t := api.Target{TmuxID: s.TmuxID, IdentityToken: s.IdentityToken, PaneID: s.ActivePaneID}
			for _, p := range s.RawPanes {
				t.PaneID = p.PaneID
				observed[api.NewOwnedBinding(t, p.Generation)] = true
			}
			if s.directRoot != "" {
				t.PaneID = s.ActivePaneID
				b := api.NewOwnedBinding(t, "")
				observed[api.ImportedBinding{Server: b.Server, Session: b.Session, Pane: b.Pane, Birth: s.directRoot}] = true
			}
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
