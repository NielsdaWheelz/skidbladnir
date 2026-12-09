package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// The gateway obtains authority directly from the currently enrolled hub. A
// forwarded grant, a historical result, and a different phase authorize nothing.
func (s *Store) AcceptReparent(ctx context.Context, c api.ReparentParticipant, authority api.ReparentReceipt) (ack api.ReparentAck, err error) {
	r, p := c.Grant, c.Member
	k := r.Operation
	ack = api.ReparentAck{Operation: k, Member: p}
	if !k.Valid() || !r.Request.Addressed() || !slices.Contains(r.Request.Members(), p) || r.Historical || r.Hub != r.Request.Hub || r.Hub.StoreIncarnation != k.Incarnation || !sameParentValue(r, authority) || p.Target.Address.Host != s.host || p.Target.Address.Enrollment != s.enrollment {
		return ack, ErrFamilyChanged
	}
	body, err := api.EncodeJSON(r.Request)
	if err != nil {
		return ack, err
	}
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := checkRestoredPeer(ctx, tx, r.Hub.Enrollment, r.Hub.StoreIncarnation); err != nil {
			return err
		}
		if err := checkReparentParticipants(ctx, tx, r.Request); err != nil {
			return err
		}
		if err := s.checkMutation(ctx, tx, p.Incarnation); err != nil {
			return err
		}
		id := p.Target.Address.Instance
		var saved []byte
		var phase string
		err := tx.QueryRowContext(ctx, "SELECT grant,phase FROM parent_participant WHERE op=? AND instance=?", k.String(), id).Scan(&saved, &phase)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if phase != "" && !bytes.Equal(saved, body) {
			return ErrCloseConflict
		}
		switch r.Phase {
		case "preparing":
			if phase == "aborted" {
				ack.Phase = "refused"
				return nil
			}
			if phase == "prepared" {
				ack.Phase = phase
				return nil
			}
			if phase != "" {
				return ErrCloseConflict
			}
			err = prepareParent(ctx, tx, s, r, p)
			if errors.Is(err, ErrFamilyChanged) || errors.Is(err, ErrFamilyPending) {
				ack.Phase = "refused"
				// A second delivery cannot turn a durable veto into a vote.
				_, err = tx.ExecContext(ctx, "INSERT INTO parent_participant(op,instance,grant,phase) VALUES(?,?,?,'aborted')", k.String(), id, body)
				return err
			}
			if err != nil {
				return err
			}
			ack.Phase = "prepared"
		case "committing":
			if phase == "applied" {
				ack.Phase = phase
				return nil
			}
			if phase != "prepared" {
				return ErrCloseConflict
			}
			// The prepared row already fixes the exact owner. Natural exit cannot revoke a commit.
			if err = applyParent(ctx, tx, r, p); err != nil {
				return err
			}
			ack.Phase = "applied"
		case "releasing":
			if phase != "applied" && phase != "released" {
				return ErrCloseConflict
			}
			ack.Phase = "released"
		case "aborting":
			if phase != "" && phase != "prepared" && phase != "aborted" {
				return ErrCloseConflict
			}
			ack.Phase = "aborted"
		default:
			return ErrCloseConflict
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO parent_participant(op,instance,grant,phase) VALUES(?,?,?,?)
			ON CONFLICT(op,instance) DO UPDATE SET phase=excluded.phase`, k.String(), id, body, ack.Phase)
		return err
	})
	if err == nil {
		s.publishCurrent(ctx)
	}
	return
}

func prepareParent(ctx context.Context, tx *sql.Tx, s *Store, r api.ReparentReceipt, p api.ParentEndpoint) error {
	m, err := s.familyMembership(ctx, tx, p.Target)
	if err != nil {
		return err
	}
	if m.Endpoint != p {
		return ErrFamilyChanged
	}
	e := r.Request.Expected
	if p == e.Child {
		if m.Revision != e.Revision || (m.Parent == nil) != (e.Parent == nil) ||
			m.Parent != nil && m.Parent.Session != e.Parent.Session() {
			return ErrFamilyChanged
		}
		return nil
	}
	seen := false
	for _, link := range m.Children {
		if link.Session == e.Child.Session() {
			if seen || link.Revision != e.Revision {
				return ErrFamilyChanged
			}
			seen = true
		}
	}
	if seen != (e.Parent != nil && p == *e.Parent) {
		return ErrFamilyChanged
	}
	return nil
}

func applyParent(ctx context.Context, tx *sql.Tx, r api.ReparentReceipt, p api.ParentEndpoint) error {
	e := r.Request.Expected
	id := p.Target.Address.Instance
	key := "move:" + r.Operation.String()
	switch {
	case p == e.Child:
		var logical []byte
		if r.Request.Next != nil {
			if !r.Request.Next.Session().Valid() {
				return ErrFamilyChanged
			}
			var err error
			logical, err = api.EncodeJSON(r.Request.Next.Session())
			if err != nil {
				return err
			}
		}
		change, err := tx.ExecContext(ctx, `UPDATE recovery_session SET family_parent=?,family_edge=?,revision=revision+1
			WHERE id=? AND coalesce(nullif(family_edge,''),?)=?`, logical, key, p.SessionID, api.BaseParentRevision, e.Revision)
		if err := changedRecoverySession(change, err); err != nil {
			return err
		}
		// A replacement keeps the original move receipt until the new decision supersedes it.
		if _, err := tx.ExecContext(ctx, `UPDATE moved_parent SET cleaned=1 WHERE child IN
			(SELECT id FROM instance WHERE recovery_slot=?) AND cleaned=0`, p.SessionID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE predecessor_parent SET cleaned=1 WHERE edge_key=? AND child IN
			(SELECT id FROM instance WHERE recovery_slot=?)`, e.Revision, p.SessionID); err != nil {
			return err
		}
		var parent []byte
		if r.Request.Next != nil {
			parent, err = api.EncodeJSON(r.Request.Next)
			if err != nil {
				return err
			}
		}
		childEndpoint, err := api.EncodeJSON(e.Child)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO moved_parent(child,child_endpoint,parent,revision) VALUES(?,?,?,?)
			ON CONFLICT(child) DO UPDATE SET child_endpoint=excluded.child_endpoint,parent=excluded.parent,revision=excluded.revision,cleaned=0`, id, childEndpoint, parent, key)
		if err != nil {
			return err
		}
		// The original birth remains observable. Its superseded parent no
		// longer owns cleanup of the new edge.
		if _, err = tx.ExecContext(ctx, "UPDATE birth_admission SET parent_settled=1 WHERE child_instance IN (SELECT id FROM instance WHERE recovery_slot=?)", p.SessionID); err != nil {
			return err
		}
	case e.Parent != nil && p == *e.Parent:
		res, err := tx.ExecContext(ctx, `UPDATE edge SET state='retired' WHERE parent IN (SELECT id FROM instance WHERE recovery_slot=?) AND admission=? AND child_slot=? AND state IN ('linked','reserved')`, p.SessionID, e.Revision, e.Child.SessionID)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return ErrFamilyChanged
		}
	default:
		child, err := api.EncodeJSON(e.Child.Target)
		if err != nil {
			return err
		}
		expected, err := api.EncodeJSON(e.Child)
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO edge(parent,admission,request,state,child,child_slot) VALUES(?,?,?,'linked',?,?)", id, key, expected, child, e.Child.SessionID); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "UPDATE instance SET family_revision=family_revision+1 WHERE id=?", id)
	return err
}
