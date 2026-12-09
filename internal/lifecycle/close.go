package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func validClose(c api.CloseCommand) bool {
	switch c.Kind {
	case "leaf":
		return c.Target != nil && c.Target.Valid() && validCloseMode(*c.Target, c.Mode) && c.Plan == "" && c.Digest == ""
	case "confirm":
		return c.Target == nil && c.Mode == "" && api.ValidUUID(c.Plan) && api.ValidSHA256(c.Digest)
	case api.DiscardRecovery:
		return c.Pending != nil && c.Pending.Valid()
	}
	return false
}

func readClose(row *sql.Row, owner string, request []byte) (r api.LifecycleCloseResult, err error) {
	var stored, receipt []byte
	var kind, who string
	if err = row.Scan(&kind, &who, &stored, &receipt); err != nil {
		return
	}
	if kind != "close" || who != owner || request != nil && !bytes.Equal(request, stored) {
		return r, ErrCloseConflict
	}
	if err = json.Unmarshal(receipt, &r); err != nil {
		return r, err
	}
	if r.Attempt != nil {
		r.Root = r.Attempt.Root
	} else {
		var command api.CloseCommand
		if err = json.Unmarshal(stored, &command); err == nil && command.Target != nil {
			r.Root = command.Target.Address
		}
	}
	return r, err
}

const closeQuery = "SELECT kind,owner,request,receipt FROM operation WHERE incarnation=? AND id=?"

func (s *CloseService) Get(ctx context.Context, owner string, key api.OperationKey) (api.LifecycleCloseResult, error) {
	r, err := readClose(s.Store.db.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, nil)
	if errors.Is(err, ErrCloseConflict) && owner != "" {
		// An enrolled client can resume an already confirmed branch. The
		// operation's original device still owns all same-key PUTs.
		var original string
		if e := s.Store.db.QueryRowContext(ctx, `SELECT owner FROM operation WHERE incarnation=? AND id=? AND kind='close' AND json_type(CAST(receipt AS TEXT),'$.attempt')='object'`, key.Incarnation, key.ID).Scan(&original); e == nil {
			owner = original
			r, err = readClose(s.Store.db.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, nil)
		} else if !errors.Is(e, sql.ErrNoRows) {
			return r, e
		}
	}
	if err == nil && key.Incarnation == s.Store.Incarnation() && r.ParentCleanup == "pending" && r.Attempt == nil {
		var id api.InstanceID
		if err := s.Store.db.QueryRowContext(ctx, "SELECT instance FROM operation WHERE incarnation=? AND id=?", key.Incarnation, key.ID).Scan(&id); err != nil {
			return r, err
		}
		r.ParentCleanup, err = s.parentCleanup(ctx, id)
	}
	if err == nil && r.Attempt != nil && (r.Phase == "closing" || r.Phase == "unresolved" || r.ParentCleanup == "pending") && key.Incarnation == s.Store.Incarnation() {
		return s.progress(ctx, key, owner, r)
	}
	if err == nil && r.Reason != "checking_family" && r.Attempt == nil && (r.Phase == "closing" || r.Phase == "unresolved") && key.Incarnation == s.Store.Incarnation() {
		return s.observeLeaf(ctx, owner, key, r)
	}
	return r, err
}

func insertClose(ctx context.Context, tx *sql.Tx, key api.OperationKey, owner string, request []byte, instance api.InstanceID, r api.LifecycleCloseResult) error {
	body, err := api.EncodeJSON(r)
	if err != nil {
		return err
	}
	var id any
	if instance != "" {
		id = instance
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,revision,instance,receipt) VALUES(?,?,?,'close',?,?,?,1,?,?)", key.Incarnation, key.ID, owner, request, []byte(closeDigest(request)), r.Phase, id, body)
	return err
}

func updateClose(ctx context.Context, tx *sql.Tx, key api.OperationKey, r api.LifecycleCloseResult) error {
	b, err := api.EncodeJSON(r)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE operation SET phase=?,revision=revision+1,receipt=? WHERE incarnation=? AND id=?", r.Phase, b, key.Incarnation, key.ID)
	return err
}

