package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"golang.org/x/sync/singleflight"
)

// A slow managed leaf can outlive its caller. Only observe its original key.
func (s *CloseService) reconcilePendingLeaves(ctx context.Context) error {
	incarnation := s.store.Incarnation()
	rows, err := s.store.db.QueryContext(ctx, `SELECT o.owner,o.id FROM operation o JOIN instance i ON i.id=o.instance
		WHERE o.incarnation=? AND o.kind='close' AND o.executor=? AND o.phase IN ('closing','unresolved') AND i.kind='managed'
		AND json_extract(CAST(o.request AS TEXT),'$.kind')='leaf'`,
		incarnation, hostCloseExecutor)
	if err != nil {
		return err
	}
	defer rows.Close()
	type leaf struct{ owner, id string }
	var pending []leaf
	for rows.Next() {
		var close leaf
		if err := rows.Scan(&close.owner, &close.id); err != nil {
			return err
		}
		pending = append(pending, close)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, close := range pending {
		wait, cancel := context.WithTimeout(ctx, time.Second)
		_, observeErr := s.Get(wait, close.owner, api.OperationKey{Incarnation: incarnation, ID: close.id})
		cancel()
		err = errors.Join(err, observeErr)
	}
	return err
}

// A fresh service after restart discovers confirmed root decisions from the store.
func (s *CloseService) reconcileFamilies(ctx context.Context) error {
	rows, err := s.store.db.QueryContext(ctx, `SELECT owner,receipt FROM operation
		WHERE incarnation=? AND kind='close' AND executor=? AND instance IS NULL
		AND (phase IN ('closing','unresolved') OR phase='closed' AND json_extract(CAST(receipt AS TEXT),'$.parentCleanup')='pending')`,
		s.store.Incarnation(), hostCloseExecutor)
	if err != nil {
		return err
	}
	defer rows.Close()
	type root struct {
		owner   string
		attempt api.CloseAttempt
	}
	var pending []root
	for rows.Next() {
		var r root
		var raw []byte
		if err := rows.Scan(&r.owner, &raw); err != nil {
			return err
		}
		var receipt api.LifecycleCloseResult
		if err := json.Unmarshal(raw, &receipt); err != nil {
			return err
		}
		if receipt.Attempt == nil {
			return ErrCloseConflict
		}
		r.attempt = *receipt.Attempt
		pending = append(pending, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, r := range pending {
		result := <-s.driveFamily(ctx, r.owner, r.attempt)
		err = errors.Join(err, result.Err)
	}
	return err
}

func (s *CloseService) driveFamily(ctx context.Context, owner string, a api.CloseAttempt) <-chan singleflight.Result {
	return s.families.DoChan(a.ID, func() (any, error) {
		return nil, s.reconcileFamily(ctx, owner, a)
	})
}

func (s *CloseService) putMember(ctx context.Context, a api.CloseAttempt, m api.CloseMember, action string) (r api.MemberReceipt, err error) {
	q := who(a, m)
	if s.local(m.Target.Address) {
		r, err = s.Participant(ctx, q, action)
	} else if s.peers != nil {
		r, err = s.peers.PutCloseParticipant(ctx, m.Target.Address, q, action)
	} else {
		err = ErrCloseUnavailable
	}
	if err == nil && (r.Participant != q || r.Historical) {
		err = ErrCloseConflict
	}
	return r, err
}

func (s *CloseService) reconcileFamily(ctx context.Context, owner string, a api.CloseAttempt) error {
	d, err := s.Decision(ctx, a)
	if err != nil || d.Historical || d.Decision == "abort" {
		return err
	}
	if d.Decision == "preparing" {
		for _, m := range d.Plan.Members {
			r, err := s.putMember(ctx, a, m, "prepare")
			if err != nil {
				return err
			}
			if r.Phase == "refused" {
				return s.decide(ctx, d, "abort")
			}
			if r.Phase != "prepared" {
				return ErrCloseConflict
			}
		}
		if err := s.decide(ctx, d, "commit"); err != nil {
			return err
		}
	}
	// Each owner independently verifies its children. An ambiguous participant
	// delivery is observed under its original key, never sent to the runtime again.
	seen := make([]api.MemberReceipt, len(d.Plan.Members))
	for i := len(seen) - 1; i >= 0; i-- {
		m := d.Plan.Members[i]
		r, err := s.memberStatus(ctx, a, m)
		if err == nil && r.Phase == "prepared" {
			r, err = s.putMember(ctx, a, m, "execute")
			if errors.Is(err, ErrFamilyPending) {
				r, err = s.memberStatus(ctx, a, m)
			}
		}
		if err == nil {
			seen[i] = r
		} else {
			seen[i] = api.MemberReceipt{Participant: who(a, m), Phase: "unavailable"}
		}
	}
	key := api.OperationKey{Incarnation: a.Plan.Incarnation, ID: a.ID}
	return closeTx(ctx, s.store.db, func(tx *sql.Tx) error {
		if err := s.store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		latest, err := readClose(tx.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, nil)
		if err != nil {
			return err
		}
		r := latest
		if latest.Phase == "closed" && latest.ParentCleanup != "pending" {
			return nil
		}
		complete := true
		r.ParentCleanup = ""
		for i := range seen {
			if len(latest.Members) == len(seen) {
				old := latest.Members[i]
				switch old.Phase {
				case "closed", "refused":
					if seen[i].Phase == old.Phase && !seen[i].Historical {
						old.ParentCleanup = seen[i].ParentCleanup
					}
					seen[i] = old
				default:
					if seen[i].Phase == "unavailable" && old.Effect != nil {
						seen[i] = old
					}
				}
			}
			if seen[i].ParentCleanup == "pending" {
				r.ParentCleanup = "pending"
			}
			if seen[i].Phase != "closed" {
				complete = false
			}
			switch seen[i].Phase {
			case "refused", "unresolved", "unavailable":
				r.Phase = "unresolved"
			}
		}
		r.Members = seen
		if complete {
			r.Phase = "closed"
		}
		return updateClose(ctx, tx, key, r)
	})
}
