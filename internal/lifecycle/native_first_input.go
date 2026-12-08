package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

const nativeFirstInputSchema = `
CREATE TABLE IF NOT EXISTS native_first_input (
 incarnation TEXT NOT NULL,id TEXT NOT NULL,instance TEXT NOT NULL UNIQUE REFERENCES instance(id),
 owner TEXT NOT NULL,target BLOB NOT NULL,digest TEXT NOT NULL,
 state TEXT NOT NULL CHECK(state IN ('waiting','unresolved','accepted','refused')),
 origin BLOB,thread TEXT NOT NULL DEFAULT '',reason TEXT NOT NULL DEFAULT '', released INTEGER NOT NULL DEFAULT 0 CHECK(released IN (0,1)),
 CHECK((state IN ('unresolved','accepted')) = (origin IS NOT NULL)),
 CHECK(state!='accepted' OR thread!=''),
 CHECK(released=0 OR state IN ('accepted','refused')),
 PRIMARY KEY(incarnation,id)
) STRICT;
`

type NativeFirstInputRuntime interface {
	SendNativeFirstInput(context.Context, api.LiveTarget, api.OperationKey, string, func(sessions.NativeFirstInputOrigin) error) (bool, error)
	ObserveNativeFirstInput(context.Context, api.LiveTarget, sessions.NativeFirstInputOrigin, string, string) (string, agynative.FirstInputProof)
	ReleaseNativeFirstInput(context.Context, api.LiveTarget, api.OperationKey) error
}

type NativeFirstInputService struct {
	Store   *Store
	Runtime NativeFirstInputRuntime
}

var errNativeInputClaimed = errors.New("native first input already claimed")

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
		WHERE f.incarnation=? AND i.phase='active' AND f.released=0 AND (f.state IN ('accepted','refused') OR f.state='unresolved' AND f.reason='')`, s.Store.incarnation)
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
	var selected string
	var encodedTarget, encodedOrigin []byte
	var released bool
	err := s.Store.db.QueryRowContext(ctx, `SELECT owner,target,digest,state,origin,thread,reason,released FROM native_first_input WHERE incarnation=? AND id=?`, key.Incarnation, key.ID).
		Scan(&selected, &encodedTarget, &r.SHA256, &r.State, &encodedOrigin, &r.ConversationID, &r.Reason, &released)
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
	if r.State == api.NativeInputWaiting || r.State == api.NativeInputUnresolved && r.Reason != "" || key.Incarnation != s.Store.incarnation {
		return r, nil
	}
	if r.State == api.NativeInputUnresolved {
		var origin sessions.NativeFirstInputOrigin
		if err := json.Unmarshal(encodedOrigin, &origin); err != nil {
			return r, err
		}
		thread, proof := s.Runtime.ObserveNativeFirstInput(ctx, target, origin, r.ConversationID, r.SHA256)
		if thread == "" || thread == r.ConversationID && proof == agynative.FirstInputPending {
			return r, nil
		}
		r.ConversationID = thread
		switch proof {
		case agynative.FirstInputAccepted:
			r.State = api.NativeInputAccepted
		case agynative.FirstInputConflict:
			r.Reason = "stock_archive_mismatch"
		}
		res, err := s.Store.db.ExecContext(ctx, `UPDATE native_first_input SET state=?,thread=?,reason=?
			WHERE incarnation=? AND id=? AND state='unresolved' AND thread IN ('',?) AND reason=''`, r.State, thread, r.Reason, key.Incarnation, key.ID, thread)
		if err != nil {
			return r, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return r, err
		}
		if n != 1 {
			err := s.Store.db.QueryRowContext(ctx, `SELECT state,thread,reason FROM native_first_input WHERE incarnation=? AND id=?`, key.Incarnation, key.ID).
				Scan(&r.State, &r.ConversationID, &r.Reason)
			if err != nil {
				return r, err
			}
		}
	}
	if (r.State == api.NativeInputAccepted || r.State == api.NativeInputRefused) && !released {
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
