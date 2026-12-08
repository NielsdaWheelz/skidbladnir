package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

// RotateRestored starts offline recovery of a restored pair. Only the caller
// holding the fleet, workspace and install locks may invoke it. Existing keys
// remain readable. The returned incarnation takes effect on the next Open.
func (s *Store) RotateRestored(ctx context.Context) (api.StoreIncarnation, error) {
	next := api.StoreIncarnation(api.NewUUID())
	err := closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, restoreGuardSchema+`CREATE TABLE IF NOT EXISTS restore_source(id TEXT PRIMARY KEY, phase TEXT NOT NULL) STRICT`); err != nil {
			return err
		}
		var pending bool
		if err := tx.QueryRowContext(ctx, "SELECT restore_pending FROM meta").Scan(&pending); err != nil {
			return err
		}
		if pending {
			return errors.New("restore is already pending")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO restore_source SELECT id,phase FROM instance WHERE phase IN ('active','reserved','dispatching','unresolved','closing')"); err != nil {
			return err
		}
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

// StageRestoredCopy forks a sealed backup into an unpublished physical
// generation. Publishing its fleet pointer is the install owner's last step.
func StageRestoredCopy(ctx context.Context, directory, backup, host, enrollment, source string, sourceInc api.StoreIncarnation, digest string, localFamilyChecked bool, check func(*Store) error) (string, error) {
	staging, err := os.MkdirTemp(directory, ".restore-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staging)
	path, err := storePath(staging, host, enrollment, source)
	if err != nil {
		return "", err
	}
	if err = copyDatabase(backup, path); err != nil {
		return "", err
	}
	s, err := Open(ctx, staging, host, enrollment, source)
	if err != nil {
		return "", err
	}
	defer s.Close()
	if s.Incarnation() != sourceInc {
		return "", ErrIncarnation
	}
	if err = s.Verify(ctx); err != nil {
		return "", err
	}
	if _, err = s.RotateRestored(ctx); err != nil {
		return "", err
	}
	next := api.NewUUID()
	if err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS restore_origin(singleton INTEGER PRIMARY KEY CHECK(singleton=1), digest TEXT NOT NULL, local_family_checked INTEGER NOT NULL) STRICT"); e != nil {
			return e
		}
		if _, e := tx.ExecContext(ctx, "INSERT OR REPLACE INTO restore_origin VALUES(1,?,?)", digest, localFamilyChecked); e != nil {
			return e
		}
		_, e := tx.ExecContext(ctx, "UPDATE meta SET generation=?", next)
		return e
	}); err != nil {
		return "", err
	}
	if err = s.Seal(ctx, staging); err != nil {
		return "", err
	}
	if check != nil {
		// Reopen the sealed main under its successor identity. A refused
		// runtime preflight leaves its entire generation in private scratch.
		staged, err := storePath(staging, host, enrollment, next)
		if err != nil {
			return "", err
		}
		if err = s.Close(); err != nil {
			return "", err
		}
		if err = os.Rename(path, staged); err != nil {
			return "", err
		}
		verified, err := Open(ctx, staging, host, enrollment, next)
		if err != nil {
			return "", err
		}
		if err = errors.Join(check(verified), verified.Seal(ctx, staging), verified.Close()); err != nil {
			return "", err
		}
		path = staged
	}
	dest, err := storePath(directory, host, enrollment, next)
	if err != nil {
		return "", err
	}
	if err = copyDatabase(path, dest); err != nil {
		return "", err
	}
	clone, err := Open(ctx, directory, host, enrollment, next)
	if err != nil {
		return "", err
	}
	defer clone.Close()
	if err = clone.Verify(ctx); err != nil {
		return "", err
	}
	if err = clone.Seal(ctx, directory); err != nil {
		return "", err
	}
	return next, nil
}

func copyDatabase(from, to string) error {
	f, err := privatefile.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = privatefile.WriteStream(to, func(w io.Writer) error { _, e := io.Copy(w, f); return e }); err != nil {
		return err
	}
	return privatefile.SealAuthority(to)
}

func (s *Store) RestoreOrigin(ctx context.Context) (digest string, pending bool, err error) {
	var tracked bool
	if err = s.db.QueryRowContext(ctx, "SELECT restore_pending, EXISTS(SELECT 1 FROM sqlite_schema WHERE name='restore_origin') FROM meta").Scan(&pending, &tracked); err != nil || !tracked {
		return
	}
	err = s.db.QueryRowContext(ctx, "SELECT digest FROM restore_origin").Scan(&digest)
	return
}

func CorruptBackupSource(err error) bool {
	var failure *sqlite.Error
	if !errors.As(err, &failure) {
		return false
	}
	code := failure.Code() & 255
	return code == sqlitelib.SQLITE_CORRUPT || code == sqlitelib.SQLITE_NOTADB
}
