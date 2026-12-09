package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func validAdmission(a api.ChildAdmission) bool {
	return api.ValidUUID(a.ID) && a.Parent.Valid() && api.ValidUUID(string(a.ParentIncarnation)) && (api.LiveAddress{Enrollment: a.DestinationEnrollment, Host: a.DestinationHost, Instance: a.Parent.Address.Instance}).Valid() && api.ValidUUID(string(a.Launch.Incarnation)) && api.ValidUUID(a.Launch.ID)
}

func readDisposition(row *sql.Row, a api.ChildAdmission, more ...any) (api.ChildDisposition, error) {
	d := api.ChildDisposition{Admission: a}
	var request, child []byte
	if err := row.Scan(append([]any{&request, &d.Phase, &child}, more...)...); err != nil {
		return d, err
	}
	b, err := api.EncodeJSON(a)
	if err != nil {
		return d, err
	}
	if !bytes.Equal(b, request) {
		return d, ErrCloseConflict
	}
	if len(child) > 0 {
		err = json.Unmarshal(child, &d.Child)
	}
	return d, err
}

const edgeStatus = `SELECT e.request,e.state,e.child,i.recovery_slot,e.child_slot
 FROM edge e JOIN instance i ON i.id=e.parent WHERE e.admission=? AND e.parent=?`
const birthStatus = `SELECT b.request,b.phase,b.child,b.parent_slot,i.recovery_slot
 FROM birth_admission b LEFT JOIN instance i ON i.id=b.child_instance WHERE b.id=?`

func readBirthEndpoints(row *sql.Row, a api.ChildAdmission) (api.ChildDisposition, error) {
	var parent, child sql.NullString
	d, err := readDisposition(row, a, &parent, &child)
	if err != nil {
		return d, err
	}
	if parent.Valid {
		d.ParentSession = &api.SessionAddress{Host: a.Parent.Address.Host, Enrollment: a.Parent.Address.Enrollment, SessionID: api.RecoverySessionID(parent.String)}
		if !d.ParentSession.Valid() {
			return d, ErrFamilyChanged
		}
	}
	if child.Valid {
		d.ChildSession = &api.SessionAddress{Host: a.DestinationHost, Enrollment: a.DestinationEnrollment, SessionID: api.RecoverySessionID(child.String)}
		if !d.ChildSession.Valid() {
			return d, ErrFamilyChanged
		}
	}
	return d, nil
}

func (s *CloseService) ReserveChild(ctx context.Context, a api.ChildAdmission) (d api.ChildDisposition, err error) {
	if !validAdmission(a) || !s.local(a.Parent.Address) {
		return d, ErrFamilyChanged
	}
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := checkRestoredPeer(ctx, tx, a.DestinationEnrollment, a.Launch.Incarnation); err != nil {
			return err
		}
		if err := s.Store.checkMutation(ctx, tx, a.ParentIncarnation); err != nil {
			return err
		}
		prior, err := readBirthEndpoints(tx.QueryRowContext(ctx, edgeStatus, a.ID, a.Parent.Address.Instance), a)
		if !errors.Is(err, sql.ErrNoRows) {
			d = prior
			return err
		}
		var binding []byte
		var phase string
		if err := tx.QueryRowContext(ctx, "SELECT binding,phase FROM instance WHERE id=?", a.Parent.Address.Instance).Scan(&binding, &phase); err != nil {
			return err
		}
		b, err := api.EncodeSessionBinding(a.Parent.Binding)
		if err != nil {
			return err
		}
		if phase != "active" || !bytes.Equal(binding, b) {
			return ErrFamilyChanged
		}
		if err := checkUnfenced(ctx, tx, a.Parent.Address.Instance); err != nil {
			return err
		}
		request, err := api.EncodeJSON(a)
		if err != nil {
			return err
		}
		if err := checkEarlierFamily(ctx, tx, a.Parent.Address.Instance); err != nil {
			if !errors.Is(err, ErrFamilyPending) {
				return err
			}
			if _, err = s.Store.familyMembership(ctx, tx, a.Parent); err != nil {
				return err
			}
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO edge(parent,admission,request,state) VALUES(?,?,?,'reserved')", a.Parent.Address.Instance, a.ID, request); err != nil {
			return err
		}
		d, err = readBirthEndpoints(tx.QueryRowContext(ctx, edgeStatus, a.ID, a.Parent.Address.Instance), a)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE instance SET family_revision=family_revision+1 WHERE id=?", a.Parent.Address.Instance)
		return err
	})
	return
}