func (s *CloseService) Put(ctx context.Context, owner string, key api.OperationKey, cmd api.CloseCommand) (r api.LifecycleCloseResult, err error) {
	if owner == "" || !key.Valid() || !validClose(cmd) {
		return r, ErrFamilyChanged
	}
	request, err := api.EncodeJSON(cmd)
	if err != nil {
		return r, err
	}
	var preview *api.CloseMember
	var dispatch, replay bool
	defer func() {
		if dispatch {
			s.executing.CompareAndDelete(cmd.Target.Address.Instance, key)
		}
	}()
	var provider string
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		prior, err := readClose(tx.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, request)
		if !errors.Is(err, sql.ErrNoRows) {
			r = prior
			replay = err == nil
			if err == nil && r.Reason == "checking_family" && key.Incarnation == s.Store.Incarnation() {
				if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
					return err
				}
				var snapshot []byte
				if err := tx.QueryRowContext(ctx, "SELECT permit FROM operation WHERE incarnation=? AND id=?", key.Incarnation, key.ID).Scan(&snapshot); err != nil {
					return err
				}
				return json.Unmarshal(snapshot, &preview)
			}
			return err
		}
		if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		if cmd.Kind == "confirm" {
			r, err = s.confirm(ctx, tx, key, cmd)
			if err != nil {
				return err
			}
			return insertClose(ctx, tx, key, owner, request, "", r)
		}
		if cmd.Pending != nil {
			r = api.LifecycleCloseResult{Phase: "closed", Reason: "recovery_discarded"}
			if err := insertClose(ctx, tx, key, owner, request, "", r); err != nil {
				return err
			}
			err := closeRecoverySession(ctx, tx, *cmd.Pending, key)
			if !errors.Is(err, errRecoverySessionChanged) {
				return err
			}
			r = api.LifecycleCloseResult{Phase: "refused", Reason: "recovery_changed_or_custody_unsettled"}
			return updateClose(ctx, tx, key, r)
		}
		id := cmd.Target.Address.Instance
		node, err := s.family(ctx, tx, *cmd.Target)
		if err == nil {
			err = checkUnfenced(ctx, tx, id)
		}
		switch {
		case errors.Is(err, ErrFamilyPending):
			r = api.LifecycleCloseResult{Phase: "refused", Reason: "pending_family"}
		case errors.Is(err, ErrFamilyChanged), errors.Is(err, sql.ErrNoRows):
			r = api.LifecycleCloseResult{Phase: "refused", Reason: "target_changed"}
		case err != nil:
			return err
		case len(node.Membership.Children) > 0:
			node.Mode = cmd.Mode
			preview = &node
			r = api.LifecycleCloseResult{Phase: "closing", Reason: "checking_family"}
			if err := insertClose(ctx, tx, key, owner, request, id, r); err != nil {
				return err
			}
			snapshot, err := api.EncodeJSON(node)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, "UPDATE operation SET permit=? WHERE incarnation=? AND id=?", snapshot, key.Incarnation, key.ID)
			return err
		case s.Runtime == nil:
			r = api.LifecycleCloseResult{Phase: "refused", Reason: "runtime_unavailable"}
		default:
			provider, err = closeProvider(ctx, tx, *cmd.Target)
			if errors.Is(err, errNativeCloseCustody) {
				r = api.LifecycleCloseResult{Phase: "refused", Effect: &api.CloseEffect{
					Phase: "refused", Reason: "native_drain_unverified", Terminal: "not_sent",
				}}
				break
			}
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE instance SET phase='closing' WHERE id=?", id); err != nil {
				return err
			}
			r = api.LifecycleCloseResult{Phase: "closing"}
			dispatch = true
			s.executing.Store(id, key)
		}
		// A stale or foreign id need not exist in the local store.
		if r.Phase == "refused" {
			id = ""
		}
		if err := insertClose(ctx, tx, key, owner, request, id, r); err != nil || !dispatch {
			return err
		}
		return advanceRecoveryClose(ctx, tx, id, key, "closing")
	})
	if err != nil {
		return r, err
	}
	if dispatch || cmd.Pending != nil && !replay {
		s.Store.publishCurrent(ctx)
	}
	if preview != nil {
		plan, previewErr := s.preview(ctx, key, *preview, cmd.RunAs)
		ctx = context.WithoutCancel(ctx)
		err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
			prior, err := readClose(tx.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, request)
			if err != nil || prior.Reason != "checking_family" {
				r = prior
				return err
			}
			if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
				return err
			}
			if previewErr != nil {
				r = api.LifecycleCloseResult{Phase: "refused", Reason: "family_unverifiable"}
				return updateClose(ctx, tx, key, r)
			}
			body, err := api.EncodeJSON(plan)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO close_plan(incarnation,id,plan) VALUES(?,?,?)", key.Incarnation, key.ID, body); err != nil {
				return err
			}
			r = api.LifecycleCloseResult{Phase: "needs_confirmation", Plan: &plan}
			return updateClose(ctx, tx, key, r)
		})
		return r, err
	}
	if !dispatch {
		if replay {
			return s.Get(ctx, owner, key)
		}
		return r, nil
	}
	effect := s.Runtime.CloseTarget(ctx, key, *cmd.Target, cmd.Mode, provider, cmd.RunAs)
	ctx = context.WithoutCancel(ctx)
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		latest, err := readClose(tx.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, nil)
		if err != nil {
			return err
		}
		if latest.Phase == "closed" || latest.Phase == "refused" {
			r = latest
			return nil
		}
		result, err := finishEffect(ctx, tx, *cmd.Target, effect)
		if err != nil {
			return err
		}
		r = result
		if err := updateClose(ctx, tx, key, r); err != nil {
			return err
		}
		return advanceRecoveryClose(ctx, tx, cmd.Target.Address.Instance, key, r.Phase)
	})
	if err == nil {
		s.Store.publishCurrent(ctx)
	}
	return
}

