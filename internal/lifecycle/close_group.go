package lifecycle

import (
	"context"
	"database/sql"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// An explicit group request authorizes only the exact members the owners can
// prove. Discovery does not dispatch. Seal the plan and attempt together.
func (s *CloseService) putGroup(ctx context.Context, owner string, key api.OperationKey, cmd api.CloseCommand, request []byte) (r api.LifecycleCloseResult, err error) {
	prior, err := readClose(s.store.db.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, request)
	if err == nil {
		return s.Get(ctx, owner, key)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return prior, err
	}

	var root api.CloseMember
	err = closeTx(ctx, s.store.db, func(tx *sql.Tx) error {
		if err := s.store.checkGate(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		root, err = s.closeFamily(ctx, tx, *cmd.Target, false)
		return err
	})
	var plan api.ClosePlan
	switch {
	case errors.Is(err, ErrFamilyPending):
		r = api.LifecycleCloseResult{Phase: api.CloseRefused, Reason: "pending_family"}
	case errors.Is(err, ErrFamilyChanged), errors.Is(err, sql.ErrNoRows):
		r = api.LifecycleCloseResult{Phase: api.CloseRefused, Reason: "target_changed"}
	case err != nil:
		return r, err
	case s.runtime == nil:
		r = api.LifecycleCloseResult{Phase: api.CloseRefused, Reason: "runtime_unavailable"}
	default:
		root.Mode = cmd.Mode
		plan, err = s.preview(ctx, key, root, cmd.RunAs, true)
		if ctx.Err() != nil {
			return r, ctx.Err()
		}
		if err != nil {
			r = api.LifecycleCloseResult{Phase: api.CloseRefused, Reason: "family_unverifiable"}
		} else {
			attempt := api.CloseAttempt{Root: root.Target.Address, Plan: key, ID: key.ID, Digest: plan.Digest}
			r = api.LifecycleCloseResult{Phase: api.CloseClosing, Plan: &plan, Attempt: &attempt}
		}
	}
	r.Root = cmd.Target.Address

	replay := false
	err = closeTx(ctx, s.store.db, func(tx *sql.Tx) error {
		existing, err := readClose(tx.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, request)
		if !errors.Is(err, sql.ErrNoRows) {
			replay, r = true, existing
			return err
		}
		if err := s.store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		if err := insertClose(ctx, tx, key, owner, request, "", r); err != nil || r.Attempt == nil {
			return err
		}
		body, err := api.EncodeJSON(plan)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO close_plan(incarnation,id,plan) VALUES(?,?,?)", key.Incarnation, key.ID, body); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO close_attempt(plan_incarnation,plan,id,decision) VALUES(?,?,?,'preparing')", key.Incarnation, key.ID, key.ID)
		return err
	})
	if err != nil {
		return r, err
	}
	if replay {
		return s.Get(ctx, owner, key)
	}
	if r.Attempt != nil {
		return s.waitFamily(ctx, owner, key, r)
	}
	return r, nil
}
