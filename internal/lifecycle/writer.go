package lifecycle

import (
	"context"
	"database/sql"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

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
	return s.writerTargets(s.db.QueryContext(ctx, `SELECT i.id, i.binding FROM writer_claim w
		JOIN instance i ON i.id=w.instance AND i.account=w.account AND i.conversation=w.conversation
		WHERE w.provider=? AND w.account=? AND i.kind='managed' AND i.phase='active'
		AND (i.profile='' OR i.profile=?) ORDER BY i.id`, provider, account, profile))
}

// ActiveManagedTargets lists only admitted workers, without decoding terminal displays.
func (s *Store) ActiveManagedTargets(ctx context.Context) ([]api.LiveTarget, error) {
	return s.writerTargets(s.db.QueryContext(ctx, `SELECT i.id, i.binding FROM writer_claim w
		JOIN instance i ON i.id=w.instance AND i.account=w.account AND i.conversation=w.conversation
		WHERE i.kind='managed' AND i.phase='active'`))
}

func (s *Store) writerTargets(rows *sql.Rows, err error) ([]api.LiveTarget, error) {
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
