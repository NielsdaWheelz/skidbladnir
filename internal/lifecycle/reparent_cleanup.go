package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type MovedParentPeers interface {
	ReadMovedExit(context.Context, api.ParentEndpoint) (api.MovedExit, error)
	SettleMovedExit(context.Context, api.ParentBinding) (api.MovedExit, error)
}

func (s *Store) MovedExit(ctx context.Context, c api.ParentEndpoint) (api.MovedExit, error) {
	var out api.MovedExit
	if !c.Valid() || c.Target.Address.Host != s.host || c.Target.Address.Enrollment != s.enrollment || c.Incarnation != s.incarnation {
		return out, ErrIncarnation
	}
	want, err := api.EncodeSessionBinding(c.Target.Binding)
	if err != nil {
		return out, err
	}
	origin, err := api.EncodeJSON(c)
	if err != nil {
		return out, err
	}
	var p []byte
	err = s.db.QueryRowContext(ctx, `SELECT m.parent,m.revision,i.exit_proof FROM moved_parent m JOIN instance i ON i.id=m.child
		WHERE i.id=? AND i.binding=? AND m.child_endpoint=? AND (SELECT gated=0 AND incarnation=? AND NOT EXISTS(SELECT 1 FROM workspace_restore) FROM meta) AND i.phase='ended' AND length(i.exit_proof)>0 AND m.parent IS NOT NULL AND i.id IN (SELECT instance FROM family_closed_instance)`, c.Target.Address.Instance, want, origin, c.Incarnation).Scan(&p, &out.Binding.Revision, &out.ExitProof)
	out.Binding.Child = c
	if err == nil {
		err = json.Unmarshal(p, &out.Binding.Parent)
		out.CanRetire = err == nil
	}
	return out, err
}

// Retire only the exact moved edge proved ended by its child host.
func (s *Store) SettleMovedExit(ctx context.Context, b api.ParentBinding, peers MovedParentPeers) (api.MovedExit, error) {
	var proof api.MovedExit
	if b.Parent == nil || !b.Parent.Valid() || !b.Child.Valid() || b.Parent.Target.Address.Host != s.host || b.Parent.Target.Address.Enrollment != s.enrollment {
		return proof, ErrFamilyChanged
	}
	var err error
	if b.Child.Target.Address.Host == s.host {
		proof, err = s.MovedExit(ctx, b.Child)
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
		var request, child []byte
		if err := tx.QueryRowContext(ctx, "SELECT state,request,child FROM edge WHERE parent=? AND admission=?", b.Parent.Target.Address.Instance, b.Revision).Scan(&state, &request, &child); err != nil {
			return err
		}
		want, err := api.EncodeJSON(b.Child)
		if err != nil {
			return err
		}
		target, err := api.EncodeJSON(b.Child.Target)
		if err != nil {
			return err
		}
		if !bytes.Equal(want, request) || !bytes.Equal(target, child) {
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
	rows, err := s.db.QueryContext(ctx, `SELECT m.child_endpoint,m.parent,m.revision FROM moved_parent m JOIN instance i ON i.id=m.child
		WHERE i.id IN (SELECT instance FROM family_closed_instance) AND m.parent IS NOT NULL AND m.cleaned=0`)
	if err != nil {
		return err
	}
	var pending []api.ParentBinding
	for rows.Next() {
		b := api.ParentBinding{}
		var raw, pr []byte
		if err = rows.Scan(&raw, &pr, &b.Revision); err != nil {
			break
		}
		if err = json.Unmarshal(raw, &b.Child); err != nil {
			break
		}
		if err = json.Unmarshal(pr, &b.Parent); err != nil {
			break
		}
		pending = append(pending, b)
	}
	if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
		return err
	}
	var result error
	for _, b := range pending {
		var proof api.MovedExit
		var err error
		if b.Parent.Target.Address.Host == s.host {
			proof, err = s.SettleMovedExit(ctx, b, peers)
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
					_, err := tx.ExecContext(ctx, "UPDATE moved_parent SET cleaned=1 WHERE child=? AND revision=?", b.Child.Target.Address.Instance, b.Revision)
					return err
				})
			}
		}
		result = errors.Join(result, err)
	}
	return result
}