func (s *CloseService) ChildStatus(ctx context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
	if !validAdmission(a) || !s.local(a.Parent.Address) {
		return api.ChildDisposition{}, ErrFamilyChanged
	}
	d, err := readBirthEndpoints(s.Store.db.QueryRowContext(ctx, edgeStatus, a.ID, a.Parent.Address.Instance), a)
	if err == nil {
		d.Historical, err = s.historical(ctx, a.ParentIncarnation)
	}
	return d, err
}

func (s *CloseService) BirthStatus(ctx context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
	if !validAdmission(a) || a.DestinationEnrollment != s.Enrollment || a.DestinationHost != s.Host {
		return api.ChildDisposition{}, ErrFamilyChanged
	}
	d, err := readBirthEndpoints(s.Store.db.QueryRowContext(ctx, birthStatus, a.ID), a)
	if err == nil {
		d.Historical, err = s.historical(ctx, a.Launch.Incarnation)
	}
	if err == nil && !d.Historical && (d.Phase == "opened" || d.Phase == "ended") && d.Child != nil {
		err = s.Store.db.QueryRowContext(ctx, canRetireFamilyInstance, d.Child.Address.Instance).Scan(&d.CanRetire)
	}
	return d, err
}

// bindBirth runs inside the launch transaction. A prior cancel is a permanent
// veto on an arriving reservation. Once dispatch won, cancel is observation only.
func bindBirth(ctx context.Context, tx *sql.Tx, a api.ChildAdmission, phase string, child *api.LiveTarget) error {
	if !validAdmission(a) {
		return ErrFamilyChanged
	}
	if err := checkRestoredPeer(ctx, tx, a.Parent.Address.Enrollment, a.ParentIncarnation); err != nil {
		return err
	}
	if child != nil && (!child.Valid() || child.Address.Enrollment != a.DestinationEnrollment || child.Address.Host != a.DestinationHost) {
		return ErrFamilyChanged
	}
	if (phase == "opened" || phase == "ended") && child == nil {
		return ErrFamilyChanged
	}
	req, err := api.EncodeJSON(a)
	if err != nil {
		return err
	}
	row := tx.QueryRowContext(ctx, "SELECT request,phase,child FROM birth_admission WHERE id=?", a.ID)
	d, err := readDisposition(row, a)
	if errors.Is(err, sql.ErrNoRows) {
		if phase != "reserved" && phase != "canceled" {
			return ErrFamilyChanged
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO birth_admission(id,launch,incarnation,request,phase) VALUES(?,?,?,?,?)", a.ID, a.Launch.ID, a.Launch.Incarnation, req, phase)
		return err
	}
	if err != nil {
		return err
	}
	if d.Phase == phase {
		if (child == nil) != (d.Child == nil) || child != nil && *child != *d.Child {
			return ErrCloseConflict
		}
		return nil
	}
	if d.Child != nil && (child == nil || *d.Child != *child) {
		return ErrCloseConflict
	}
	ok := false
	switch d.Phase {
	case "reserved":
		ok = phase == "dispatching" || phase == "canceled" || phase == "refused" || phase == "unresolved"
	case "dispatching", "unresolved":
		ok = phase == "unresolved" || phase == "opened" || phase == "ended" || phase == "refused" || phase == "released"
	case "opened":
		ok = phase == "ended"
	}
	if !ok {
		return ErrCloseConflict
	}
	var blob []byte
	if child != nil {
		blob, err = api.EncodeJSON(child)
		if err != nil {
			return err
		}
	}
	var instance any
	if child != nil {
		instance = child.Address.Instance
	}
	_, err = tx.ExecContext(ctx, "UPDATE birth_admission SET phase=?,child=?,child_instance=? WHERE id=?", phase, blob, instance, a.ID)
	return err
}

func (s *CloseService) CancelBirth(ctx context.Context, a api.ChildAdmission) (d api.ChildDisposition, err error) {
	if !validAdmission(a) || a.DestinationHost != s.Host || a.DestinationEnrollment != s.Enrollment {
		return d, ErrFamilyChanged
	}
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := checkRestoredPeer(ctx, tx, a.Parent.Address.Enrollment, a.ParentIncarnation); err != nil {
			return err
		}
		if err := s.Store.checkMutation(ctx, tx, a.Launch.Incarnation); err != nil {
			return err
		}
		prior, err := readDisposition(tx.QueryRowContext(ctx, "SELECT request,phase,child FROM birth_admission WHERE id=?", a.ID), a)
		if err == nil && prior.Phase != "reserved" {
			d = prior
			return nil
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := bindBirth(ctx, tx, a, "canceled", nil); err != nil {
			return err
		}
		d = api.ChildDisposition{Admission: a, Phase: "canceled"}
		receipt, err := api.EncodeJSON(api.LifecycleLaunchReceipt{Operation: a.Launch, Phase: api.LaunchCanceled, Admission: a.ID, Placement: &a})
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE instance SET phase='canceled' WHERE id=(
			SELECT instance FROM operation WHERE incarnation=? AND id=? AND kind='launch' AND phase='reserved'
		) AND phase='reserved'`, a.Launch.Incarnation, a.Launch.ID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE operation SET phase='canceled',revision=revision+1,receipt=?
			WHERE incarnation=? AND id=? AND kind='launch' AND phase='reserved'`, receipt, a.Launch.Incarnation, a.Launch.ID)
		return err
	})
	return
}