func finishEffect(ctx context.Context, tx *sql.Tx, target api.LiveTarget, e api.CloseEffect) (api.LifecycleCloseResult, error) {
	id := target.Address.Instance
	if e.Phase == "closed" && e.ExitProof == "" || e.Phase != "closed" && e.Phase != "refused" && e.Phase != "unresolved" {
		e.Phase = "unresolved"
		e.Reason = "unverified_exit"
	}
	r := api.LifecycleCloseResult{Phase: e.Phase, Effect: &e}
	var err error
	switch {
	case e.Phase == "closed" || e.Phase == "unresolved" && e.Terminal == "observed_ended" && e.ExitProof != "":
		if _, err = tx.ExecContext(ctx, "UPDATE instance SET phase='ended',exit_proof=? WHERE id=?", e.ExitProof, id); err != nil {
			return r, err
		}
		if _, managed := target.Binding.(api.ManagedBinding); managed {
			if _, err = tx.ExecContext(ctx, "DELETE FROM writer_claim WHERE instance=?", id); err != nil {
				return r, err
			}
		}
		res, err := tx.ExecContext(ctx, "UPDATE birth_admission SET phase='ended' WHERE child_instance=? AND phase='opened'", id)
		if err != nil {
			return r, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return r, err
		}
		var historical bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM predecessor_parent WHERE child=?) OR EXISTS(SELECT 1 FROM moved_parent WHERE child=? AND parent IS NOT NULL)", id, id).Scan(&historical); err != nil {
			return r, err
		}
		if n > 0 || historical {
			settled, err := settleLocalParent(ctx, tx, id)
			if err != nil {
				return r, err
			}
			if !settled {
				r.ParentCleanup = "pending"
			}
		}
	case e.Phase == "refused" || e.Phase == "unresolved" && e.Terminal == "not_sent" && e.Interrupt == "written":
		_, err = tx.ExecContext(ctx, "UPDATE instance SET phase='active' WHERE id=?", id)
	}
	return r, err
}

var errNativeCloseCustody = fmt.Errorf("%w: native provider writer exit cannot be proved by terminal close", ErrFamilyPending)

