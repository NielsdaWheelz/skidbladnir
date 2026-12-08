package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// The enrolled hub serializes existing-edge changes. Birth can only add a
// fresh child, so an ancestry walk under this grant cannot be invalidated by a
// concurrent birth. No database transaction spans a network call.
type ReparentPeers interface {
	ReadLifecycleParent(context.Context, api.LiveTarget) (api.ParentBinding, error)
	DeliverReparent(context.Context, api.ReparentParticipant) (api.ReparentAck, error)
}

func (s *Store) ParentGrant(ctx context.Context, k api.OperationKey) (r api.ReparentReceipt, err error) {
	if !k.Valid() {
		return r, ErrFamilyChanged
	}
	r.Operation = k
	var data []byte
	err = s.db.QueryRowContext(ctx, "SELECT request,phase,reason,(SELECT incarnation!=? OR gated OR EXISTS(SELECT 1 FROM workspace_restore) FROM meta WHERE singleton=1) FROM parent_grant WHERE op=?", k.Incarnation, k.String()).Scan(&data, &r.Phase, &r.Reason, &r.Historical)
	if err == nil {
		err = json.Unmarshal(data, &r.Request)
		r.Hub = r.Request.Hub
		r.Historical = r.Historical || r.Hub != s.Capabilities()
	}
	return
}

func (s *Store) newGrant(ctx context.Context, k api.OperationKey, r api.ReparentRequest) error {
	if !k.Valid() || !r.Valid() || r.Hub != s.Capabilities() {
		return ErrFamilyChanged
	}
	request, err := api.EncodeJSON(r)
	if err != nil {
		return err
	}
	return closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := checkReparentParticipants(ctx, tx, r); err != nil {
			return err
		}
		if err := s.checkMutation(ctx, tx, k.Incarnation); err != nil {
			return err
		}
		var prior []byte
		err := tx.QueryRowContext(ctx, "SELECT request FROM parent_grant WHERE op=?", k.String()).Scan(&prior)
		if err == nil {
			if string(prior) != string(request) {
				return ErrCloseConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO parent_grant(op,request,phase) VALUES(?,?,'checking')", k.String(), request)
		if isUniqueConflict(err) {
			return ErrFamilyPending
		}
		return err
	})
}

func (s *Store) grantPhase(ctx context.Context, r api.ReparentReceipt, next, reason string) error {
	return closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := checkReparentParticipants(ctx, tx, r.Request); err != nil {
			return err
		}
		if err := s.checkMutation(ctx, tx, r.Operation.Incarnation); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE parent_grant SET phase=?,reason=? WHERE op=? AND phase=?", next, reason, r.Operation.String(), r.Phase)
		return err
	})
}

// Retry a named grant to continue it after a lost reply. A partition holds its
// current phase. Abort is possible only before the durable commit decision.
func (s *Store) RunReparent(ctx context.Context, k api.OperationKey, request api.ReparentRequest, peers ReparentPeers) (api.ReparentReceipt, error) {
	if err := s.newGrant(ctx, k, request); err != nil {
		return api.ReparentReceipt{}, err
	}
	return s.driveReparent(ctx, k, peers)
}

