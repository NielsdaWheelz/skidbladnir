package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (s *Store) stageFamily(ctx context.Context, ledger sessions.PredecessorFamily, nodes map[api.SessionRef]api.PredecessorNode, snapshots map[string]api.PredecessorSnapshot, decision string) error {
	if closeDigest(ledger.Bytes) != ledger.SHA256 || len(ledger.Bytes) == 0 {
		return errors.New("predecessor family digest changed")
	}
	if len(ledger.Blockers) > 0 {
		return errors.New(strings.Join(ledger.Blockers, ", "))
	}
	type link struct {
		parent, child         api.LiveTarget
		parentSlot, childSlot api.RecoverySessionID
		revision, key         string
		request               []byte
	}
	links := map[string]link{}
	type unresolvedEdge struct {
		slot api.RecoverySessionID
		key  string
	}
	unresolved := map[unresolvedEdge]struct{}{}
	roster := snapshots[s.host].Roster
	frozen := api.ValidSHA256(decision) && roster[s.host] == s.enrollment && len(snapshots) == len(roster)
	for host, enrollment := range roster {
		c := snapshots[host].Capabilities
		frozen = frozen && c.Host == host && c.Enrollment == enrollment
	}
	prove := func(parent, child api.SessionRef, revision string) error {
		edge := api.BranchRegistration{Child: child, Revision: revision}
		pn, parentLive := nodes[parent]
		cn, childLive := nodes[child]
		if !parentLive || !childLive {
			if !frozen || parent == child || parent.Machine != s.host && child.Machine != s.host || roster[parent.Machine] == "" || roster[child.Machine] == "" ||
				!sessions.ValidSessionRef(parent) || !sessions.ValidBranchRegistration(edge) {
				return ErrFamilyChanged
			}
			// The sealed census proves no exact live endpoint, not a clean exit.
			// Keep the historical edge and fence the family of any local survivor.
			survivor := pn
			if childLive {
				survivor = cn
			}
			if survivor.Live.Address.Host == s.host {
				raw, err := api.EncodeJSON([]any{parent, child, revision, decision})
				if err != nil {
					return err
				}
				unresolved[unresolvedEdge{slot: survivor.SessionID, key: "legacy/" + closeDigest(raw)}] = struct{}{}
			}
			return nil
		}
		var cutover string
		if parent.Machine != child.Machine {
			remote := child.Machine
			if remote == s.host {
				remote = parent.Machine
			} else if parent.Machine != s.host {
				return ErrFamilyChanged
			}
			if snapshots[remote].Capabilities.Host != remote {
				return ErrFamilyChanged
			}
			cutover = decision
			if !api.ValidSHA256(cutover) {
				return fmt.Errorf("cross-host predecessor edge %s/%s → %s/%s needs paired incarnation-qualified adoption", parent.Machine, parent.Address(), child.Machine, child.Address())
			}
		}
		p, c := pn.Live, cn.Live
		if !p.Valid() || !c.Valid() || p.Address.Host != parent.Machine || c.Address.Host != child.Machine || p.Address == c.Address {
			return ErrFamilyChanged
		}
		raw, err := api.EncodeJSON([]any{parent, child, revision})
		if err != nil {
			return err
		}
		if cutover != "" {
			raw, err = api.EncodeJSON([]any{p, c, revision, cutover})
			if err != nil {
				return err
			}
		}
		key := "legacy/" + closeDigest(raw)
		if prior, ok := links[key]; ok {
			if prior.child != c || prior.parent != p || prior.revision != revision {
				return ErrFamilyChanged
			}
			return nil
		}
		back, out := cn.Node, pn.Node
		if back.Target.SessionRef(child.Machine) != child || out.Target.SessionRef(parent.Machine) != parent || out.Pending || back.Pending || back.Relationship.Parent == nil || *back.Relationship.Parent != parent || back.Relationship.Revision != revision || !slices.Contains(out.Children, edge) {
			return ErrFamilyChanged
		}
		binding, err := api.EncodeJSON(struct {
			Parent       api.SessionRef         `json:"parent"`
			Registration api.BranchRegistration `json:"registration"`
		}{parent, edge})
		if err != nil {
			return err
		}
		for _, prior := range links {
			if prior.child.Address == c.Address {
				return errors.New("child has conflicting predecessor registrations")
			}
		}
		links[key] = link{parent: p, child: c, parentSlot: pn.SessionID, childSlot: cn.SessionID, revision: revision, key: key, request: binding}
		return nil
	}
	for _, n := range ledger.Nodes {
		for _, r := range n.Children {
			if err := prove(n.Owner, r.Child, r.Revision); err != nil {
				return fmt.Errorf("parent %s/%s child %s/%s revision %s: %w", n.Owner.Machine, n.Owner.Address(), r.Child.Machine, r.Child.Address(), r.Revision, err)
			}
		}
		if n.Relationship != nil && n.Relationship.Parent != nil {
			if err := prove(*n.Relationship.Parent, n.Owner, n.Relationship.Revision); err != nil {
				return fmt.Errorf("child %s/%s parent %s revision %s: %w", n.Owner.Machine, n.Owner.Address(), n.Relationship.Parent.Machine, n.Relationship.Revision, err)
			}
		}
	}
	// The local tmux birth marker can be the only copy of a live child's
	// inbound edge. A missing node in the on-disk ledger is no negative proof.
	_, rows, err := s.ReadLiveRows(ctx)
	if err != nil {
		return err
	}
	for _, row := range rows {
		t := row.Target
		var ref api.SessionRef
		if native, ok := t.BindingTarget(); ok {
			ref = native.SessionRef(s.host)
		} else if b, ok := t.Binding.(api.ManagedBinding); ok {
			ref = api.SessionRef{Machine: s.host, ConversationID: b.Conversation}
		} else {
			return ErrFamilyChanged
		}
		frozen := nodes[ref]
		node := frozen.Node
		if frozen.Live != t || frozen.SessionID != row.SessionID || node.Target.SessionRef(s.host) != ref || node.Pending {
			return fmt.Errorf("unverified local family %s/%s", s.host, ref.Address())
		}
		if node.Relationship.Parent != nil {
			if err := prove(*node.Relationship.Parent, ref, node.Relationship.Revision); err != nil {
				return fmt.Errorf("qualify incoming parent %s for %s/%s: %w", node.Relationship.Parent.Machine, s.host, ref.Address(), err)
			}
		}
		for _, registered := range node.Children {
			if err := prove(ref, registered.Child, registered.Revision); err != nil {
				return fmt.Errorf("qualify child %s on %s: %w", registered.Child.Address(), registered.Child.Machine, err)
			}
		}
	}
	return closeTx(ctx, s.db, func(tx *sql.Tx) error {
		var gated bool
		if err := tx.QueryRowContext(ctx, "SELECT gated FROM meta WHERE singleton=1").Scan(&gated); err != nil {
			return err
		}
		if !gated {
			return errors.New("predecessor family staging requires an offline store")
		}
		digest := ledger.SHA256
		if decision != "" {
			seal, err := api.EncodeJSON([]any{digest, decision})
			if err != nil {
				return err
			}
			digest = closeDigest(seal)
		}
		var prior []byte
		var priorDigest string
		err := tx.QueryRowContext(ctx, "SELECT digest,ledger FROM predecessor_family WHERE singleton=1").Scan(&priorDigest, &prior)
		if err == nil {
			if priorDigest == digest && bytes.Equal(prior, ledger.Bytes) {
				return nil
			}
			return ErrCloseConflict
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		for marker := range unresolved {
			if _, err := tx.ExecContext(ctx, "INSERT INTO predecessor_family_unresolved(slot,edge) VALUES(?,?) ON CONFLICT DO NOTHING", marker.slot, marker.key); err != nil {
				return err
			}
		}
		for _, l := range links {
			for _, local := range []api.LiveTarget{l.parent, l.child} {
				if local.Address.Host != s.host {
					continue
				}
				if local.Address.Enrollment != s.enrollment {
					return ErrFamilyChanged
				}
				binding, err := api.EncodeSessionBinding(local.Binding)
				if err != nil {
					return err
				}
				var exists bool
				if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM instance WHERE id=? AND phase='active' AND binding=?)", local.Address.Instance, binding).Scan(&exists); err != nil {
					return err
				}
				if !exists {
					return fmt.Errorf("instance %s/%s has no staged exact binding", local.Address.Host, local.Address.Instance)
				}
			}
			if l.parent.Address.Host == s.host {
				child, err := api.EncodeJSON(l.child)
				if err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, "INSERT INTO edge(parent,admission,request,state,child,child_slot) VALUES(?,?,?,'linked',?,?)", l.parent.Address.Instance, l.key, l.request, child, l.childSlot); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, "UPDATE instance SET family_revision=family_revision+1 WHERE id=?", l.parent.Address.Instance); err != nil {
					return err
				}
			}
			if l.child.Address.Host == s.host {
				parent, err := api.EncodeJSON(l.parent)
				if err != nil {
					return err
				}
				inc := s.incarnation
				if l.parent.Address.Host != s.host {
					inc = snapshots[l.parent.Address.Host].Capabilities.StoreIncarnation
				}
				if _, err := tx.ExecContext(ctx, "INSERT INTO predecessor_parent(child,parent,edge_key,parent_incarnation,child_incarnation) VALUES(?,?,?,?,?)", l.child.Address.Instance, parent, l.key, inc, s.incarnation); err != nil {
					return err
				}
				addr := api.SessionAddress{Host: l.parent.Address.Host, Enrollment: l.parent.Address.Enrollment, SessionID: l.parentSlot}
				if err := confirmFamilyLink(ctx, tx, l.childSlot, api.FamilyLink{Session: addr, Revision: l.key}); err != nil {
					return err
				}
			}
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO predecessor_family(singleton,digest,ledger) VALUES(1,?,?)", digest, ledger.Bytes)
		return err
	})
}

