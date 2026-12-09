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

// Resolve a local birth for navigation in the same snapshot that established
// the two live handles. Close and reparent still use their exact participants.
func (s *Store) projectCurrentBirthParents(ctx context.Context, tx *sql.Tx, current []api.CurrentRow) error {
	bySlot := make(map[api.RecoverySessionID]*api.CurrentRow, len(current))
	byInstance := make(map[api.InstanceID]*api.LiveTarget, len(current))
	for i := range current {
		row := &current[i]
		if row.State.Kind == "open" {
			bySlot[row.Slot.SessionID] = row
			target := row.State.Target
			byInstance[target.Address.Instance] = target
		}
	}
	unresolved := false
	for _, row := range bySlot {
		if p := row.Parent; p != nil && p.Address.Host == s.host {
			if live := byInstance[p.Address.Instance]; live == nil || *live != *p {
				row.Parent, row.ParentRevision, row.ParentUnresolved = nil, "", true
			}
		}
		unresolved = unresolved || row.ParentUnresolved
	}
	if !unresolved {
		return nil
	}
	if err := s.checkGate(ctx, tx, s.incarnation); err != nil {
		if errors.Is(err, ErrGated) {
			return nil
		}
		return err
	}
	// A reserved physical edge can have a fully confirmed logical pair when the
	// original child ended before physical settlement. Its receipt stays reserved.
	births, err := tx.QueryContext(ctx, `WITH births AS (
  SELECT b.*,i.recovery_slot AS child_slot,count(*) OVER (PARTITION BY i.recovery_slot) AS candidates
  FROM birth_admission b JOIN instance i ON i.id=b.child_instance
  WHERE b.parent_settled=0 AND b.phase IN ('opened','ended') AND i.recovery_slot IS NOT NULL)
  SELECT b.child_slot,b.parent_slot,b.id,b.request,e.parent FROM births b
  JOIN edge e ON e.admission=b.id AND e.request=b.request AND e.child_slot=b.child_slot
  JOIN instance original_parent ON original_parent.id=e.parent AND original_parent.recovery_slot=b.parent_slot
  WHERE b.candidates=1 AND b.child_slot!=b.parent_slot
   AND ((e.state='linked' AND e.child=b.child) OR (e.state='reserved' AND e.child IS NULL AND b.phase='ended'))
   AND NOT EXISTS(SELECT 1 FROM instance i WHERE i.recovery_slot=b.child_slot AND
     (EXISTS(SELECT 1 FROM moved_parent m WHERE m.child=i.id) OR EXISTS(SELECT 1 FROM predecessor_parent p WHERE p.child=i.id)))
   AND NOT EXISTS(SELECT 1 FROM instance i WHERE i.recovery_slot IN (b.child_slot,b.parent_slot) AND
     (EXISTS(SELECT 1 FROM participant p WHERE p.instance=i.id AND p.phase IN ('prepared','dispatching','unresolved')) OR
      EXISTS(SELECT 1 FROM parent_participant p WHERE p.instance=i.id AND p.phase IN ('prepared','applied'))))`)
	if err != nil {
		return err
	}
	defer births.Close()
	for births.Next() {
		var childSlot, parentSlot api.RecoverySessionID
		var id string
		var raw []byte
		var origin api.InstanceID
		if err := births.Scan(&childSlot, &parentSlot, &id, &raw, &origin); err != nil {
			return err
		}
		child, parent := bySlot[childSlot], bySlot[parentSlot]
		if child == nil || !child.ParentUnresolved || parent == nil {
			continue
		}
		var a api.ChildAdmission
		if err := json.Unmarshal(raw, &a); err != nil {
			return err
		}
		if !validAdmission(a) || a.ID != id || a.Parent.Address.Instance != origin || a.Parent.Address.Host != s.host || a.Parent.Address.Enrollment != s.enrollment ||
			a.DestinationHost != s.host || a.DestinationEnrollment != s.enrollment || a.ParentIncarnation != s.incarnation || a.Launch.Incarnation != s.incarnation {
			continue
		}
		child.Parent, child.ParentRevision, child.ParentUnresolved = parent.State.Target, id, false
	}
	return births.Err()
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
