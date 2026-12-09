package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type MovedParentPeers interface {
	ReadMovedExit(context.Context, api.ParentEndpoint) (api.MovedExit, error)
	SettleMovedExit(context.Context, api.ParentBinding) (api.MovedExit, error)
}

// The current backlink chooses one original edge. A later close of that slot
// can retire it even when the setter's physical endpoint has already exited.
const retiredFamilyOrigins = `SELECT i.id,i.binding,i.recovery_slot,r.family_parent,r.family_edge,i.exit_proof,
 m.child_endpoint,m.parent,p.parent,p.parent_incarnation,p.child_incarnation
 FROM instance i JOIN recovery_session r ON r.id=i.recovery_slot
 LEFT JOIN moved_parent m ON m.child=i.id AND m.revision=r.family_edge
 LEFT JOIN predecessor_parent p ON p.child=i.id AND p.edge_key=r.family_edge
 WHERE r.close_id IS NOT NULL AND r.family_parent IS NOT NULL AND i.id IN (SELECT instance FROM family_closed_instance)
 AND (m.parent IS NOT NULL OR p.parent IS NOT NULL)
 AND (SELECT gated=0 AND NOT EXISTS(SELECT 1 FROM workspace_restore) FROM meta)`

func (s *Store) scanFamilyExit(row interface{ Scan(...any) error }) (out api.MovedExit, err error) {
	b := &out.Binding
	t := &b.Child.Target
	t.Address.Host, t.Address.Enrollment = s.host, s.enrollment
	var binding, logical, child, parent, predecessor []byte
	var parentInc, childInc sql.NullString
	err = row.Scan(&t.Address.Instance, &binding, &b.Child.SessionID, &logical, &b.Revision, &out.ExitProof, &child, &parent, &predecessor, &parentInc, &childInc)
	if err != nil {
		return out, err
	}
	t.Binding, err = api.DecodeSessionBinding(binding)
	if err != nil {
		return out, err
	}
	var owner api.SessionAddress
	if err = json.Unmarshal(logical, &owner); err != nil {
		return out, err
	}
	b.Parent = &api.ParentEndpoint{}
	if predecessor != nil {
		if parent != nil || !childInc.Valid || !parentInc.Valid {
			return out, ErrFamilyPending
		}
		b.Child.Incarnation = api.StoreIncarnation(childInc.String)
		b.Parent.Incarnation = api.StoreIncarnation(parentInc.String)
		err = json.Unmarshal(predecessor, &b.Parent.Target)
	} else {
		var original api.ParentEndpoint
		if err = json.Unmarshal(child, &original); err != nil {
			return out, err
		}
		if original.Target != *t || original.SessionID != "" && original.SessionID != b.Child.SessionID {
			return out, ErrFamilyChanged
		}
		b.Child.Incarnation = original.Incarnation
		err = json.Unmarshal(parent, b.Parent)
	}
	if err != nil {
		return out, err
	}
	if b.Parent.SessionID != "" && b.Parent.SessionID != owner.SessionID {
		return out, ErrFamilyChanged
	}
	b.Parent.SessionID = owner.SessionID
	if !b.Child.Valid() || !b.Parent.Valid() || b.Child.Incarnation != s.incarnation || b.Parent.Session() != owner || !owner.Valid() {
		return out, ErrFamilyChanged
	}
	out.CanRetire = out.ExitProof != ""
	return out, nil
}

func (s *Store) MovedExit(ctx context.Context, c api.ParentEndpoint) (api.MovedExit, error) {
	if !c.Valid() || !c.Session().Valid() || c.Target.Address.Host != s.host || c.Target.Address.Enrollment != s.enrollment || c.Incarnation != s.incarnation {
		return api.MovedExit{}, ErrIncarnation
	}
	out, err := s.scanFamilyExit(s.db.QueryRowContext(ctx, retiredFamilyOrigins+" AND i.id=?", c.Target.Address.Instance))
	if err == nil && out.Binding.Child != c {
		return api.MovedExit{}, ErrFamilyChanged
	}
	return out, err
}

