package lifecycle

import (
	"context"
	"database/sql"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

type releasedCodexWriter struct {
	instance     api.InstanceID
	binding      []byte
	exit         string
	conversation api.AgentConversation
	native       string
}

func (s LaunchService) releasedCodexWriter(ctx context.Context, id api.InstanceID, conversation api.AgentConversation, native string) (*releasedCodexWriter, error) {
	var raw []byte
	err := s.Store.db.QueryRowContext(ctx, `SELECT i.binding FROM instance i JOIN writer_claim w ON w.instance=i.id
		WHERE i.id=? AND i.kind='owned' AND i.phase IN ('active','ended') AND w.provider='codex'
		  AND w.account=? AND w.conversation=? AND w.native_thread=?`, id, conversation.Account, conversation.Thread, native).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	binding, err := api.DecodeSessionBinding(raw)
	owned, ok := binding.(api.OwnedBinding)
	if err != nil || !ok {
		return nil, ErrBinding
	}
	if !s.Runtime.ReleasedCodexWriter(ctx, owned, conversation, native) {
		return nil, nil
	}
	return &releasedCodexWriter{instance: id, binding: raw, exit: sessions.NativeOwnerWriterExitProof(owned), conversation: conversation, native: native}, nil
}

// Transfer only the exact claim we proved dead. The caller inserts the
// successor claim in this same transaction, before any runtime dispatch.
func (r releasedCodexWriter) retire(ctx context.Context, tx *sql.Tx) error {
	if err := checkUnfenced(ctx, tx, r.instance); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM writer_claim
		WHERE instance=? AND provider='codex' AND account=? AND conversation=? AND native_thread=?
		  AND EXISTS(SELECT 1 FROM instance WHERE id=writer_claim.instance AND binding=? AND phase IN ('active','ended'))
		  AND NOT EXISTS(SELECT 1 FROM operation WHERE instance=writer_claim.instance AND kind='close' AND phase IN ('closing','unresolved','partial'))`,
		r.instance, r.conversation.Account, r.conversation.Thread, r.native, r.binding)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, ErrWriterClaim)
	}
	_, err = tx.ExecContext(ctx, `UPDATE instance SET phase='ended',exit_proof=coalesce(exit_proof,?) WHERE id=?`, r.exit, r.instance)
	return err
}

// Writer returns the current claim's provider coordinates. The worker owner
// still verifies the process, socket and epoch before admitting a live visit.
func (s *Store) Writer(ctx context.Context, id api.InstanceID) (api.ReviewConversation, error) {
	var c api.ReviewConversation
	err := s.db.QueryRowContext(ctx, `SELECT w.provider,w.account,w.conversation
		FROM writer_claim w JOIN instance i ON i.id=w.instance
		WHERE i.id=? AND i.phase='active' AND i.kind='managed' AND i.account=w.account AND i.conversation=w.conversation`, id).
		Scan(&c.Provider, &c.Account, &c.Thread)
	return c, err
}

// ModelWriters selects active claims in stable order. Converted rows may have
// a profile recorded here; the immutable runtime birth confirms it in all cases.
func (s *Store) ModelWriters(ctx context.Context, provider, account, profile string) ([]api.LiveTarget, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, i.binding FROM writer_claim w
		JOIN instance i ON i.id=w.instance AND i.account=w.account AND i.conversation=w.conversation
		WHERE w.provider=? AND w.account=? AND i.kind='managed' AND i.phase='active'
		AND (i.profile='' OR i.profile=?) ORDER BY i.id`, provider, account, profile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []api.LiveTarget
	for rows.Next() {
		var id api.InstanceID
		var encoded []byte
		if err := rows.Scan(&id, &encoded); err != nil {
			return nil, err
		}
		binding, err := api.DecodeSessionBinding(encoded)
		if err != nil {
			return nil, err
		}
		targets = append(targets, api.LiveTarget{Address: api.LiveAddress{Host: s.host, Enrollment: s.enrollment, Instance: id}, Binding: binding})
	}
	return targets, rows.Err()
}

// RequireRetiredAppWriter fences fresh saved-history changes against current
// or unresolved writer custody. The caller holds the host's launch mutex;
// a later reservation must recheck the saved visit under that same mutex
// before any writer can be born.
func (s *Store) RequireRetiredAppWriter(ctx context.Context, conversation string) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.checkGate(ctx, tx, s.incarnation); err != nil {
		return err
	}
	var claimed bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM writer_claim WHERE conversation=?)", conversation).Scan(&claimed); err != nil {
		return err
	}
	if claimed {
		return ErrWriterClaim
	}
	return nil
}

// ManageTarget is the exact active application target for a task belonging to
// this host. The caller separately verifies the task's worker epoch.
func (s *Store) ManageTarget(ctx context.Context, conversation string) (api.LiveTarget, error) {
	var id api.InstanceID
	if err := s.db.QueryRowContext(ctx, `SELECT id FROM instance WHERE kind='managed' AND phase='active' AND conversation=?`, conversation).Scan(&id); err != nil {
		return api.LiveTarget{}, err
	}
	return s.Target(ctx, id)
}
