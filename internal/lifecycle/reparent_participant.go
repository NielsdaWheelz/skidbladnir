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
	if !k.Valid() || !r.Request.Valid() || !slices.Contains(r.Request.Members(), p) || r.Historical || r.Hub != r.Request.Hub || r.Hub.StoreIncarnation != k.Incarnation || !sameParentValue(r, authority) || p.Target.Address.Host != s.host || p.Target.Address.Enrollment != s.enrollment {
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
	phase, err := parentEndpointPhase(ctx, tx, s, p)
	if err != nil {
		return err
	}
	if phase != "active" && (r.Request.Expected.Parent == nil || *r.Request.Expected.Parent != p) {
		return ErrFamilyChanged
	}
	id := p.Target.Address.Instance
	if err := checkUnfenced(ctx, tx, id); err != nil {
		return err
	}
	var pending bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM edge WHERE parent=? AND state='reserved')", id).Scan(&pending); err != nil {
		return err
	}
	if pending {
		return ErrFamilyPending
	}
	e := r.Request.Expected
	if p == e.Child {
		b, err := readParent(ctx, tx, p)
		if err != nil {
			return err
		}
		if !sameParentValue(b, e) {
			return ErrFamilyChanged
		}
		return nil
	}
	if err := checkEarlierFamily(ctx, tx, id); err != nil {
		return err
	}
	child, err := api.EncodeJSON(e.Child.Target)
	if err != nil {
		return err
	}
	var count, matching int
	if err = tx.QueryRowContext(ctx, `SELECT count(*),count(*) FILTER(WHERE admission=?) FROM edge WHERE parent=? AND state='linked' AND child=?`, e.Revision, id, child).Scan(&count, &matching); err != nil {
		return err
	}
	if e.Parent != nil && p == *e.Parent {
		if count != 1 || matching != 1 {
			return ErrFamilyChanged
		}
	} else if count != 0 {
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
		var parent []byte
		var err error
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
		if _, err = tx.ExecContext(ctx, "UPDATE birth_admission SET parent_settled=1 WHERE child_instance=?", id); err != nil {
			return err
		}
	case e.Parent != nil && p == *e.Parent:
		res, err := tx.ExecContext(ctx, "UPDATE edge SET state='retired' WHERE parent=? AND admission=? AND state='linked'", id, e.Revision)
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
		if _, err = tx.ExecContext(ctx, "INSERT INTO edge(parent,admission,request,state,child) VALUES(?,?,?,'linked',?)", id, key, expected, child); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, "UPDATE instance SET family_revision=family_revision+1 WHERE id=?", id)
	return err
}
