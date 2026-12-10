package lifecycle

import (
	"context"
	"database/sql"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

var ErrCurrentChanged = errors.New("current inventory changed during observation")

type LiveRow struct {
	api.CurrentRow
	Target     api.LiveTarget
	Phase      string
	SessionID  api.RecoverySessionID
	UpdateOnly bool // refresh the exact binding without admitting a new instance
}

// ReconcileCurrentNative publishes exact observed rows from one uninterrupted
// sample. Absence from a sample supplies no exit proof.
func (s *Store) ReconcileCurrentNative(ctx context.Context, previous uint64, observations []LiveRow) error {
	err := closeTx(ctx, s.db, func(tx *sql.Tx) error {
		var revision uint64
		if err := tx.QueryRowContext(ctx, "SELECT view_revision FROM meta WHERE singleton=1").Scan(&revision); err != nil {
			return err
		}
		if revision != previous {
			return ErrCurrentChanged
		}
		if err := s.checkMutation(ctx, tx, s.incarnation); err != nil {
			return err
		}
		for _, row := range observations {
			binding, bindingErr := api.EncodeSessionBinding(row.Target.Binding)
			status, statusErr := api.EncodeJSON(row.Status)
			display, displayErr := api.EncodeJSON(row.Display)
			if err := errors.Join(bindingErr, statusErr, displayErr); err != nil {
				return err
			}
			observed := row.ObservedAt.UnixMilli()
			if _, err := tx.ExecContext(ctx, `UPDATE instance SET name=?,group_name=?,workspace=?,status=?,display=?,observed_at=?
				WHERE binding=? AND (phase='active' OR phase='closing' AND NOT ?) AND
				(name!=? OR group_name!=? OR workspace!=? OR status IS NOT ? OR display IS NOT ? OR observed_at<?)`,
				row.Name, row.Group, row.Workspace, status, display, observed, binding, row.UpdateOnly,
				row.Name, row.Group, row.Workspace, status, display, observed-30_000); err != nil {
				return err
			}
			if _, imported := row.Target.Binding.(api.ImportedBinding); !imported || row.UpdateOnly {
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO instance(id,phase,binding,name,group_name,workspace,status,display,observed_at)
				SELECT ?, 'active', ?, ?, ?, ?, ?, ?, ?
				WHERE NOT EXISTS(SELECT 1 FROM instance WHERE binding=?)
				ON CONFLICT DO NOTHING`, api.NewUUID(), binding, row.Name, row.Group, row.Workspace, status, display, observed, binding); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		s.publishCurrent(ctx)
	}
	return err
}

// RecordObservedExit records a native owner observation for one exact active
// binding. It never replaces a close receipt or retires a managed writer.
func (s *Store) RecordObservedExit(ctx context.Context, target api.LiveTarget, proof string) error {
	if target.Address.Host != s.host || target.Address.Enrollment != s.enrollment || proof == "" {
		return ErrBinding
	}
	if _, ok := target.BindingTarget(); !ok {
		return ErrBinding
	}
	binding, err := api.EncodeSessionBinding(target.Binding)
	if err != nil {
		return err
	}
	owned, ownedBinding := target.Binding.(api.OwnedBinding)
	writerExited := ownedBinding && proof == sessions.NativeOwnerWriterExitProof(owned)
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.checkMutation(ctx, tx, s.incarnation); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE instance SET phase='ended',exit_proof=?
			WHERE id=? AND phase='active' AND binding=?
			AND NOT EXISTS(SELECT 1 FROM writer_claim WHERE instance=? AND NOT (? AND provider='antigravity'))
			AND (? OR NOT EXISTS(SELECT 1 FROM native_first_input WHERE instance=? AND state IN ('waiting','unresolved')))
			AND NOT EXISTS(SELECT 1 FROM participant WHERE instance=? AND phase IN ('prepared','dispatching','unresolved'))
			AND NOT EXISTS(SELECT 1 FROM parent_participant WHERE instance=? AND phase IN ('prepared','applied'))`,
			proof, target.Address.Instance, binding, target.Address.Instance, writerExited,
			writerExited, target.Address.Instance, target.Address.Instance, target.Address.Instance)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count == 0 {
			return err
		}
		if writerExited {
			if _, err := tx.ExecContext(ctx, "DELETE FROM writer_claim WHERE instance=? AND provider='antigravity'", target.Address.Instance); err != nil {
				return err
			}
		}
		if err := settleEndedFirstInput(ctx, tx, target.Address.Instance); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "UPDATE birth_admission SET phase='ended' WHERE child_instance=? AND phase='opened'", target.Address.Instance)
		return err
	})
	if err == nil {
		s.publishCurrent(ctx)
	}
	return err
}
