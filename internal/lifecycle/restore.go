package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// RotateRestored starts offline recovery of a restored pair. Only the caller
// holding the fleet, workspace and install locks may invoke it. Existing keys
// remain readable. The returned incarnation takes effect on the next Open.
func (s *Store) RotateRestored(ctx context.Context) (api.StoreIncarnation, error) {
	next := api.StoreIncarnation(api.NewUUID())
	err := closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "UPDATE meta SET incarnation=?,gated=1,restore_pending=1 WHERE singleton=1", next); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE instance SET phase='unresolved'
			WHERE phase IN ('reserved','dispatching','active','closing')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE operation SET phase='unresolved',revision=revision+1,
			receipt=CAST(json_patch(
				COALESCE(CAST(receipt AS TEXT),json_object('operation',json_object('storeIncarnation',incarnation,'id',id))),
				'{"phase":"unresolved","reason":"restore requires exact custody verification","custody":"held"}'
			) AS BLOB)
			WHERE kind='launch' AND phase IN ('reserved','dispatching')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE operation SET phase='unresolved',revision=revision+1,
			receipt=CAST(json_set(COALESCE(CAST(receipt AS TEXT),'{}'),'$.phase','unresolved','$.reason','restore requires exact participant verification') AS BLOB)
			WHERE kind='close' AND phase IN ('closing','dispatching')`); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return next, nil
}

func (s *Store) Seal(ctx context.Context, directory string) error {
	var blocked, before, after int
	if err := s.db.QueryRowContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&blocked, &before, &after); err != nil {
		return err
	}
	if blocked != 0 {
		return errors.New("lifecycle checkpoint is blocked")
	}
	path := filepath.Join(directory, "lifecycle-"+s.generation+".sqlite")
	return errors.Join(privatefile.SealAuthority(path), privatefile.SealAuthority(path+"-wal"))
}
