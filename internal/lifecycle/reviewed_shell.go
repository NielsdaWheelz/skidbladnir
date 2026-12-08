package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

const reviewedShellSchema = `
CREATE TABLE IF NOT EXISTS reviewed_shell(
 incarnation TEXT NOT NULL,id TEXT NOT NULL,owner TEXT NOT NULL,request BLOB NOT NULL,birth_id TEXT NOT NULL UNIQUE,
 input TEXT NOT NULL CHECK(input IN ('pending','sending','sent','refused','unresolved')),reason TEXT NOT NULL DEFAULT '',executor TEXT,
 PRIMARY KEY(incarnation,id)
) STRICT;
`

var ErrShellOfferChanged = errors.New("the reviewed command or its source changed")
var ErrReviewedInputRefused = errors.New("shell changed before first command was sent")
var errInputClaimed = errors.New("first input already claimed")

type ReviewedShellBirth interface {
	PutReviewedShell(context.Context, string, api.OperationKey, string, func(context.Context) error) (api.LifecycleLaunchReceipt, error)
	Get(context.Context, string, api.OperationKey) (api.LifecycleLaunchReceipt, error)
}
type ReviewedShellRuntime interface {
	CheckShellOffer(context.Context, api.ReviewedShell) error
	SendShellOffer(context.Context, api.StoreIncarnation, api.OwnedBinding, api.ReviewShellCommand, func() error) error
}
type ReviewedShellService struct {
	Store   *Store
	Birth   ReviewedShellBirth
	Runtime ReviewedShellRuntime
}

// The public compound key never doubles as a bare shell permit. The opaque
// inner birth is driven only by the checked offer owner.
func shellBirthOwner(owner string) string { return "reviewed-shell/" + owner }

func (s ReviewedShellService) register(ctx context.Context, owner string, k api.OperationKey, q api.ReviewedShell) error {
	if !k.Valid() || owner == "" || !q.Source.Valid() || q.Source.Address.Host != s.Store.host || q.Source.Address.Enrollment != s.Store.enrollment {
		return ErrLaunchCommand
	}
	b, err := api.EncodeJSON(q)
	if err != nil {
		return err
	}
	return closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		var old []byte
		var who string
		err := tx.QueryRowContext(ctx, "SELECT request,owner FROM reviewed_shell WHERE incarnation=? AND id=?", k.Incarnation, k.ID).Scan(&old, &who)
		if err == nil {
			if who != owner {
				return ErrLaunchOwner
			}
			if !bytes.Equal(b, old) {
				return ErrLaunchConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err := s.Store.checkMutation(ctx, tx, k.Incarnation); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO reviewed_shell(incarnation,id,owner,request,birth_id,input) VALUES(?,?,?,?,?,'pending')", k.Incarnation, k.ID, owner, b, api.NewUUID())
		return err
	})
}

func (s ReviewedShellService) state(ctx context.Context, owner string, k api.OperationKey) (r api.ReviewedShellReceipt, birth api.OperationKey, err error) {
	var who string
	var executor sql.NullString
	r.Operation = k
	birth.Incarnation = k.Incarnation
	err = s.Store.db.QueryRowContext(ctx, `SELECT owner,birth_id,input,reason,executor,(SELECT incarnation!=? FROM meta),(SELECT gated OR EXISTS(SELECT 1 FROM workspace_restore) FROM meta)
	  FROM reviewed_shell WHERE incarnation=? AND id=?`, k.Incarnation, k.Incarnation, k.ID).Scan(&who, &birth.ID, &r.Input, &r.Reason, &executor, &r.Historical, &r.Paused)
	if err == nil && who != owner {
		return api.ReviewedShellReceipt{}, api.OperationKey{}, ErrLaunchOwner
	}
	_, active := s.Store.reviewedSending.Load(executor.String)
	if r.Input == "sending" && (r.Historical || !active) {
		r.Input = "unresolved"
		r.Reason = "first command outcome unknown"
	}
	return
}

func (s ReviewedShellService) Get(ctx context.Context, owner string, k api.OperationKey) (api.ReviewedShellReceipt, error) {
	r, birth, err := s.state(ctx, owner, k)
	if err != nil {
		return r, err
	}
	launch, err := s.Birth.Get(ctx, shellBirthOwner(owner), birth)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	r.Birth = &launch
	return r, nil
}