func closeProvider(ctx context.Context, tx *sql.Tx, t api.LiveTarget) (string, error) {
	b, ok := t.Binding.(api.ManagedBinding)
	if !ok {
		// A native job can survive losing its terminal. The provider claim
		// must not be released solely because its pane or raw server exited.
		var held bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM writer_claim WHERE instance=?)", t.Address.Instance).Scan(&held); err != nil {
			return "", err
		}
		if held {
			return "", errNativeCloseCustody
		}
		return "", nil
	}
	var provider string
	err := tx.QueryRowContext(ctx, "SELECT provider FROM writer_claim WHERE instance=? AND account=? AND conversation=?", t.Address.Instance, b.Account.Scope(), b.Conversation).Scan(&provider)
	return provider, err
}

type closeObserver interface {
	ObserveCloseTarget(context.Context, api.OperationKey, api.LiveTarget, string, string) (api.CloseEffect, bool)
}

func (s *CloseService) observeEffect(ctx context.Context, key api.OperationKey, target api.LiveTarget, mode string) (api.CloseEffect, bool) {
	if _, active := s.executing.Load(target.Address.Instance); active {
		return api.CloseEffect{}, false
	}
	if historical, err := s.historical(ctx, key.Incarnation); err != nil || historical {
		return api.CloseEffect{}, false
	}
	observer, ok := s.Runtime.(closeObserver)
	if !ok {
		return api.CloseEffect{}, false
	}
	var provider string
	if b, ok := target.Binding.(api.ManagedBinding); ok {
		err := s.Store.db.QueryRowContext(ctx, "SELECT provider FROM writer_claim WHERE instance=? AND account=? AND conversation=?", target.Address.Instance, b.Account.Scope(), b.Conversation).Scan(&provider)
		if err != nil {
			return api.CloseEffect{}, false
		}
	}
	return observer.ObserveCloseTarget(ctx, key, target, mode, provider)
}

func (s *CloseService) observeLeaf(ctx context.Context, owner string, key api.OperationKey, prior api.LifecycleCloseResult) (api.LifecycleCloseResult, error) {
	var raw []byte
	if err := s.Store.db.QueryRowContext(ctx, "SELECT request FROM operation WHERE incarnation=? AND id=?", key.Incarnation, key.ID).Scan(&raw); err != nil {
		return prior, err
	}
	var cmd api.CloseCommand
	if err := json.Unmarshal(raw, &cmd); err != nil {
		return prior, err
	}
	if cmd.Target == nil || prior.Effect != nil && (prior.Effect.Terminal == "observed_ended" || prior.Effect.Terminal == "not_sent" && prior.Effect.Interrupt == "written") {
		return prior, nil
	}
	e, ok := s.observeEffect(ctx, key, *cmd.Target, cmd.Mode)
	if !ok {
		if prior.Phase == "closing" {
			prior.Phase = "unresolved"
			prior.Reason = "dispatch_unconfirmed"
		}
		return prior, nil
	}
	err := closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		latest, err := readClose(tx.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, nil)
		if err != nil {
			return err
		}
		if latest.Effect != nil && *latest.Effect == e || latest.Phase != "closing" && latest.Phase != "unresolved" {
			prior = latest
			return nil
		}
		prior, err = finishEffect(ctx, tx, *cmd.Target, e)
		if err != nil {
			return err
		}
		if err := updateClose(ctx, tx, key, prior); err != nil {
			return err
		}
		return advanceRecoveryClose(ctx, tx, cmd.Target.Address.Instance, key, prior.Phase)
	})
	if errors.Is(err, ErrGated) {
		return prior, nil
	}
	if err == nil {
		s.Store.publishCurrent(ctx)
	}
	return prior, err
}

func advanceRecoveryClose(ctx context.Context, tx *sql.Tx, id api.InstanceID, key api.OperationKey, phase string) error {
	if phase != "closing" && phase != "refused" {
		return nil
	}
	slot, err := scanRecoverySession(tx.QueryRowContext(ctx, selectRecoverySession+" WHERE instance=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if phase == "closing" {
		return closeRecoverySession(ctx, tx, slot.RecoverySlotRef, key)
	}
	if slot.Close != key || slot.MemberRoot != "" {
		return nil
	}
	return restoreRefusedRecoveryClose(ctx, tx, slot.RecoverySlotRef, key)
}
