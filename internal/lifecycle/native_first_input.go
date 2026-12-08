package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

const nativeFirstInputSchema = `
CREATE TABLE IF NOT EXISTS native_first_input (
 incarnation TEXT NOT NULL,id TEXT NOT NULL,instance TEXT NOT NULL UNIQUE REFERENCES instance(id),
 owner TEXT NOT NULL,target BLOB NOT NULL,digest TEXT NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('waiting','unresolved','accepted','refused')),
 origin BLOB,thread TEXT NOT NULL DEFAULT '',saved_scope TEXT NOT NULL DEFAULT '',reason TEXT NOT NULL DEFAULT '',
 released INTEGER NOT NULL DEFAULT 0 CHECK(released IN (0,1)),
 CHECK((state IN ('unresolved','accepted')) = (origin IS NOT NULL)),
 CHECK(state!='accepted' OR (thread!='' AND saved_scope!='')),
 CHECK(released=0 OR state IN ('accepted','refused')),
 PRIMARY KEY(incarnation,id)
) STRICT;
`

type NativeFirstInputRuntime interface {
	SendNativeFirstInput(context.Context, api.LiveTarget, api.OperationKey, string, func(sessions.NativeFirstInputOrigin) error) (bool, error)
	ObserveNativeFirstInput(context.Context, api.LiveTarget, sessions.NativeFirstInputOrigin, string, string) (string, agynative.FirstInputProof)
	BindNativeFirstInput(context.Context, api.LiveTarget, api.OperationKey, sessions.NativeFirstInputOrigin, api.AgentConversation) error
	ReleaseNativeFirstInput(context.Context, api.LiveTarget, api.OperationKey) error
}

type NativeFirstInputService struct {
	Store   *Store
	Runtime NativeFirstInputRuntime
}

var errNativeInputClaimed = errors.New("native first input already claimed")

func settleEndedFirstInput(ctx context.Context, tx *sql.Tx, id api.InstanceID) error {
	_, err := tx.ExecContext(ctx, `UPDATE native_first_input SET
		state=CASE WHEN state='waiting' THEN 'refused' ELSE state END,
		reason=CASE WHEN state='waiting' THEN 'session_closed_before_input' ELSE reason END,
		released=1 WHERE instance=? AND state IN ('waiting','accepted')`, id)
	return err
}