func (s *CloseService) FinishChild(ctx context.Context, a api.ChildAdmission) (d api.ChildDisposition, err error) {
	if !validAdmission(a) || !s.local(a.Parent.Address) {
		return d, ErrFamilyChanged
	}
	var proof api.ChildDisposition
	if a.DestinationHost == s.Host && a.DestinationEnrollment == s.Enrollment {
		proof, err = s.BirthStatus(ctx, a)
	} else if s.Peers != nil {
		proof, err = s.Peers.BirthStatus(ctx, a)
	} else {
		return d, ErrCloseUnavailable
	}
	if err != nil {
		return d, err
	}
	if proof.Historical || proof.Admission != a {
		return d, ErrFamilyChanged
	}
	var state string
	switch proof.Phase {
	case "opened", "ended":
		if proof.Child == nil || !proof.Child.Valid() || proof.Child.Address.Host != a.DestinationHost || proof.Child.Address.Enrollment != a.DestinationEnrollment {
			return d, ErrFamilyChanged
		}
		switch {
		case proof.CanRetire:
			state = "retired"
		case proof.Phase == "ended":
			// The owner can confirm the birth's logical addresses after a
			// process exit; only a terminal close can retire its physical edge.
			state = ""
		default:
			state = "linked"
		}
	case "canceled", "refused", "released":
		state = "canceled"
	default:
		return d, ErrFamilyPending
	}
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := checkRestoredPeer(ctx, tx, a.DestinationEnrollment, a.Launch.Incarnation); err != nil {
			return err
		}
		if err := s.Store.checkMutation(ctx, tx, a.ParentIncarnation); err != nil {
			return err
		}
		prior, err := readBirthEndpoints(tx.QueryRowContext(ctx, edgeStatus, a.ID, a.Parent.Address.Instance), a)
		if err != nil {
			return err
		}
		if prior.Child != nil && (proof.Child == nil || *prior.Child != *proof.Child) {
			return ErrFamilyChanged
		}
		if proof.ParentSession != nil && (prior.ParentSession == nil || *proof.ParentSession != *prior.ParentSession) {
			return ErrFamilyChanged
		}
		if proof.ChildSession != nil && (!proof.ChildSession.Valid() || proof.ChildSession.Host != a.DestinationHost || proof.ChildSession.Enrollment != a.DestinationEnrollment) {
			return ErrFamilyChanged
		}
		if prior.ChildSession != nil && (proof.ChildSession == nil || *prior.ChildSession != *proof.ChildSession) {
			return ErrFamilyChanged
		}
		transition := state != "" && prior.Phase != state
		if transition && prior.Phase != "reserved" && !(prior.Phase == "linked" && state == "retired") {
			return ErrFamilyChanged
		}
		// The physical disposition can already be linked, or remain pending after
		// process loss. Independently settle this owner's logical endpoint once.
		bindChild := prior.ChildSession == nil && prior.ParentSession != nil && proof.ChildSession != nil &&
			(prior.Phase == "reserved" || prior.Phase == "linked") && (state == "linked" || state == "")
		if !transition && !bindChild {
			d = prior
			return nil
		}
		if err := checkUnfenced(ctx, tx, a.Parent.Address.Instance); err != nil {
			return err
		}
		if bindChild {
			if _, err := tx.ExecContext(ctx, "UPDATE edge SET child_slot=? WHERE admission=? AND child_slot IS NULL", proof.ChildSession.SessionID, a.ID); err != nil {
				return err
			}
			prior.ChildSession = proof.ChildSession
		}
		if !transition {
			d = prior
			return nil
		}
		var child []byte
		if proof.Child != nil {
			child, err = api.EncodeJSON(proof.Child)
			if err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx, "UPDATE edge SET state=?,child=? WHERE admission=?", state, child, a.ID); err != nil {
			return err
		}
		d = prior
		d.Phase = state
		d.Child = proof.Child
		_, err = tx.ExecContext(ctx, "UPDATE instance SET family_revision=family_revision+1 WHERE id=?", a.Parent.Address.Instance)
		return err
	})
	if err == nil && state == "" {
		return d, ErrFamilyPending
	}
	if err == nil {
		s.Store.publishCurrent(ctx)
	}
	return
}

