package install

import (
	"context"

	"fmt"

	"slices"
	"sort"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func frozenFamily(ctx context.Context, old fleet.PredecessorAuthority, store *lifecycle.Store, generation string, targets map[api.SessionBinding]api.LiveTarget, ledger sessions.PredecessorFamily, manager *sessions.Manager) (api.PredecessorSnapshot, []string, error) {
	snapshot := api.PredecessorSnapshot{Fleet: old.Local.FleetID, Capabilities: store.Capabilities(), Generation: generation, Ledger: ledger.SHA256}
	remotes := map[string]bool{}
	add := func(ref api.SessionRef) {
		if ref.Machine != old.Local.Machine {
			remotes[ref.Machine] = true
		}
	}
	for _, n := range ledger.Nodes {
		if n.Relationship != nil && n.Relationship.Parent != nil {
			add(*n.Relationship.Parent)
		}
		for _, c := range n.Children {
			add(c.Child)
		}
	}
	for _, t := range targets {
		var ref api.SessionRef
		if b, ok := t.Binding.(api.ManagedBinding); ok {
			ref = api.SessionRef{Machine: old.Local.Machine, ConversationID: b.Conversation}
		} else if native, ok := t.BindingTarget(); ok {
			ref = native.SessionRef(old.Local.Machine)
		} else {
			return snapshot, nil, lifecycle.ErrFamilyChanged
		}
		node, err := manager.InspectBranch(ctx, ref.Address(), ref.IdentityToken)
		if err != nil {
			return snapshot, nil, err
		}
		if node.Pending || node.Target.SessionRef(old.Local.Machine) != ref {
			return snapshot, nil, fmt.Errorf("unsettled predecessor family at %s", ref.Address())
		}
		if node.Relationship.Parent != nil {
			add(*node.Relationship.Parent)
		}
		for _, c := range node.Children {
			add(c.Child)
		}
		snapshot.Nodes = append(snapshot.Nodes, api.PredecessorNode{Node: node, Live: t})
	}
	sort.Slice(snapshot.Nodes, func(i, j int) bool {
		return snapshot.Nodes[i].Live.Address.Instance < snapshot.Nodes[j].Live.Address.Instance
	})
	hosts := make([]string, 0, len(remotes))
	for h := range remotes {
		if old.Local.Computer(h) == "" {
			return snapshot, nil, fmt.Errorf("family peer %s is no longer enrolled", h)
		}
		hosts = append(hosts, h)
	}
	slices.Sort(hosts)
	return snapshot, hosts, nil
}