func (s *Store) AbortReparent(ctx context.Context, k api.OperationKey, r api.ReparentRequest, peers ReparentPeers) (api.ReparentReceipt, error) {
	if !k.Valid() || !r.Valid() || r.Hub != s.Capabilities() {
		return api.ReparentReceipt{}, ErrFamilyChanged
	}
	request, err := api.EncodeJSON(r)
	if err != nil {
		return api.ReparentReceipt{}, err
	}
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.checkMutation(ctx, tx, k.Incarnation); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO parent_grant(op,request,phase,reason) VALUES(?,?,'aborted','canceled')
			ON CONFLICT(op) DO NOTHING`, k.String(), request); err != nil {
			return err
		}
		var stored []byte
		if err := tx.QueryRowContext(ctx, "SELECT request FROM parent_grant WHERE op=?", k.String()).Scan(&stored); err != nil {
			return err
		}
		if string(stored) != string(request) {
			return ErrCloseConflict
		}
		_, err := tx.ExecContext(ctx, `UPDATE parent_grant
			SET phase=CASE phase WHEN 'checking' THEN 'aborted' ELSE 'aborting' END, reason='canceled'
			WHERE op=? AND phase IN ('checking','preparing')`, k.String())
		return err
	})
	if err != nil {
		return api.ReparentReceipt{}, err
	}
	return s.driveReparent(ctx, k, peers)
}

func (s *Store) driveReparent(ctx context.Context, k api.OperationKey, peers ReparentPeers) (api.ReparentReceipt, error) {
	for ctx.Err() == nil {
		r, err := s.ParentGrant(ctx, k)
		if err != nil {
			return r, err
		}
		if r.Historical {
			return r, ErrIncarnation
		}
		var next, reason, ack string
		switch r.Phase {
		case "done", "aborted":
			return r, nil
		case "checking":
			next = "preparing"
			// No participant has been contacted in this phase. In particular an
			// obsolete destination can be rejected without trying to release a
			// never-held fence on an unreachable incarnation.
			mismatch, err := checkParentPath(ctx, r.Request, peers)
			if err != nil {
				r.Reason = err.Error()
				return r, nil
			}
			if mismatch != "" {
				next, reason = "aborted", mismatch
			}
		case "preparing":
			ack, next = "prepared", "committing"
		case "committing":
			ack, next = "applied", "releasing"
		case "releasing":
			ack, next = "released", "done"
		case "aborting":
			ack, next, reason = "aborted", "aborted", r.Reason
		default:
			return r, ErrCloseConflict
		}
		if ack != "" {
			pending := ""
			for _, p := range r.Request.Members() {
				proof, err := peers.DeliverReparent(ctx, api.ReparentParticipant{Grant: r, Member: p})
				if err != nil {
					pending = "participant unavailable: " + p.Target.Address.Host
					continue
				}
				if proof.Member != p || proof.Operation != k {
					return r, ErrCloseConflict
				}
				if r.Phase == "preparing" && proof.Phase == "refused" {
					next, reason = "aborting", "exact family changed or busy"
					break
				}
				if proof.Phase != ack {
					return r, ErrCloseConflict
				}
			}
			if pending != "" && !(r.Phase == "preparing" && next == "aborting") {
				r.Reason = pending
				return r, nil
			}
		}
		if err := s.grantPhase(ctx, r, next, reason); err != nil {
			return r, err
		}
	}
	return api.ReparentReceipt{}, ctx.Err()
}

func (s *Store) ActiveReparent(ctx context.Context) (api.ReparentReceipt, error) {
	var id string
	if err := s.db.QueryRowContext(ctx, "SELECT op FROM parent_grant WHERE phase NOT IN ('done','aborted')").Scan(&id); err != nil {
		return api.ReparentReceipt{}, err
	}
	k, ok := api.ParseOperationKey(id)
	if !ok {
		return api.ReparentReceipt{}, ErrCloseConflict
	}
	return s.ParentGrant(ctx, k)
}

// Existing edges only move under the hub slot. Fresh births can extend the
// tree but cannot change one of these ancestors' parents.
func checkParentPath(ctx context.Context, r api.ReparentRequest, peers ReparentPeers) (string, error) {
	expected := r.Expected
	child, err := peers.ReadLifecycleParent(ctx, expected.Child.Target)
	if errors.Is(err, ErrFamilyChanged) {
		return "child changed", nil
	}
	if err != nil {
		return "", err
	}
	if !sameParentValue(child, expected) {
		return "child parent changed", nil
	}
	if prev := expected.Parent; prev != nil {
		record, err := peers.ReadLifecycleParent(ctx, prev.Target)
		if errors.Is(err, ErrFamilyChanged) {
			return "former parent changed", nil
		}
		if err != nil {
			return "", err
		}
		if record.Child != *prev {
			return "former parent changed", nil
		}
	}
	seen := map[api.LiveAddress]bool{expected.Child.Target.Address: true}
	for p := r.Next; p != nil; {
		if seen[p.Target.Address] {
			return "parent cycle", nil
		}
		seen[p.Target.Address] = true
		record, err := peers.ReadLifecycleParent(ctx, p.Target)
		if errors.Is(err, ErrFamilyChanged) {
			return "parent changed", nil
		}
		if err != nil {
			return "", err
		}
		if record.Child != *p || p == r.Next && record.Ended {
			return "parent changed", nil
		}
		p = record.Parent
	}
	return "", nil
}
