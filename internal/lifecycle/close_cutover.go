package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

const sealCloseCutover = "PRAGMA user_version=1;"

func (s *Store) CloseCutoverRequired(ctx context.Context) (bool, error) {
	var version int
	if err := s.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return false, err
	}
	switch version {
	case 0:
		return true, nil
	case 1:
		return false, nil
	default:
		return false, errors.New("unknown close receipt format")
	}
}

// MigrateCloseReceipts runs with the gateway stopped and under the install,
// fleet and workspace locks. An old close with live custody is never retried
// or turned into a refusal.
func (s *Store) MigrateCloseReceipts(ctx context.Context, directory string) error {
	needed, err := s.CloseCutoverRequired(ctx)
	if err != nil || !needed {
		return err
	}
	var key string
	err = s.db.QueryRowContext(ctx, `
		SELECT 'operation ' || incarnation || '.' || id FROM operation
		WHERE kind='close' AND executor IS NULL AND (
			phase='closing' OR (phase IN ('partial','unresolved') AND (
				instance IN (SELECT id FROM instance WHERE phase IN ('closing','unresolved'))
				OR instance IN (SELECT instance FROM writer_claim)
				OR json_type(CAST(receipt AS TEXT),'$.attempt')='object'
			))
		)
		UNION ALL
		SELECT 'family plan ' || plan_incarnation || '.' || plan FROM participant
		WHERE phase IN ('prepared','dispatching','unresolved')
		UNION ALL
		SELECT 'managed writer ' || instance || ' (' || profile || ')' FROM writer_claim
		JOIN instance ON instance.id=writer_claim.instance
		WHERE kind='managed' AND phase IN ('active','closing','unresolved')
		LIMIT 1`).Scan(&key)
	if err == nil {
		return fmt.Errorf("resolve old close %s with its original host before installing", key)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := s.Verify(ctx); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(directory, ".close-cutover-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	copy := filepath.Join(stage, "lifecycle.sqlite")
	if _, err := s.db.ExecContext(ctx, "VACUUM INTO ?", copy); err != nil {
		return err
	}
	if err := os.Chmod(copy, 0600); err != nil {
		return err
	}
	backup := filepath.Join(directory, "close-before-"+s.generation+".sqlite")
	if err := os.Rename(copy, backup); err != nil {
		return err
	}
	if err := privatefile.SealAuthority(backup); err != nil {
		return err
	}
	return closeTx(ctx, s.db, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			UPDATE operation
			SET phase=CASE WHEN phase='partial' THEN 'unresolved' ELSE phase END,
				receipt=CAST(json_set(CAST(receipt AS TEXT),'$.historical',json('true'),
					'$.phase',CASE WHEN phase='partial' THEN 'unresolved' ELSE phase END) AS BLOB)
			WHERE incarnation=? AND kind='close' AND executor IS NULL;`, s.incarnation)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, sealCloseCutover)
		return err
	})
}