// Retire only the exact moved edge proved ended by its child host.
func (s *Store) SettleMovedExit(ctx context.Context, b api.ParentBinding, peers MovedParentPeers) (api.MovedExit, error) {
	var proof api.MovedExit
	if b.Parent == nil || !b.Parent.Valid() || !b.Child.Valid() || !b.Child.Session().Valid() || !b.Parent.Session().Valid() || b.Parent.Target.Address.Host != s.host || b.Parent.Target.Address.Enrollment != s.enrollment {
		return proof, ErrFamilyChanged
	}
	var err error
	if b.Child.Target.Address.Host == s.host {
		proof, err = s.MovedExit(ctx, b.Child)
	} else if peers == nil {
		return proof, ErrCloseUnavailable
	} else {
		proof, err = peers.ReadMovedExit(ctx, b.Child)
	}
	if err != nil {
		return proof, err
	}
	if !proof.CanRetire || proof.ExitProof == "" || !sameParentValue(proof.Binding, b) {
		return proof, ErrFamilyChanged
	}
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := checkRestoredPeer(ctx, tx, b.Child.Target.Address.Enrollment, b.Child.Incarnation); err != nil {
			return err
		}
		if err := s.checkMutation(ctx, tx, b.Parent.Incarnation); err != nil {
			return err
		}
		var state string
		var request, child, originalParent []byte
		err := tx.QueryRowContext(ctx, `SELECT e.state,e.request,e.child,i.binding FROM edge e JOIN instance i ON i.id=e.parent
		 WHERE e.parent=? AND e.admission=? AND e.child_slot=? AND i.recovery_slot=?`, b.Parent.Target.Address.Instance, b.Revision, b.Child.SessionID, b.Parent.SessionID).Scan(&state, &request, &child, &originalParent)
		if err != nil {
			return err
		}
		target, err := api.EncodeJSON(b.Child.Target)
		if err != nil {
			return err
		}
		binding, err := api.EncodeSessionBinding(b.Parent.Target.Binding)
		if err != nil {
			return err
		}
		if !bytes.Equal(target, child) || !bytes.Equal(binding, originalParent) {
			return ErrFamilyChanged
		}
		switch {
		case strings.HasPrefix(b.Revision, "move:"):
			var c api.ParentEndpoint
			if err := json.Unmarshal(request, &c); err != nil {
				return err
			}
			if c.Target != b.Child.Target || c.Incarnation != b.Child.Incarnation || c.SessionID != "" && c.SessionID != b.Child.SessionID {
				return ErrFamilyChanged
			}
		case strings.HasPrefix(b.Revision, "legacy/") && api.ValidSHA256(strings.TrimPrefix(b.Revision, "legacy/")):
			// Conversion verified this registration and sealed both slots against
			// its immutable key and the original physical endpoints.
		default:
			return ErrFamilyChanged
		}

		if state == "retired" {
			return nil
		}
		if state != "linked" {
			return ErrFamilyChanged
		}
		if err := checkUnfenced(ctx, tx, b.Parent.Target.Address.Instance); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE edge SET state='retired' WHERE admission=?", b.Revision); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE instance SET family_revision=family_revision+1 WHERE id=?", b.Parent.Target.Address.Instance)
		return err
	})
	if err == nil {
		s.publishCurrent(ctx)
	}
	return proof, err
}

func (s *Store) ReconcileMoved(ctx context.Context, peers MovedParentPeers) error {
	rows, err := s.db.QueryContext(ctx, retiredFamilyOrigins+" AND (m.cleaned=0 OR p.cleaned=0)")
	if err != nil {
		return err
	}
	var pending []api.ParentBinding
	var result error
	for rows.Next() {
		out, e := s.scanFamilyExit(rows)
		if e != nil {
			result = errors.Join(result, e)
			continue
		}
		pending = append(pending, out.Binding)
	}

	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, b := range pending {
		var proof api.MovedExit
		var err error
		if b.Parent.Target.Address.Host == s.host {
			proof, err = s.SettleMovedExit(ctx, b, peers)
		} else if peers == nil {
			err = ErrCloseUnavailable
		} else {
			proof, err = peers.SettleMovedExit(ctx, b)
		}
		if err == nil {
			if !proof.CanRetire || proof.ExitProof == "" || !sameParentValue(proof.Binding, b) {
				err = ErrFamilyChanged
			} else {
				err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
					if err := s.checkMutation(ctx, tx, b.Child.Incarnation); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, "UPDATE moved_parent SET cleaned=1 WHERE child=? AND revision=?", b.Child.Target.Address.Instance, b.Revision); err != nil {
						return err
					}
					_, err := tx.ExecContext(ctx, "UPDATE predecessor_parent SET cleaned=1 WHERE child=? AND edge_key=?", b.Child.Target.Address.Instance, b.Revision)
					return err
				})
			}
		}
		result = errors.Join(result, err)
	}
	return result
}
