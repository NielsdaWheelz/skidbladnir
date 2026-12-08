package lifecycle

import (
	"context"
	"database/sql"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// Refresh the root's copy from exact participant receipts. Missing answers do
// not erase evidence. After restore these old operation keys are read-only.
func (s *CloseService) progress(ctx context.Context, key api.OperationKey, owner string, prior api.LifecycleCloseResult) (api.LifecycleCloseResult, error) {
	a := *prior.Attempt
	d, err := s.Decision(ctx, a)
	if err != nil {
		return prior, err
	}
	if d.Decision != "commit" {
		return prior, nil
	}
	seen := make([]api.MemberReceipt, len(d.Plan.Members))
	for i, m := range d.Plan.Members {
		r, err := s.memberStatus(ctx, a, m)
		if err == nil {
			seen[i] = r
		} else {
			seen[i] = api.MemberReceipt{Participant: who(a, m), Phase: "unavailable"}
		}
	}
	var r api.LifecycleCloseResult
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		latest, err := readClose(tx.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, nil)
		if err != nil {
			return err
		}
		r = latest
		if latest.Phase == "closed" && latest.ParentCleanup != "pending" {
			return nil
		}
		complete := true
		r.Phase = "closing"
		r.ParentCleanup = ""
		for i := range seen {
			if len(latest.Members) == len(seen) {
				old := latest.Members[i]
				switch old.Phase {
				case "closed", "refused", "observed_ended", "partial":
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
			case "refused", "unresolved", "unavailable", "observed_ended", "partial":
				r.Phase = "unresolved"
			}
		}
		r.Members = seen
		if complete {
			r.Phase = "closed"
		}
		return updateClose(ctx, tx, key, r)
	})
	if errors.Is(err, ErrGated) || errors.Is(err, ErrIncarnation) {
		return prior, nil
	}
	return r, err
}