func (s NativeFirstInputService) Put(ctx context.Context, owner string, key api.OperationKey, target api.LiveTarget, text string) (api.NativeFirstInputReceipt, error) {
	bound, ok := target.Binding.(api.OwnedBinding)
	if !ok || !key.Valid() || !target.Valid() || owner == "" || target.Address != (api.LiveAddress{Host: s.Store.host, Enrollment: s.Store.enrollment, Instance: target.Address.Instance}) || !api.ValidTerminalText(text) {
		return api.NativeFirstInputReceipt{}, ErrLaunchCommand
	}
	address, err := api.EncodeJSON(target)
	if err != nil {
		return api.NativeFirstInputReceipt{}, err
	}
	digest := api.BriefSHA256(text)
	state := api.NativeInputWaiting
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		var selected, previousDigest string
		var previousTarget []byte
		err := tx.QueryRowContext(ctx, "SELECT owner,target,digest,state FROM native_first_input WHERE incarnation=? AND id=?", key.Incarnation, key.ID).
			Scan(&selected, &previousTarget, &previousDigest, &state)
		if err == nil {
			if selected != owner {
				return ErrLaunchOwner
			}
			if !bytes.Equal(previousTarget, address) || previousDigest != digest {
				return ErrLaunchConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
			return err
		}
		var encoded []byte
		err = tx.QueryRowContext(ctx, `SELECT o.owner,o.receipt FROM operation o JOIN instance i ON i.id=o.instance
			WHERE o.kind='launch' AND o.phase='opened' AND o.incarnation=? AND i.id=? AND i.runtime_birth=?`,
			key.Incarnation, target.Address.Instance, bound.Generation).Scan(&selected, &encoded)
		if err != nil {
			return err
		}
		if selected != owner {
			return ErrLaunchOwner
		}
		var launch api.LifecycleLaunchReceipt
		if json.Unmarshal(encoded, &launch) != nil || launch.Target == nil || *launch.Target != target ||
			launch.Effects == nil || launch.Effects.LaunchID != bound.Generation || launch.Effects.FirstInputID != key.ID {
			return ErrBinding
		}
		var reason string
		if !api.ValidNativeFirstInputText(text) {
			reason = api.NativeBriefRefusal(text)
			state = api.NativeInputRefused
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO native_first_input(incarnation,id,instance,owner,target,digest,state,reason) VALUES(?,?,?,?,?,?,?,?)`,
			key.Incarnation, key.ID, target.Address.Instance, owner, address, digest, state, reason)
		return err
	})
	if err != nil {
		return api.NativeFirstInputReceipt{}, err
	}
	if state != api.NativeInputWaiting {
		return s.Get(ctx, owner, key, target)
	}
	binding, err := api.EncodeSessionBinding(bound)
	if err != nil {
		return api.NativeFirstInputReceipt{}, err
	}
	claimed := false
	_, err = s.Runtime.SendNativeFirstInput(ctx, target, key, text, func(origin sessions.NativeFirstInputOrigin) error {
		encoded, err := json.Marshal(origin)
		if err != nil {
			return err
		}
		err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
			if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `UPDATE native_first_input SET state='unresolved',origin=? WHERE incarnation=? AND id=? AND state='waiting'
				AND EXISTS(SELECT 1 FROM instance WHERE id=? AND binding=? AND phase='active')`, encoded, key.Incarnation, key.ID, target.Address.Instance, binding)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err == nil && n != 1 {
				return errNativeInputClaimed
			}
			return err
		})
		claimed = err == nil
		return err
	})
	settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	var refusedFrom api.NativeFirstInputState
	var refusal string
	if !claimed && errors.Is(err, sessions.ErrTerminalTargetChanged) {
		refusedFrom, refusal = api.NativeInputWaiting, "target_unverified"
	} else if !claimed && errors.Is(err, sessions.ErrNativeSettingsChanged) {
		refusedFrom, refusal = api.NativeInputWaiting, "native_settings_changed"
	} else if claimed && errors.Is(err, sessions.ErrNativeFirstInputNotSent) {
		refusedFrom, refusal = api.NativeInputUnresolved, "terminal_input_blocked"
	}
	if refusal != "" {
		if _, err := s.Store.db.ExecContext(settle, `UPDATE native_first_input SET state='refused',reason=?,origin=NULL
			WHERE incarnation=? AND id=? AND state=? AND thread='' AND reason=''`, refusal, key.Incarnation, key.ID, refusedFrom); err != nil {
			return api.NativeFirstInputReceipt{}, err
		}
	}
	if errors.Is(err, ErrGated) || errors.Is(err, ErrIncarnation) {
		return api.NativeFirstInputReceipt{}, err
	}
	return s.Get(settle, owner, key, target)
}

// Reconcile uses the existing host refresh, including after a gateway restart.
// A lost client must never keep a proved first-input terminal held.
func (s NativeFirstInputService) Reconcile(ctx context.Context) error {
	read, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	rows, err := s.Store.db.QueryContext(read, `SELECT f.id,f.owner,f.target FROM native_first_input f JOIN instance i ON i.id=f.instance
		WHERE f.incarnation=? AND f.released=0 AND
		(f.state='accepted' OR i.phase='active' AND (f.state='refused' OR f.state='unresolved' AND f.reason=''))`, s.Store.incarnation)
	if err != nil {
		return err
	}
	defer rows.Close()
	type pendingInput struct {
		id, owner string
		target    api.LiveTarget
	}
	var pending []pendingInput
	for rows.Next() {
		var row pendingInput
		var encoded []byte
		if err := rows.Scan(&row.id, &row.owner, &encoded); err != nil {
			return err
		}
		if err := json.Unmarshal(encoded, &row.target); err != nil {
			return err
		}
		pending = append(pending, row)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, row := range pending {
		observe, cancel := context.WithTimeout(ctx, time.Second)
		_, observed := s.Get(observe, row.owner, api.OperationKey{Incarnation: s.Store.incarnation, ID: row.id}, row.target)
		cancel()
		err = errors.Join(err, observed)
	}
	return err
}

func (s NativeFirstInputService) Get(ctx context.Context, owner string, key api.OperationKey, target api.LiveTarget) (api.NativeFirstInputReceipt, error) {
	r := api.NativeFirstInputReceipt{InputID: key.ID}
	var selected, savedScope string
	var encodedTarget, encodedOrigin []byte
	var released bool
	err := s.Store.db.QueryRowContext(ctx, `SELECT owner,target,digest,state,origin,thread,saved_scope,reason,released FROM native_first_input WHERE incarnation=? AND id=?`, key.Incarnation, key.ID).
		Scan(&selected, &encodedTarget, &r.SHA256, &r.State, &encodedOrigin, &r.ConversationID, &savedScope, &r.Reason, &released)
	if err != nil {
		return r, err
	}
	if selected != owner {
		return r, ErrLaunchOwner
	}
	var exact api.LiveTarget
	if json.Unmarshal(encodedTarget, &exact) != nil || exact != target {
		return r, ErrBinding
	}
	if r.State == api.NativeInputWaiting || r.State == api.NativeInputUnresolved && r.Reason != "" {
		return r, nil
	}
	var origin sessions.NativeFirstInputOrigin
	if len(encodedOrigin) != 0 {
		if err := json.Unmarshal(encodedOrigin, &origin); err != nil {
			return r, err
		}
	}
	if r.State == api.NativeInputUnresolved {
		if key.Incarnation != s.Store.incarnation {
			return r, nil
		}
		thread, proof := s.Runtime.ObserveNativeFirstInput(ctx, target, origin, r.ConversationID, r.SHA256)
		binding, err := api.EncodeSessionBinding(target.Binding)
		if err != nil {
			return r, err
		}
		if thread == "" || thread == r.ConversationID && proof == agynative.FirstInputPending {
			var phase string
			var same bool
			err = s.Store.db.QueryRowContext(ctx, "SELECT binding IS ?,phase FROM instance WHERE id=?", binding, target.Address.Instance).Scan(&same, &phase)
			if errors.Is(err, sql.ErrNoRows) || err == nil && !same {
				return r, ErrBinding
			}
			if err != nil {
				return r, err
			}
			if phase == "ended" {
				r.Reason = "delivery_unconfirmed_after_close"
			}
			return r, nil
		}
		r.ConversationID = thread
		switch proof {
		case agynative.FirstInputAccepted:
			r.State = api.NativeInputAccepted
			savedScope = origin.Scope
			if !api.ValidSHA256(savedScope) {
				return r, ErrBinding
			}
		case agynative.FirstInputConflict:
			r.Reason = "stock_archive_mismatch"
		}
		result := closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
			if err := s.Store.checkMutation(ctx, tx, key.Incarnation); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `UPDATE native_first_input SET state=?,thread=?,saved_scope=?,reason=?
				WHERE incarnation=? AND id=? AND state='unresolved' AND thread IN ('',?) AND reason=''`, r.State, thread, savedScope, r.Reason, key.Incarnation, key.ID, thread)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil || n != 1 || r.State != api.NativeInputAccepted {
				return err
			}
			var phase string
			var sameBinding, conflict bool
			err = tx.QueryRowContext(ctx, `SELECT phase,binding IS ?,EXISTS(SELECT 1 FROM writer_claim
				WHERE provider='antigravity' AND account=? AND native_thread=? AND instance!=?) FROM instance WHERE id=?`,
				binding, savedScope, thread, target.Address.Instance, target.Address.Instance).Scan(&phase, &sameBinding, &conflict)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrBinding
			}
			if err != nil {
				return err
			}
			if sameBinding && (phase == "closing" || phase == "unresolved") {
				return ErrPendingBinding
			}
			if !sameBinding {
				return ErrBinding
			}
			if phase == "ended" {
				// The archive proves input acceptance even after exit. It
				// cannot create a new live claim on an ended generation.
				_, err := tx.ExecContext(ctx, "UPDATE native_first_input SET released=1 WHERE incarnation=? AND id=?", key.Incarnation, key.ID)
				return err
			}
			if phase != "active" {
				return ErrBinding
			}
			if conflict {
				return ErrWriterClaim
			}
			// Promotion and the positive receipt are one authority decision.
			res, err = tx.ExecContext(ctx, `INSERT INTO writer_claim(provider,account,conversation,native_thread,instance)
				SELECT 'antigravity',?,?,?,id FROM instance WHERE id=? AND phase='active' AND binding=?`, savedScope, thread, thread, target.Address.Instance, binding)
			if err != nil {
				return err
			}
			n, err = res.RowsAffected()
			if err == nil && n != 1 {
				return ErrBinding
			}
			return err
		})
		if errors.Is(result, ErrPendingBinding) {
			r.State = api.NativeInputUnresolved
			return r, nil
		}
		if errors.Is(result, ErrBinding) || errors.Is(result, ErrWriterClaim) || isUniqueConflict(result) {
			reason := "native_writer_conflict"
			if errors.Is(result, ErrBinding) {
				reason = "target_unverified"
			}
			_, result = s.Store.db.ExecContext(ctx, `UPDATE native_first_input SET thread=?,reason=?
				WHERE incarnation=? AND id=? AND state='unresolved' AND thread IN ('',?) AND reason=''`, thread, reason, key.Incarnation, key.ID, thread)
		}
		if result != nil {
			return r, result
		}
		if err := s.Store.db.QueryRowContext(ctx, `SELECT state,thread,saved_scope,reason,released FROM native_first_input WHERE incarnation=? AND id=?`, key.Incarnation, key.ID).
			Scan(&r.State, &r.ConversationID, &savedScope, &r.Reason, &released); err != nil {
			return r, err
		}
	}
	if r.State == api.NativeInputAccepted {
		conversation := api.AgentConversation{Provider: agentruntime.ProviderAntigravity.String(), Account: savedScope, Thread: r.ConversationID}
		if !released {
			if key.Incarnation != s.Store.incarnation {
				return r, nil
			}
			if err := s.Runtime.BindNativeFirstInput(ctx, target, key, origin, conversation); err != nil {
				r.State, r.Reason = api.NativeInputUnresolved, "native_writer_projection_pending"
				return r, nil
			}
		}
		r.Saved = &api.SavedAddress{Host: target.Address.Host, Enrollment: target.Address.Enrollment, Conversation: conversation}
	}
	if (r.State == api.NativeInputAccepted || r.State == api.NativeInputRefused) && !released && key.Incarnation == s.Store.incarnation {
		release := s.Runtime.ReleaseNativeFirstInput(ctx, target, key)
		if release == nil || errors.Is(release, sessions.ErrTerminalTargetChanged) {
			// Only the exact original root may be released. Its replacement has no hold from this operation.
			_, err = s.Store.db.ExecContext(ctx, `UPDATE native_first_input SET released=1 WHERE incarnation=? AND id=? AND state=?`, key.Incarnation, key.ID, r.State)
			if err != nil {
				return r, err
			}
		}
	}
	return r, nil
}
