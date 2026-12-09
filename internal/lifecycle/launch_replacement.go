package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

type writerReplacement struct {
	instance api.InstanceID
	birth    string
	binding  []byte
	proof    string
}

func (s LaunchService) observeWriterReplacement(ctx context.Context, predecessor api.InstanceID, birth string, permit sessions.LifecycleLaunchPermit) (*writerReplacement, error) {
	c := permit.Conversation
	if c == nil || !strings.EqualFold(c.Provider, "Codex") || permit.NativeThread == "" {
		return nil, nil
	}
	var current writerReplacement
	err := s.Store.db.QueryRowContext(ctx, selectReusableWriter, "codex", c.Account, c.Thread, permit.NativeThread).Scan(&current.instance, &current.binding)
	if errors.Is(err, sql.ErrNoRows) || err == nil && current.instance != predecessor {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	binding, err := api.DecodeSessionBinding(current.binding)
	if err != nil {
		return nil, err
	}
	managed, ok := binding.(api.ManagedBinding)
	if !ok {
		return nil, nil
	}
	current.birth = birth
	current.proof = s.Runtime.ObserveManagedCodexExit(ctx, permit, birth, managed)
	if current.proof == "" {
		return nil, nil
	}
	return &current, nil
}

// Replacement preserves the saved journal. Only the exact active predecessor
// with no outstanding family obligations can relinquish the registry claim.
func (replacement writerReplacement) release(ctx context.Context, tx *sql.Tx, c api.ReviewConversation, native string) error {
	id := replacement.instance
	if err := checkUnfenced(ctx, tx, id); err != nil {
		if errors.Is(err, ErrFamilyPending) {
			return ErrWriterClaim
		}
		return err
	}
	ended, err := tx.ExecContext(ctx, `UPDATE instance SET phase='ended',exit_proof=?
		WHERE id=? AND runtime_birth=? AND binding=? AND phase='active' AND kind='managed'
		AND NOT EXISTS(SELECT 1 FROM edge WHERE parent=? AND state IN ('reserved','linked'))
		AND NOT EXISTS(SELECT 1 FROM birth_admission WHERE child_instance=?)
		AND NOT EXISTS(SELECT 1 FROM predecessor_parent WHERE child=?)
		AND NOT EXISTS(SELECT 1 FROM moved_parent WHERE child=? AND parent IS NOT NULL)
		AND NOT `+earlierFamilyCustody,
		replacement.proof, id, replacement.birth, replacement.binding, id, id, id, id, id)
	if err != nil {
		return err
	}
	n, err := ended.RowsAffected()
	if err != nil || n != 1 {
		return errors.Join(err, ErrWriterClaim)
	}
	released, err := tx.ExecContext(ctx, `DELETE FROM writer_claim WHERE instance=? AND provider='codex'
		AND account=? AND conversation=? AND native_thread=?`, id, c.Account, c.Thread, native)
	if err != nil {
		return err
	}
	n, err = released.RowsAffected()
	if err != nil || n != 1 {
		return errors.Join(err, ErrWriterClaim)
	}
	return nil
}
