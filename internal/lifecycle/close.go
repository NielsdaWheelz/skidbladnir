package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func validClose(c api.CloseCommand) bool {
	switch c.Kind {
	case api.CloseSingle:
		return c.Target != nil && c.Target.Valid() && closeMode(*c.Target) == "terminal" && c.Mode == "terminal" &&
			c.Pending == nil && c.Plan == "" && c.Digest == "" && c.RunAs != api.CloseSelectedLogin
	case api.CloseGroup:
		return c.Target != nil && c.Target.Valid() && validCloseMode(*c.Target, c.Mode) && c.Pending == nil && c.Plan == "" && c.Digest == ""
	case "leaf", "preview":
		return (c.Kind == "leaf" || c.RunAs == api.CloseSelectedLogin) &&
			c.Target != nil && c.Target.Valid() && validCloseMode(*c.Target, c.Mode) && c.Plan == "" && c.Digest == ""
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
	var executor sql.NullString
	if err = row.Scan(&kind, &who, &stored, &receipt, &executor); err != nil {
		return
	}
	if kind != "close" || who != owner || request != nil && !bytes.Equal(request, stored) {
		return r, ErrCloseConflict
	}
	if err = json.Unmarshal(receipt, &r); err != nil {
		return r, err
	}
	if executor.String != hostCloseExecutor {
		r.Historical = true
		if r.Phase == "closing" {
			r.Phase, r.Reason = "unresolved", "pre_cutover_unconfirmed"
		}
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

const closeQuery = "SELECT kind,owner,request,receipt,executor FROM operation WHERE incarnation=? AND id=?"

// Pre-cutover receipts lack this marker and cannot authorize new work or
// revoke a key in the new worker journal.
const hostCloseExecutor = "close/4"

func (s *CloseService) Get(ctx context.Context, owner string, key api.OperationKey) (api.LifecycleCloseResult, error) {
	r, err := readClose(s.store.db.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, nil)
	if errors.Is(err, ErrCloseConflict) && owner != "" {
		// An enrolled client can resume an already confirmed branch. The
		// operation's original device still owns all same-key PUTs.
		var original string
		if e := s.store.db.QueryRowContext(ctx, `SELECT owner FROM operation WHERE incarnation=? AND id=? AND kind='close' AND json_type(CAST(receipt AS TEXT),'$.attempt')='object'`, key.Incarnation, key.ID).Scan(&original); e == nil {
			owner = original
			r, err = readClose(s.store.db.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, nil)
		} else if !errors.Is(e, sql.ErrNoRows) {
			return r, e
		}
	}
	if err != nil {
		return r, err
	}
	r.Historical = r.Historical || key.Incarnation != s.store.Incarnation()
	if r.Historical {
		return r, nil
	}
	if r.ParentCleanup == "pending" && r.Attempt == nil {
		var id api.InstanceID
		if err := s.store.db.QueryRowContext(ctx, "SELECT instance FROM operation WHERE incarnation=? AND id=?", key.Incarnation, key.ID).Scan(&id); err != nil {
			return r, err
		}
		r.ParentCleanup, err = s.parentCleanup(ctx, id)
	}
	if err == nil && r.Reason != "checking_family" && r.Attempt == nil && (r.Phase == "closing" || r.Phase == "unresolved") {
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
	_, err = tx.ExecContext(ctx, "INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,revision,instance,receipt,executor) VALUES(?,?,?,'close',?,?,?,1,?,?,?)", key.Incarnation, key.ID, owner, request, []byte(closeDigest(request)), r.Phase, id, body, hostCloseExecutor)
	return err
}

func updateClose(ctx context.Context, tx *sql.Tx, key api.OperationKey, r api.LifecycleCloseResult) error {
	b, err := api.EncodeJSON(r)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "UPDATE operation SET phase=?,revision=revision+1,receipt=? WHERE incarnation=? AND id=? AND receipt IS NOT ?", r.Phase, b, key.Incarnation, key.ID, b)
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
	if cmd.Kind == api.CloseGroup {
		return s.putGroup(ctx, owner, key, cmd, request)
	}
	var preview *api.CloseMember
	var dispatch, replay, confirmedPreview bool
	defer func() {
		if dispatch {
			s.executing.CompareAndDelete(cmd.Target.Address.Instance, key)
		}
	}()
	var provider string
	err = closeTx(ctx, s.store.db, func(tx *sql.Tx) error {
		prior, err := readClose(tx.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, request)
		if !errors.Is(err, sql.ErrNoRows) {
			r = prior
			replay = err == nil
			if err == nil && r.Reason == "checking_family" && key.Incarnation == s.store.Incarnation() {
				if err := s.store.checkMutation(ctx, tx, key.Incarnation); err != nil {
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
		if err := s.store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		if cmd.Kind == "confirm" {
			r, confirmedPreview, err = s.confirm(ctx, tx, owner, key, cmd)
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
		node, err := s.closeFamily(ctx, tx, *cmd.Target, cmd.Kind != api.CloseSingle)
		switch {
		case errors.Is(err, ErrFamilyPending):
			r = api.LifecycleCloseResult{Phase: "refused", Reason: "pending_family"}
		case errors.Is(err, ErrFamilyChanged), errors.Is(err, sql.ErrNoRows):
			r = api.LifecycleCloseResult{Phase: "refused", Reason: "target_changed"}
		case err != nil:
			return err
		case cmd.Kind != api.CloseSingle && (cmd.Kind == "preview" || len(node.Membership.Children) > 0):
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
		case s.runtime == nil:
			r = api.LifecycleCloseResult{Phase: "refused", Reason: "runtime_unavailable"}
		default:
			provider, err = closeProvider(ctx, tx, *cmd.Target)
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
		s.store.publishCurrent(ctx)
	}
	if preview != nil {
		plan, previewErr := s.preview(ctx, key, *preview, cmd.RunAs, false)
		ctx = context.WithoutCancel(ctx)
		err = closeTx(ctx, s.store.db, func(tx *sql.Tx) error {
			prior, err := readClose(tx.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, request)
			if err != nil || prior.Reason != "checking_family" {
				r = prior
				return err
			}
			if err := s.store.checkMutation(ctx, tx, key.Incarnation); err != nil {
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
	if confirmedPreview {
		return s.waitFamily(ctx, owner, key, r)
	}
	if !dispatch {
		if replay {
			return s.Get(ctx, owner, key)
		}
		if cmd.Target != nil {
			r.Root = cmd.Target.Address
		}
		return r, nil
	}
	effect := s.dispatchClose(ctx, key, *cmd.Target, cmd.Mode, provider)
	ctx = context.WithoutCancel(ctx)
	err = closeTx(ctx, s.store.db, func(tx *sql.Tx) error {
		if err := s.store.checkMutation(ctx, tx, key.Incarnation); err != nil {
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
		result, err := finishEffect(ctx, tx, *cmd.Target, provider, effect)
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
		s.store.publishCurrent(ctx)
	}
	return
}

// The root already owns the operation. Maintenance resumes it after a disconnect.
func (s *CloseService) waitFamily(ctx context.Context, owner string, key api.OperationKey, r api.LifecycleCloseResult) (api.LifecycleCloseResult, error) {
	wait, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	select {
	case <-s.driveFamily(s.host, owner, *r.Attempt):
		return s.Get(ctx, owner, key)
	case <-wait.Done():
		return r, nil
	}
}

// Leaving the client does not cancel an already authorized dispatch. A slow
// effect still has a bounded foreground wait and keeps the original key.
func (s *CloseService) dispatchClose(ctx context.Context, key api.OperationKey, target api.LiveTarget, mode, provider string) api.CloseEffect {
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return s.runtime.CloseTarget(run, key, target, mode, provider, api.CloseSelectedLogin)
}

func provedTerminalClose(e api.CloseEffect) bool {
	return e.Phase == api.EffectUnresolved && e.Terminal == "outer_closed" && e.ExitProof != ""
}

func newCloseEvidence(ctx context.Context, tx *sql.Tx, target api.LiveTarget, prior *api.CloseEffect, next api.CloseEffect) (bool, error) {
	if prior == nil || !provedTerminalClose(*prior) {
		return prior == nil || *prior != next, nil
	}
	if next.Phase != api.EffectClosed || next.ExitProof == "" {
		return false, nil
	}
	if next.Writer == "provider_released" {
		return true, nil
	}
	// Only the retained imported shell can strengthen its original marker
	// with the observed exit of the exact pane root, without releasing a writer.
	b, ok := target.Binding.(api.ImportedBinding)
	if !ok || prior.Reason != "shell_exit_unconfirmed" || prior.Writer != "" ||
		next.Writer != "" || next.Terminal != "closed" || next.Interrupt != prior.Interrupt ||
		next.ExitProof != prior.ExitProof+"/"+strings.Replace(b.Birth, ".", "/", 1) {
		return false, nil
	}
	var free bool
	err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS(SELECT 1 FROM writer_claim WHERE instance=?)
		AND NOT EXISTS(SELECT 1 FROM native_first_input WHERE instance=? AND state='unresolved')`,
		target.Address.Instance, target.Address.Instance).Scan(&free)
	return free, err
}

func finishEffect(ctx context.Context, tx *sql.Tx, target api.LiveTarget, provider string, e api.CloseEffect) (api.LifecycleCloseResult, error) {
	id := target.Address.Instance
	binding, err := api.EncodeSessionBinding(target.Binding)
	if err != nil {
		return api.LifecycleCloseResult{}, err
	}
	var exact, pendingInput bool
	if err := tx.QueryRowContext(ctx, `SELECT binding IS ? AND phase IN ('closing','active','unresolved'),
		EXISTS(SELECT 1 FROM native_first_input WHERE instance=i.id AND state='unresolved') FROM instance i WHERE id=?`, binding, id).
		Scan(&exact, &pendingInput); err != nil {
		return api.LifecycleCloseResult{}, err
	}
	if !exact {
		e.Phase, e.Reason = "unresolved", "target_changed"
		return api.LifecycleCloseResult{Root: target.Address, Phase: api.CloseUnresolved, Effect: &e}, nil
	}
	if e.Phase == api.EffectPending {
		return api.LifecycleCloseResult{Root: target.Address, Phase: api.CloseClosing}, nil
	}
	needWriterExit := provider != "" || pendingInput
	switch e.Phase {
	case "closed":
		switch {
		case needWriterExit && e.Writer != "provider_released":
			e.Phase, e.Reason, e.ExitProof = "unresolved", "conversation_exit_unconfirmed", ""
		case e.ExitProof == "":
			e.Phase, e.Reason = "unresolved", "unverified_exit"
		}
	case "refused":
		if e.ExitProof != "" || e.Terminal != "" && e.Terminal != "not_sent" || e.Interrupt != "" && e.Interrupt != "not_sent" ||
			e.Writer != "" && e.Writer != "retirement_refused" {
			e.Phase, e.Reason = "unresolved", "effects_unconfirmed"
		}
	case "unresolved":
	default:
		e.Phase = "unresolved"
		e.Reason = "unverified_exit"
	}
	r := api.LifecycleCloseResult{Root: target.Address, Phase: api.ClosePhase(e.Phase), Effect: &e}
	switch {
	case e.Phase == "closed" || !needWriterExit && e.Phase == "unresolved" && e.Terminal == "observed_ended" && e.ExitProof != "":
		if _, err = tx.ExecContext(ctx, "UPDATE instance SET phase='ended',exit_proof=? WHERE id=?", e.ExitProof, id); err != nil {
			return r, err
		}
		if provider != "" {
			released, err := tx.ExecContext(ctx, "DELETE FROM writer_claim WHERE instance=? AND provider=?", id, provider)
			if err != nil {
				return r, err
			}
			n, err := released.RowsAffected()
			if err != nil || n != 1 {
				return r, errors.Join(err, ErrWriterClaim)
			}
		}
		if err := settleEndedFirstInput(ctx, tx, id); err != nil {
			return r, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE birth_admission SET phase='ended' WHERE child_instance=? AND phase='opened'", id); err != nil {
			return r, err
		}
		r.ParentCleanup, err = readParentCleanup(tx.QueryRowContext(ctx, parentCleanupQuery, id))
	case provedTerminalClose(e) && closeMode(target) == "terminal":
		// Hide the ended terminal without asserting writer exit or advancing a family.
		_, err = tx.ExecContext(ctx, "UPDATE instance SET phase='unresolved' WHERE id=? AND phase='closing'", id)
	case e.Phase == "refused":
		_, err = tx.ExecContext(ctx, "UPDATE instance SET phase='active' WHERE id=? AND phase='closing'", id)
	}
	return r, err
}

type closeWriterQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func closeProvider(ctx context.Context, q closeWriterQuery, t api.LiveTarget) (string, error) {
	var provider string
	b, ok := t.Binding.(api.ManagedBinding)
	if ok {
		err := q.QueryRowContext(ctx, "SELECT provider FROM writer_claim WHERE instance=? AND account=? AND conversation=?", t.Address.Instance, b.Account.Scope(), b.Conversation).Scan(&provider)
		return provider, err
	}
	err := q.QueryRowContext(ctx, "SELECT provider FROM writer_claim WHERE instance=?", t.Address.Instance).Scan(&provider)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return provider, err
}

func (s *CloseService) observeEffect(ctx context.Context, key api.OperationKey, target api.LiveTarget, mode string) (api.CloseEffect, string, bool) {
	if _, active := s.executing.Load(target.Address.Instance); active {
		return api.CloseEffect{}, "", false
	}
	if historical, err := s.historical(ctx, key.Incarnation); err != nil || historical {
		return api.CloseEffect{}, "", false
	}
	if s.runtime == nil {
		return api.CloseEffect{}, "", false
	}
	provider, err := closeProvider(ctx, s.store.db, target)
	if err != nil {
		return api.CloseEffect{}, "", false
	}
	effect, found := s.runtime.ObserveCloseTarget(ctx, key, target, mode, provider)
	return effect, provider, found
}

func (s *CloseService) observeLeaf(ctx context.Context, owner string, key api.OperationKey, prior api.LifecycleCloseResult) (api.LifecycleCloseResult, error) {
	var raw []byte
	if err := s.store.db.QueryRowContext(ctx, "SELECT request FROM operation WHERE incarnation=? AND id=?", key.Incarnation, key.ID).Scan(&raw); err != nil {
		return prior, err
	}
	var cmd api.CloseCommand
	if err := json.Unmarshal(raw, &cmd); err != nil {
		return prior, err
	}
	if cmd.Target == nil {
		return prior, nil
	}
	if _, active := s.executing.Load(cmd.Target.Address.Instance); active {
		return prior, nil
	}
	e, provider, ok := s.observeEffect(ctx, key, *cmd.Target, cmd.Mode)
	if !ok {
		if prior.Phase == "closing" {
			prior.Phase = "unresolved"
			prior.Reason = "dispatch_unconfirmed"
		}
		return prior, nil
	}
	err := closeTx(ctx, s.store.db, func(tx *sql.Tx) error {
		if err := s.store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		latest, err := readClose(tx.QueryRowContext(ctx, closeQuery, key.Incarnation, key.ID), owner, nil)
		if err != nil {
			return err
		}
		if latest.Phase != "closing" && latest.Phase != "unresolved" {
			prior = latest
			return nil
		}
		advance, err := newCloseEvidence(ctx, tx, *cmd.Target, latest.Effect, e)
		if err != nil {
			return err
		}
		if !advance {
			prior = latest
			return nil
		}
		prior, err = finishEffect(ctx, tx, *cmd.Target, provider, e)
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
		s.store.publishCurrent(ctx)
	}
	return prior, err
}

func advanceRecoveryClose(ctx context.Context, tx *sql.Tx, id api.InstanceID, key api.OperationKey, phase api.ClosePhase) error {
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
		if slot.Close == key && slot.MemberRoot == "" {
			return nil
		}
		return closeRecoverySession(ctx, tx, slot.RecoverySlotRef, key)
	}
	if slot.Close != key || slot.MemberRoot != "" {
		return nil
	}
	return restoreRefusedRecoveryClose(ctx, tx, slot.RecoverySlotRef, key)
}