const canRetireFamilyInstance = "SELECT EXISTS(SELECT 1 FROM family_closed_instance WHERE instance=?)"

func settleLocalParent(ctx context.Context, tx *sql.Tx, child api.InstanceID) (bool, error) {
	// Moved edges have their own immutable disposition at the child. Background
	// settlement verifies the exact exit at the new parent, including loopback.
	var movedPending bool
	err := tx.QueryRowContext(ctx, "SELECT parent IS NOT NULL AND cleaned=0 FROM moved_parent WHERE child=?", child).Scan(&movedPending)
	if err == nil {
		return !movedPending, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	// Only a matching edge in this database proves the birth parent is local.
	var key, parent string
	err = tx.QueryRowContext(ctx, `SELECT e.admission,e.parent FROM edge e JOIN birth_admission b ON b.id=e.admission AND b.request=e.request WHERE b.child_instance=? AND b.phase='ended'
        UNION ALL SELECT e.admission,e.parent FROM edge e JOIN predecessor_parent p ON p.edge_key=e.admission WHERE p.child=? AND p.cleaned=0`, child, child).Scan(&key, &parent)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := checkUnfenced(ctx, tx, api.InstanceID(parent)); errors.Is(err, ErrFamilyPending) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	var closed bool
	if err := tx.QueryRowContext(ctx, canRetireFamilyInstance, child).Scan(&closed); err != nil || !closed {
		return false, err
	}
	res, err := tx.ExecContext(ctx, "UPDATE edge SET state='retired' WHERE admission=? AND state IN ('linked','reserved')", key)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 0 {
		if _, err := tx.ExecContext(ctx, "UPDATE instance SET family_revision=family_revision+1 WHERE id=?", parent); err != nil {
			return false, err
		}
	}
	if _, err = tx.ExecContext(ctx, "UPDATE predecessor_parent SET cleaned=1 WHERE child=? AND edge_key=?", child, key); err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, "UPDATE birth_admission SET parent_settled=1 WHERE child_instance=?", child)
	return err == nil, err
}

