package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// Membership identifies current adjacency. The endpoint is the particular
// live execution which this owner observed for the requested logical slot.
type FamilyMembership struct {
	Endpoint       api.ParentEndpoint
	Parent         *api.FamilyLink
	Revision       string
	Children       []api.FamilyLink
	FamilyRevision int64
}

func (s *Store) ResolveFamilySession(ctx context.Context, address api.SessionAddress) (out api.ParentEndpoint, err error) {
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.checkGate(ctx, tx, s.incarnation); err != nil {
			return err
		}
		out, err = s.resolveFamilySession(ctx, tx, address)
		return err
	})
	return
}

func (s *Store) resolveFamilySession(ctx context.Context, tx *sql.Tx, address api.SessionAddress) (out api.ParentEndpoint, err error) {
	if !address.Valid() || address.Host != s.host || address.Enrollment != s.enrollment {
		return out, ErrFamilyChanged
	}
	var binding []byte
	out.Target.Address.Host, out.Target.Address.Enrollment = s.host, s.enrollment
	out.SessionID, out.Incarnation = address.SessionID, s.incarnation
	err = tx.QueryRowContext(ctx, `SELECT i.id,i.binding FROM recovery_session r JOIN instance i ON i.id=r.instance AND i.recovery_slot=r.id
	WHERE r.id=? AND r.close_id IS NULL AND r.live_executor=? AND i.phase='active'`, address.SessionID, s.executor).Scan(&out.Target.Address.Instance, &binding)
	if errors.Is(err, sql.ErrNoRows) {
		return out, ErrFamilyPending
	}
	if err != nil {
		return out, err
	}
	out.Target.Binding, err = api.DecodeSessionBinding(binding)
	return out, err
}

func (s *Store) FamilyMembership(ctx context.Context, target api.LiveTarget) (out FamilyMembership, err error) {
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.checkGate(ctx, tx, s.incarnation); err != nil {
			return err
		}
		out, err = s.familyMembership(ctx, tx, target)
		return err
	})
	return
}

func (s *Store) familyMembership(ctx context.Context, tx *sql.Tx, target api.LiveTarget) (m FamilyMembership, err error) {
	if !target.Valid() || target.Address.Host != s.host || target.Address.Enrollment != s.enrollment {
		return m, ErrFamilyChanged
	}
	var slot api.RecoverySessionID
	var raw []byte
	err = tx.QueryRowContext(ctx, `SELECT r.id,r.family_parent,r.family_edge FROM instance i JOIN recovery_session r ON r.id=i.recovery_slot WHERE i.id=?`, target.Address.Instance).Scan(&slot, &raw, &m.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return m, ErrFamilyPending
	}
	if err != nil {
		return m, err
	}
	addr := api.SessionAddress{Host: s.host, Enrollment: s.enrollment, SessionID: slot}
	m.Endpoint, err = s.resolveFamilySession(ctx, tx, addr)
	if err != nil {
		return m, err
	}
	if m.Endpoint.Target != target {
		return m, ErrFamilyChanged
	}
	if err := checkUnfenced(ctx, tx, target.Address.Instance); err != nil {
		return m, err
	}
	if err = tx.QueryRowContext(ctx, "SELECT coalesce(sum(family_revision),0) FROM instance WHERE recovery_slot=?", slot).Scan(&m.FamilyRevision); err != nil {
		return m, err
	}
	if m.Revision == "" {
		// An old incoming half without a confirmed reciprocal address is held.
		var incoming bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM instance i WHERE i.recovery_slot=? AND (
		 EXISTS(SELECT 1 FROM birth_admission b WHERE b.child_instance=i.id AND b.phase IN ('opened','ended') AND b.parent_settled=0) OR
		 EXISTS(SELECT 1 FROM moved_parent p WHERE p.child=i.id) OR EXISTS(SELECT 1 FROM predecessor_parent p WHERE p.child=i.id)))`, slot).Scan(&incoming)
		if err != nil {
			return m, err
		}
		if incoming {
			return m, ErrFamilyPending
		}
		m.Revision = api.BaseParentRevision
	} else if raw != nil {
		parent := api.FamilyLink{Revision: m.Revision}
		if err = json.Unmarshal(raw, &parent.Session); err != nil {
			return m, err
		}
		if !parent.Session.Valid() || parent.Session == addr {
			return m, ErrFamilyChanged
		}
		m.Parent = &parent
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.admission,e.child_slot,
	 coalesce(json_extract(CAST(e.child AS TEXT),'$.address.host'),json_extract(CAST(e.request AS TEXT),'$.destinationHost'),''),
	 coalesce(json_extract(CAST(e.child AS TEXT),'$.address.enrollment'),json_extract(CAST(e.request AS TEXT),'$.destinationEnrollment'),'')
	 FROM edge e JOIN instance i ON i.id=e.parent WHERE i.recovery_slot=? AND e.state IN ('reserved','linked') ORDER BY e.admission`, slot)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	seen := map[api.SessionAddress]bool{}
	for rows.Next() {
		var link api.FamilyLink
		var child sql.NullString
		if err = rows.Scan(&link.Revision, &child, &link.Session.Host, &link.Session.Enrollment); err != nil {
			return m, err
		}
		link.Session.SessionID = api.RecoverySessionID(child.String)
		if !link.Session.Valid() {
			return m, ErrFamilyPending
		}
		if link.Session == addr || seen[link.Session] {
			return m, ErrFamilyChanged
		}
		seen[link.Session] = true
		m.Children = append(m.Children, link)
	}
	return m, rows.Err()
}

// Adopt only the reciprocal proof for the original edge. Retrying a delayed
// proof cannot replace a later move or resurrect an ended logical session.
func confirmFamilyLink(ctx context.Context, tx *sql.Tx, child api.RecoverySessionID, link api.FamilyLink) error {
	if !child.Valid() || !link.Session.Valid() || link.Revision == "" {
		return ErrFamilyChanged
	}
	raw, err := api.EncodeJSON(link.Session)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE recovery_session SET family_parent=?,family_edge=?,revision=revision+1
	WHERE id=? AND family_edge='' AND close_id IS NULL`, raw, link.Revision, child)
	if err != nil {
		return err
	}
	var confirmed bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM recovery_session WHERE id=? AND family_parent=? AND family_edge=? AND close_id IS NULL)`, child, raw, link.Revision).Scan(&confirmed)
	if err == nil && !confirmed {
		return ErrFamilyChanged
	}
	return err
}
