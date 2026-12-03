package sessionui

import (
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// sessionLineage holds the observed relationships before any browser filter or disclosure.
type sessionLineage struct {
	nodes      []*treeNode
	tree       map[api.SessionRef]*treeNode
	former     map[api.SessionRef]*treeNode
	incomplete bool
}

// The current lifetime takes precedence. A former lifetime resolves only to
// a single owner on the same machine.
func (l sessionLineage) relatedNode(ref api.SessionRef) *treeNode {
	if node := l.tree[ref]; node != nil {
		return node
	}
	return l.former[ref]
}

func projectLineage(peers []fleetclient.Peer) sessionLineage {
	l := sessionLineage{tree: make(map[api.SessionRef]*treeNode), former: make(map[api.SessionRef]*treeNode)}
	for _, peer := range peers {
		l.incomplete = l.incomplete || !peer.OK
		for _, s := range peer.Sessions {
			id := s.Ref.SessionRef()
			if l.tree[id] != nil {
				continue
			}
			node := &treeNode{row: peer.Row(s), heading: s.Group, queueRank: -1}
			l.tree[id] = node
			l.nodes = append(l.nodes, node)
		}
	}
	for _, node := range l.nodes {
		for _, ref := range node.row.Session.Previous {
			if ref.Machine != node.row.Machine || l.tree[ref] != nil {
				continue
			}
			if owner, seen := l.former[ref]; seen && owner != node {
				l.former[ref] = nil
			} else {
				l.former[ref] = node
			}
		}
	}
	var disputed map[api.SessionRef]bool
	for _, node := range l.nodes {
		s := node.row.Session
		switch {
		case s.ParentUnresolved || s.Revision == "":
			node.unresolved, l.incomplete = true, true
		case s.Parent != nil:
			node.relatedParent = l.relatedNode(*s.Parent)
			if node.relatedParent == nil {
				if _, contested := l.former[*s.Parent]; contested {
					node.unresolved = true
					if disputed == nil {
						disputed = make(map[api.SessionRef]bool)
					}
					disputed[*s.Parent] = true
				}
			}
		}
	}
	// Independently observed host inventories can contain a cycle during a
	// transfer. Suppress only the cycle's edges. Other direct children survive.
	for i, node := range l.nodes {
		walk := i + 1
		for node != nil && node.walk == 0 {
			node.walk = walk
			node = node.relatedParent
		}
		if node != nil && node.walk == walk {
			for node.relatedParent != nil {
				next := node.relatedParent
				next.childrenUnresolved = true
				node.relatedParent, node.unresolved = nil, true
				node = next
			}
		}
	}
	for _, node := range l.nodes {
		// An ambiguous former reference only affects its possible current owners.
		for _, ref := range node.row.Session.Previous {
			if disputed[ref] && ref.Machine == node.row.Machine {
				node.childrenUnresolved = true
			}
		}
		if parent := node.relatedParent; parent != nil {
			parent.children = append(parent.children, node)
		}
	}
	return l
}

type familyView struct {
	parent       *fleetclient.Row
	parentNotice string
	children     []fleetclient.Row
	incomplete   bool
	canReveal    bool
}

func (l sessionLineage) family(ref fleetclient.Reference) familyView {
	node := l.tree[ref.SessionRef()]
	if node == nil {
		return familyView{incomplete: true}
	}
	f := familyView{incomplete: l.incomplete || node.childrenUnresolved, canReveal: node.row.Available && len(node.children) > 0}
	switch {
	case node.unresolved:
		f.parentNotice = "parent session unresolved"
	case node.row.Available && node.relatedParent != nil && node.relatedParent.row.Available:
		f.parent = &node.relatedParent.row
	case node.row.Session.Parent != nil:
		f.parentNotice = "parent session unavailable"
	}
	for _, child := range node.children {
		f.children = append(f.children, child.row)
	}
	return f
}
