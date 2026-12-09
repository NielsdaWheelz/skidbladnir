package sessions

import (
	"maps"
	"strings"
	"sync"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// WorkspaceCoverage is the immutable physical placement of panes in a committed
// layout. It attests neither a process generation nor a conversation.
type WorkspaceCoverage struct {
	panes map[workspacePlacement]bool
}

type workspacePlacement struct {
	server, session, pane string
	owned                 bool
}

func placementOf(binding api.SessionBinding) (workspacePlacement, bool) {
	switch b := binding.(type) {
	case api.OwnedBinding:
		return workspacePlacement{b.Server, b.Session, b.Pane, true}, true
	case api.ImportedBinding:
		return workspacePlacement{b.Server, b.Session, b.Pane, false}, true
	}
	return workspacePlacement{}, false
}

func (c WorkspaceCoverage) Contains(binding api.SessionBinding) bool {
	p, ok := placementOf(binding)
	return ok && c.panes[p]
}

func (c WorkspaceCoverage) Equal(other WorkspaceCoverage) bool {
	return maps.Equal(c.panes, other.panes)
}

type workspaceCoverageOwner struct {
	mu        sync.Mutex
	committed WorkspaceCoverage
	source    string
	uncovered map[workspacePlacement]bool
	observe   func(WorkspaceCoverage)
}

// Called under the checkpoint mutation gate, after the file commit. Keep the
// subscriber outside the short census lock; it may only publish the immutable set.
func (r *workspaceRecovery) publishCoverage(recipe *checkpoint) {
	var next WorkspaceCoverage
	if recipe != nil && !recipe.Attempted {
		next.panes = make(map[workspacePlacement]bool)
		server := strings.TrimSuffix(recipe.Source.Server.SessionToken("$0"), ".0")
		for pane, source := range workspacePaneSources(recipe) {
			for _, session := range source.Sessions {
				next.panes[workspacePlacement{server, session, pane, source.Owned}] = true
			}
		}
	}
	c := &r.coverage
	c.mu.Lock()
	changed := !next.Equal(c.committed)
	c.committed = next
	c.source = ""
	if r.recipe != nil && len(r.recipe.Sessions) != 0 {
		c.source = strings.TrimSuffix(r.recipe.Source.Server.SessionToken("$0"), ".0")
	}
	for pane := range c.uncovered {
		if next.panes[pane] {
			delete(c.uncovered, pane)
		}
	}
	c.mu.Unlock()
	if changed && c.observe != nil {
		c.observe(next)
	}
}

// ObserveWorkspacePlacement accepts one complete admitted native census. A
// new uncovered placement requests one save. The normal sweep retries a
// failed save, so unchanged observations never spin the checkpoint writer.
func (m *Manager) ObserveWorkspacePlacement(bindings []api.SessionBinding) {
	r := &m.recovery
	c := &r.coverage
	c.mu.Lock()
	defer c.mu.Unlock()
	missing := make(map[workspacePlacement]bool)
	var source string
	var added bool
	for _, binding := range bindings {
		p, ok := placementOf(binding)
		if !ok {
			continue // detached workers have no tmux placement
		}
		if source != "" && source != p.server {
			return // cannot be one admitted native census
		}
		source = p.server
		if !c.committed.panes[p] {
			missing[p] = true
			added = added || !c.uncovered[p]
		}
	}
	// A different live server can be the restore destination for the
	// existing recipe. Only ordinary loss reconciliation may admit it.
	if source != "" && c.source != "" && c.source != source {
		return
	}
	c.uncovered = missing
	if !added || r.checkpointWake == nil {
		return
	}
	parts := strings.Split(source, ".")
	if len(parts) != 3 {
		return
	}
	server, err := tmux.ParseServerIdentity(parts[0], parts[1], parts[2])
	if err != nil || server.Epoch == "" {
		return
	}
	r.queueCheckpoint(server)
}

// Both producers hold the coverage lock. One complete save supersedes older hints.
func (r *workspaceRecovery) queueCheckpoint(server tmux.ServerIdentity) {
	select {
	case <-r.checkpointWake:
	default:
	}
	r.checkpointWake <- server
}