func (store *Store) stageFrozenFamily(ctx context.Context, ledger sessions.PredecessorFamily, snapshots map[string]api.PredecessorSnapshot, decision string) error {
	nodes := map[api.SessionRef]api.PredecessorNode{}
	for host, s := range snapshots {
		if host != s.Capabilities.Host {
			return ErrFamilyChanged
		}
		seen := make(map[api.RecoverySessionID]bool, len(s.Nodes))
		for _, n := range s.Nodes {
			if !n.Live.Valid() || n.Live.Address.Host != host || n.Live.Address.Enrollment != s.Capabilities.Enrollment || !n.SessionID.Valid() || seen[n.SessionID] {
				return ErrFamilyChanged
			}
			seen[n.SessionID] = true
			ref := n.Node.Target.SessionRef(host)
			if _, exists := nodes[ref]; exists {
				return fmt.Errorf("ambiguous predecessor %s/%s", host, ref.Address())
			}
			if native, ok := n.Live.BindingTarget(); ok && native.SessionRef(host) != ref {
				return ErrFamilyChanged
			}
			if b, ok := n.Live.Binding.(api.ManagedBinding); ok && ref != (api.SessionRef{Machine: host, ConversationID: b.Conversation}) {
				return ErrFamilyChanged
			}
			nodes[ref] = n
		}
	}
	return store.stageFamily(ctx, ledger, nodes, snapshots, decision)
}