func (s *CloseService) parentCleanup(ctx context.Context, id api.InstanceID) (string, error) {
	var pending bool
	err := s.Store.db.QueryRowContext(ctx, `WITH members(id) AS (SELECT ? UNION SELECT i.id FROM instance i JOIN instance original ON original.id=? AND i.recovery_slot=original.recovery_slot)
	SELECT EXISTS(SELECT 1 FROM birth_admission WHERE child_instance IN members AND phase IN ('opened','ended') AND parent_settled=0)
	 OR EXISTS(SELECT 1 FROM predecessor_parent p WHERE p.child IN members AND p.cleaned=0)
	 OR EXISTS(SELECT 1 FROM moved_parent WHERE child IN members AND parent IS NOT NULL AND cleaned=0)`, id, id).Scan(&pending)
	if err != nil || pending {
		return "pending", err
	}
	return "", nil
}

type closeParentPeer interface {
	FinishChild(context.Context, api.ChildAdmission) (api.ChildDisposition, error)
}

// Reconcile the incoming birth using the original parent owner's settlement.
// A delayed reply cannot authorize another admission, child slot, or move.
func (s *CloseService) confirmBirthParent(ctx context.Context, a api.ChildAdmission, d api.ChildDisposition) error {
	if d.Historical || d.Admission != a {
		return ErrFamilyChanged
	}
	if d.Phase == "retired" {
		// Terminal settlement runs separately.
		return nil
	}
	if d.Phase != "reserved" && d.Phase != "linked" {
		return ErrFamilyChanged
	}
	if d.ParentSession == nil || d.ChildSession == nil {
		return ErrFamilyPending
	}
	if !d.ParentSession.Valid() || d.ParentSession.Host != a.Parent.Address.Host || d.ParentSession.Enrollment != a.Parent.Address.Enrollment {
		return ErrFamilyChanged
	}
	return closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := s.Store.checkMutation(ctx, tx, a.Launch.Incarnation); err != nil {
			return err
		}
		if err := checkRestoredPeer(ctx, tx, a.Parent.Address.Enrollment, a.ParentIncarnation); err != nil {
			return err
		}
		birth, err := readBirthEndpoints(tx.QueryRowContext(ctx, birthStatus, a.ID), a)
		if err != nil {
			return err
		}
		if birth.Child == nil || birth.ChildSession == nil || *birth.ChildSession != *d.ChildSession ||
			(d.Phase == "linked" && d.Child == nil) || (d.Child != nil && *birth.Child != *d.Child) ||
			(birth.ParentSession != nil && *birth.ParentSession != *d.ParentSession) {
			return ErrFamilyChanged
		}
		_, err = tx.ExecContext(ctx, `UPDATE birth_admission SET parent_slot=? WHERE id=? AND parent_slot IS NULL
   AND phase IN ('opened','ended') AND parent_settled=0 AND NOT EXISTS(SELECT 1 FROM moved_parent m WHERE m.child=birth_admission.child_instance)`, d.ParentSession.SessionID, a.ID)
		if err != nil {
			return err
		}
		var current bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM birth_admission WHERE id=? AND parent_settled=0 AND parent_slot=?)`, a.ID, d.ParentSession.SessionID).Scan(&current); err != nil {
			return err
		}
		if current {
			return confirmFamilyLink(ctx, tx, birth.ChildSession.SessionID, api.FamilyLink{Session: *d.ParentSession, Revision: a.ID})
		}
		return nil
	})
}

// Reconcile reacquires the owners' decisions after a restart or lost reply.
// Birth membership and terminal retirement have independent proof conditions.
func (s *CloseService) Reconcile(ctx context.Context) error {
	var held []api.MemberReceipt
	rows, err := s.Store.db.QueryContext(ctx, "SELECT receipt FROM participant WHERE phase='prepared'")
	if err != nil {
		return err
	}
	for rows.Next() {
		var b []byte
		var r api.MemberReceipt
		if err := rows.Scan(&b); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(b, &r); err != nil {
			rows.Close()
			return err
		}
		held = append(held, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var result error
	for _, r := range held {
		d, _, err := s.verifiedPlan(ctx, r.Participant)
		if err == nil && d.Decision == "abort" {
			_, err = s.Participant(ctx, r.Participant, "abort")
		}
		result = errors.Join(result, err)
	}
	// Both active births awaiting their reciprocal address and terminal births
	// awaiting retirement survive a lost client reply. Retry each at its owner.
	type pendingBirth struct {
		admission api.ChildAdmission
		closed    bool
	}
	var pending []pendingBirth
	rows, err = s.Store.db.QueryContext(ctx, `SELECT b.request,closed.instance IS NOT NULL
        FROM birth_admission b JOIN instance i ON i.id=b.child_instance
        LEFT JOIN family_closed_instance closed ON closed.instance=i.id
        WHERE b.phase IN ('opened','ended') AND b.parent_settled=0 AND
          (closed.instance IS NOT NULL OR ((b.parent_slot IS NULL OR EXISTS (SELECT 1 FROM recovery_session r WHERE r.id=i.recovery_slot AND r.family_edge='')) AND i.recovery_slot IS NOT NULL
           AND NOT EXISTS(SELECT 1 FROM moved_parent m WHERE m.child=i.id)))`)
	if err != nil {
		return errors.Join(result, err)
	}
	for rows.Next() {
		var b []byte
		var p pendingBirth
		if err := rows.Scan(&b, &p.closed); err != nil {
			rows.Close()
			return err
		}
		if err := json.Unmarshal(b, &p.admission); err != nil {
			rows.Close()
			return err
		}
		pending = append(pending, p)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, p := range pending {
		a := p.admission
		if a.Launch.Incarnation != s.Store.Incarnation() {
			continue
		}
		var d api.ChildDisposition
		if s.local(a.Parent.Address) {
			d, err = s.FinishChild(ctx, a)
		} else if peer, ok := s.Peers.(closeParentPeer); ok {
			d, err = peer.FinishChild(ctx, a)
		} else {
			err = ErrCloseUnavailable
		}
		if !p.closed {
			// A failed PUT can have committed. The direct read works for both
			// a withheld physical disposition and an interrupted remote reply.
			if err != nil && ctx.Err() == nil {
				if s.local(a.Parent.Address) {
					d, err = s.ChildStatus(ctx, a)
				} else if peer, ok := s.Peers.(interface {
					LifecycleParentStatus(context.Context, api.ChildAdmission) (api.ChildDisposition, error)
				}); ok {
					d, err = peer.LifecycleParentStatus(ctx, a)
				}
			}
			if err == nil {
				err = s.confirmBirthParent(ctx, a, d)
			}
			result = errors.Join(result, err)
			continue
		}
		if err == nil && !d.Historical && d.Admission == a && d.Phase == "retired" {
			err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
				if err := checkRestoredPeer(ctx, tx, a.Parent.Address.Enrollment, a.ParentIncarnation); err != nil {
					return err
				}
				if err := s.Store.checkMutation(ctx, tx, a.Launch.Incarnation); err != nil {
					return err
				}
				_, err := tx.ExecContext(ctx, "UPDATE birth_admission SET phase='ended',parent_settled=1 WHERE id=? AND phase IN ('opened','ended')", a.ID)
				return err
			})
		}
		result = errors.Join(result, err)
	}
	// A converted same-host child can finish while its parent is fenced.
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := s.Store.checkMutation(ctx, tx, s.Store.Incarnation()); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT p.child FROM predecessor_parent p JOIN instance i ON i.id=p.child JOIN edge e ON e.admission=p.edge_key WHERE i.id IN (SELECT instance FROM family_closed_instance) AND e.state='linked'`)
		if err != nil {
			return err
		}
		var children []api.InstanceID
		for rows.Next() {
			var id api.InstanceID
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			children = append(children, id)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, id := range children {
			if _, err := settleLocalParent(ctx, tx, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.Store.publishCurrent(ctx)
	}
	return errors.Join(result, err)
}
