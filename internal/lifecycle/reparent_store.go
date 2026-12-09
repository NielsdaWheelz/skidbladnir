package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// A grant remains occupied through participant release. Historical decisions
// and per-host receipts fence a delayed message even after the slot is reused.
const reparentSchema = `
CREATE TABLE IF NOT EXISTS parent_grant(
 op TEXT PRIMARY KEY, request BLOB NOT NULL, phase TEXT NOT NULL CHECK(phase IN ('checking','preparing','aborting','committing','releasing','aborted','done')), reason TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS active_parent_grant ON parent_grant((1)) WHERE phase NOT IN ('aborted','done');
CREATE TABLE IF NOT EXISTS parent_participant(
 op TEXT NOT NULL, instance TEXT NOT NULL, grant BLOB NOT NULL, phase TEXT NOT NULL CHECK(phase IN ('prepared','applied','released','aborted')), PRIMARY KEY(op,instance)
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS parent_participant_lock ON parent_participant(instance) WHERE phase IN ('prepared','applied');
CREATE TRIGGER IF NOT EXISTS parent_lock_insert AFTER INSERT ON parent_participant WHEN NEW.phase='prepared'
 BEGIN UPDATE meta SET view_revision=view_revision+1; END;
CREATE TRIGGER IF NOT EXISTS parent_lock_release AFTER UPDATE OF phase ON parent_participant WHEN OLD.phase!=NEW.phase AND NEW.phase IN ('released','aborted')
 BEGIN UPDATE meta SET view_revision=view_revision+1; END;
CREATE TABLE IF NOT EXISTS moved_parent(
 child TEXT PRIMARY KEY REFERENCES instance(id), child_endpoint BLOB NOT NULL, parent BLOB, revision TEXT NOT NULL, cleaned INTEGER NOT NULL DEFAULT 0 CHECK(cleaned IN (0,1))
) STRICT;
`

func readParent(ctx context.Context, tx *sql.Tx, child api.ParentEndpoint) (api.ParentBinding, error) {
	if err := checkEarlierFamily(ctx, tx, child.Target.Address.Instance); err != nil {
		return api.ParentBinding{}, err
	}
	b, err := registeredParent(ctx, tx, child)
	if err != nil || b.Parent == nil {
		return b, err
	}
	local, parent := child.Target.Address, b.Parent.Target.Address
	if parent.Host != local.Host || parent.Enrollment != local.Enrollment {
		return b, nil
	}
	var changed bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM instance i JOIN recovery_session r ON r.id=i.recovery_slot
	    WHERE i.id=? AND (r.instance IS NOT i.id OR (r.close_id IS NULL AND i.phase='ended')))`, parent.Instance).Scan(&changed)
	if err == nil && changed {
		return b, ErrFamilyPending
	}
	return b, err
}

// Admission, predecessor and move receipts retain the exact original target.
func registeredParent(ctx context.Context, tx *sql.Tx, child api.ParentEndpoint) (api.ParentBinding, error) {
	b := api.ParentBinding{Child: child, Revision: api.BaseParentRevision}
	var raw []byte
	err := tx.QueryRowContext(ctx, "SELECT parent, revision FROM moved_parent WHERE child=?", child.Target.Address.Instance).Scan(&raw, &b.Revision)
	if err == nil {
		if raw != nil {
			err = json.Unmarshal(raw, &b.Parent)
		}
		return b, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return b, err
	}
	err = tx.QueryRowContext(ctx, "SELECT request,id FROM birth_admission WHERE child_instance=? AND phase IN ('opened','ended')", child.Target.Address.Instance).Scan(&raw, &b.Revision)
	if err == nil {
		var a api.ChildAdmission
		if err = json.Unmarshal(raw, &a); err == nil {
			b.Parent = &api.ParentEndpoint{Target: a.Parent, Incarnation: a.ParentIncarnation}
		}
		return b, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return b, err
	}
	var original sql.NullString
	err = tx.QueryRowContext(ctx, "SELECT parent,edge_key,parent_incarnation FROM predecessor_parent WHERE child=?", child.Target.Address.Instance).Scan(&raw, &b.Revision, &original)
	if errors.Is(err, sql.ErrNoRows) {
		return b, nil
	}
	if err != nil {
		return b, err
	}
	var target api.LiveTarget
	if err = json.Unmarshal(raw, &target); err != nil {
		return b, err
	}
	inc := api.StoreIncarnation(original.String)
	if !api.ValidUUID(string(inc)) {
		return b, ErrFamilyChanged
	}
	b.Parent = &api.ParentEndpoint{Target: target, Incarnation: inc}
	return b, nil
}

func parentEndpointPhase(ctx context.Context, tx *sql.Tx, s *Store, p api.ParentEndpoint) (string, error) {
	if !p.Valid() || p.Target.Address.Host != s.host || p.Target.Address.Enrollment != s.enrollment || p.Incarnation != s.incarnation {
		return "", ErrFamilyChanged
	}
	raw, err := api.EncodeSessionBinding(p.Target.Binding)
	if err != nil {
		return "", err
	}
	var phase string
	err = tx.QueryRowContext(ctx, "SELECT phase FROM instance WHERE id=? AND binding=? AND (phase='active' OR (phase='ended' AND length(exit_proof)>0))", p.Target.Address.Instance, raw).Scan(&phase)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrFamilyChanged
	}
	return phase, err
}

func (s *Store) ReadParent(ctx context.Context, target api.LiveTarget) (b api.ParentBinding, err error) {
	p := api.ParentEndpoint{Target: target, Incarnation: s.incarnation}
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.checkGate(ctx, tx, p.Incarnation); err != nil {
			return err
		}
		phase, err := parentEndpointPhase(ctx, tx, s, p)
		if err != nil {
			return err
		}
		if err := checkUnfenced(ctx, tx, target.Address.Instance); err != nil {
			return err
		}
		var e error
		b, e = readParent(ctx, tx, p)
		b.Ended = phase == "ended"
		return e
	})
	return
}

func sameParentValue(a, b any) bool {
	left, le := api.EncodeJSON(a)
	right, re := api.EncodeJSON(b)
	return le == nil && re == nil && bytes.Equal(left, right)
}