func (s ReviewedShellService) setInput(ctx context.Context, k api.OperationKey, from, to, reason, token string, expected ...api.LiveTarget) (bool, error) {
	var won bool
	err := closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		// A prior spend may settle through a temporary gate. An incarnation
		// rotation makes every old claim historical.
		if from != "sending" {
			if err := s.Store.checkMutation(ctx, tx, k.Incarnation); err != nil {
				return err
			}
		}
		// Authorize the final input against the same active instances as the source
		// offer and birth, in the transaction that spends the input claim.
		for _, target := range expected {
			b, err := api.EncodeSessionBinding(target.Binding)
			if err != nil {
				return err
			}
			var active bool
			if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM instance WHERE id=? AND binding=? AND phase='active')", target.Address.Instance, b).Scan(&active); err != nil {
				return err
			}
			if !active {
				return ErrShellOfferChanged
			}
		}
		res, err := tx.ExecContext(ctx, "UPDATE reviewed_shell SET input=?,reason=?,executor=? WHERE incarnation=? AND id=? AND input=? AND (?!='sending' OR executor=?) AND EXISTS(SELECT 1 FROM meta WHERE incarnation=?)", to, reason, token, k.Incarnation, k.ID, from, from, token, k.Incarnation)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		won = n == 1
		return err
	})
	return won && err == nil, err
}

func (s ReviewedShellService) Put(ctx context.Context, owner string, k api.OperationKey, q api.ReviewedShell) (api.ReviewedShellReceipt, error) {
	if err := s.register(ctx, owner, k, q); err != nil {
		return api.ReviewedShellReceipt{}, err
	}
	r, birth, err := s.state(ctx, owner, k)
	if err != nil {
		return r, err
	}
	if r.Historical || r.Paused || r.Input != "pending" {
		return s.Get(ctx, owner, k)
	}
	check := func(ctx context.Context) error {
		t, err := s.Store.Target(ctx, q.Source.Address.Instance)
		if errors.Is(err, ErrEnded) || errors.Is(err, sql.ErrNoRows) || err == nil && t != q.Source {
			return ErrShellOfferChanged
		}
		if err != nil {
			return err
		}
		return s.Runtime.CheckShellOffer(ctx, q)
	}
	launch, err := s.Birth.PutReviewedShell(ctx, shellBirthOwner(owner), birth, q.Run.Block.Checkout, check)
	var reason string
	switch {
	case errors.Is(err, ErrShellOfferChanged):
		reason = err.Error()
	case err != nil:
		return r, err
	case launch.Phase == api.LaunchOpened && launch.Target != nil:
		binding, ok := launch.Target.Binding.(api.OwnedBinding)
		if !ok || !launch.Target.Valid() || launch.Target.Address.Host != s.Store.host || launch.Target.Address.Enrollment != s.Store.enrollment {
			return r, ErrBinding
		}
		// Paste calls this after staging an inert private buffer, directly
		// before the exact tmux paste and Enter. Only the CAS winner may write.
		token := api.NewUUID()
		s.Store.reviewedSending.Store(token, struct{}{})
		defer s.Store.reviewedSending.Delete(token)
		claimed := false
		sendErr := s.Runtime.SendShellOffer(ctx, k.Incarnation, binding, q.Run.Block, func() error {
			if err := check(ctx); err != nil {
				return err
			}
			var err error
			claimed, err = s.setInput(ctx, k, "pending", "sending", "", token, q.Source, *launch.Target)
			if err == nil && !claimed {
				return errInputClaimed
			}
			return err
		})
		if claimed {
			phase, detail := "sent", ""
			if errors.Is(sendErr, ErrReviewedInputRefused) {
				phase, detail = "refused", sendErr.Error()
			} else if sendErr != nil {
				phase, detail = "unresolved", "first command outcome unknown"
			}
			settle, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			if _, err = s.setInput(settle, k, "sending", phase, detail, token); err != nil {
				return r, err
			}
			return s.Get(settle, owner, k)
		}
		if sendErr == nil {
			return r, errors.New("shell input returned without its guarded claim")
		}
		switch {
		case errors.Is(sendErr, errInputClaimed):
		case errors.Is(sendErr, ErrReviewedInputRefused), errors.Is(sendErr, ErrShellOfferChanged):
			reason = sendErr.Error()
		default:
			// The input remains held and unspent after a transient source read.
			return r, sendErr
		}
	case launch.Phase == api.LaunchRefused || launch.Phase == api.LaunchCanceled || launch.Phase == api.LaunchEnded:
		reason = "shell unavailable before first command"
	}
	if reason != "" {
		if _, err = s.setInput(ctx, k, "pending", "refused", reason, ""); err != nil {
			return r, err
		}
	}
	return s.Get(ctx, owner, k)
}
