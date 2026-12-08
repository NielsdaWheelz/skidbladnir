package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
)

// StageRecoveryUpgrade clones the stopped format-3 authority. The caller holds
// install, fleet and workspace locks. SQLite only opens the clone: opening the
// source, even just to inspect it, can checkpoint a previously committed WAL.
func StageRecoveryUpgrade(ctx context.Context, directory, host, enrollment, from, to string, census func(*Store) error) (result error) {
	source, err := storePath(directory, host, enrollment, from)
	if err != nil {
		return err
	}
	dest, err := storePath(directory, host, enrollment, to)
	if err != nil {
		return err
	}
	if from == to || census == nil {
		return errors.New("recovery conversion needs a new generation and a live census")
	}
	staging, err := os.MkdirTemp(directory, ".recovery-")
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, os.RemoveAll(staging)) }()
	path := filepath.Join(staging, filepath.Base(dest))
	if err := copyDatabase(source, path); err != nil {
		return err
	}
	if _, err := os.Stat(source + "-wal"); err == nil {
		if err = copyDatabase(source+"-wal", path+"-wal"); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	db, err := connect(path)
	if err != nil {
		return err
	}
	var incarnation api.StoreIncarnation
	var gated bool
	err = closeTx(ctx, db, func(tx *sql.Tx) error {
		var unfinished bool
		if e := tx.QueryRowContext(ctx, `SELECT incarnation,gated,EXISTS(SELECT 1 FROM predecessor_cutover WHERE active=0)
			FROM meta WHERE singleton=1 AND format=3 AND host=? AND generation=?`, host, from).Scan(&incarnation, &gated, &unfinished); e != nil {
			return errors.Join(errors.New("expected the published format-3 lifecycle authority"), e)
		}
		if !api.ValidUUID(string(incarnation)) {
			return ErrIncarnation
		}
		if unfinished {
			return errors.New("finish the previous fleet lifecycle cutover on its original release before upgrading")
		}
		if _, e := tx.ExecContext(ctx, `CREATE TEMP TABLE previous_meta AS SELECT * FROM meta;
			DROP TABLE meta;`+hostMetaSchema+recoverySessionSchema); e != nil {
			return e
		}
		_, e := tx.ExecContext(ctx, `INSERT INTO meta(singleton,format,host,generation,incarnation,gated,restore_pending,view_revision)
			SELECT singleton,?,host,?,incarnation,1,restore_pending,view_revision FROM previous_meta`, Format, to)
		return e
	})
	if err = errors.Join(err, db.Close()); err != nil {
		return err
	}
	clone, err := Open(ctx, staging, host, enrollment, to)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, clone.Close()) }()
	if clone.Incarnation() != incarnation {
		return ErrIncarnation
	}
	if err := clone.Verify(ctx); err != nil {
		return err
	}
	if err := census(clone); err != nil {
		return err
	}
	// Restore only the original gate bit. Independent restore/peer holds remain
	// in their own tables and continue to fence writes after publication.
	if _, err := clone.db.ExecContext(ctx, "UPDATE meta SET gated=? WHERE singleton=1", gated); err != nil {
		return err
	}
	if err := clone.Seal(ctx, staging); err != nil {
		return err
	}
	if err := clone.Close(); err != nil {
		return err
	}
	// No overwrite. An older, unpublished attempt is inert and remains inspectable.
	if err := os.Link(path, dest); err != nil {
		return err
	}
	if err := privatefile.SealAuthority(dest); err != nil {
		return err
	}
	reopened, err := Open(ctx, directory, host, enrollment, to)
	if err != nil {
		return err
	}
	return errors.Join(reopened.Verify(ctx), reopened.Seal(ctx, directory), reopened.Close())
}
