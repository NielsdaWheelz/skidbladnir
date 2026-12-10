// Package lifecycle owns the durable host decisions behind exact session operations.
package lifecycle

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"modernc.org/sqlite"
	sqlitelib "modernc.org/sqlite/lib"
)

const Format = 5

var (
	ErrIncarnation    = errors.New("store incarnation changed; check the original operation or select the session again")
	ErrGated          = errors.New("lifecycle writes are paused for host recovery")
	ErrBinding        = errors.New("session binding changed; reopen the session")
	ErrPendingBinding = errors.New("session is temporarily unverifiable; check its operation")
	ErrEnded          = errors.New("session ended")
)

type Store struct {
	db            *sql.DB
	host          string
	generation    string
	enrollment    string
	incarnation   api.StoreIncarnation
	executor      string
	backupWitness string

	reviewedSending sync.Map // live claim tokens between durable authorization and settlement

	viewMu       sync.Mutex
	viewRevision uint64
	viewChanged  chan struct{}
}

// Create stages a new authority. The installer must publish its generation explicitly.
func Create(ctx context.Context, directory, host, enrollment, generation string) (_ *Store, result error) {
	path, err := storePath(directory, host, enrollment, generation)
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Close(); err != nil {
		return nil, errors.Join(err, os.Remove(path))
	}
	db, err := connect(path)
	if err != nil {
		return nil, errors.Join(err, os.Remove(path))
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, db.Close(), os.Remove(path))
		}
	}()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, hostSchema+closeSchema+reparentSchema+cutoverSchema+reviewedShellSchema+nativeFirstInputSchema+recoverySessionSchema+sealCloseCutover); err != nil {
		return nil, err
	}
	incarnation := api.StoreIncarnation(api.NewUUID())
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(singleton,format,host,generation,incarnation,gated)
		VALUES(1,?,?,?,?,1)`, Format, host, generation, incarnation); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if err := errors.Join(privatefile.SealAuthority(path), privatefile.SealAuthority(path+"-wal")); err != nil {
		return nil, err
	}
	return &Store{db: db, host: host, enrollment: enrollment, generation: generation, incarnation: incarnation, executor: api.NewUUID(), viewChanged: make(chan struct{})}, nil
}

// Open opens exactly the published generation. A missing store never creates one.
func Open(ctx context.Context, directory, host, enrollment, generation string) (_ *Store, result error) {
	path, err := storePath(directory, host, enrollment, generation)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return nil, errors.New("lifecycle database must be private and regular")
	}
	db, err := connect(path)
	if err != nil {
		return nil, err
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, db.Close())
		}
	}()
	store := &Store{db: db, host: host, enrollment: enrollment, generation: generation, executor: api.NewUUID(), viewChanged: make(chan struct{})}
	var format int
	var storedHost, storedGeneration string
	var recoverySchema bool
	err = db.QueryRowContext(ctx, `SELECT format,host,generation,incarnation,view_revision,
		EXISTS(SELECT 1 FROM pragma_table_info('writer_claim') WHERE name='return_wait_key' AND type='TEXT')
		AND (SELECT count(*) FROM pragma_table_info('recovery_session') WHERE name IN ('family_edge','family_parent'))=2
		FROM meta WHERE singleton=1`).
		Scan(&format, &storedHost, &storedGeneration, &store.incarnation, &store.viewRevision, &recoverySchema)
	if err != nil {
		return nil, err
	}
	if (format != 4 && format != Format) || storedHost != host || storedGeneration != generation || !api.ValidUUID(string(store.incarnation)) {
		return nil, errors.New("published lifecycle database does not match installed authority")
	}
	if !recoverySchema {
		return nil, errors.New("published lifecycle database lacks the current recovery schema")
	}
	if format == 4 {
		if err := upgradeRecoveryIdentity(ctx, db); err != nil {
			return nil, err
		}
	}
	if err := closeTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, reparentSchema+reviewedShellSchema+nativeFirstInputSchema); err != nil {
			return err
		}
		return upgradeCutover(ctx, tx, host, enrollment)
	}); err != nil {
		return nil, err
	}
	return store, nil
}

func storePath(directory, host, enrollment, generation string) (string, error) {
	if _, err := machine.Parse(host); err != nil {
		return "", err
	}
	if !api.ValidEnrollment(enrollment) || !api.ValidUUID(generation) {
		return "", errors.New("invalid lifecycle authority")
	}
	return filepath.Join(directory, "lifecycle-"+generation+".sqlite"), nil
}

func connect(path string) (*sql.DB, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := (&url.URL{Scheme: "file", Path: absolute, RawQuery: "mode=rw&_txlock=immediate&_pragma=foreign_keys(1)&_pragma=synchronous(FULL)&_pragma=journal_mode(WAL)&_pragma=fullfsync(1)&_pragma=checkpoint_fullfsync(1)&_pragma=busy_timeout(50)"}).String()
	d := &sqlite.Driver{}
	d.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, _ string) error {
		type setting struct {
			query string
			value driver.Value
		}
		expected := []setting{
			{"PRAGMA foreign_keys", int64(1)},
			{"PRAGMA synchronous", int64(2)},
			{"PRAGMA journal_mode", "wal"},
			{"PRAGMA busy_timeout", int64(50)},
		}
		if runtime.GOOS == "darwin" {
			expected = append(expected, setting{"PRAGMA fullfsync", int64(1)}, setting{"PRAGMA checkpoint_fullfsync", int64(1)})
		}
		control, ok := conn.(sqlite.FileControl)
		if !ok {
			return errors.New("lifecycle database cannot persist its wal")
		}
		if _, err := control.FileControlPersistWAL("main", 1); err != nil {
			return err
		}
		for _, setting := range expected {
			rows, err := conn.QueryContext(context.Background(), setting.query, nil)
			if err != nil {
				return err
			}
			var v [1]driver.Value
			read := rows.Next(v[:])
			closeErr := rows.Close()
			if read != nil || closeErr != nil || v[0] != setting.value {
				if errors.Is(read, io.EOF) {
					read = nil
				}
				return errors.Join(fmt.Errorf("lifecycle database did not apply %s", setting.query), read, closeErr)
			}
		}
		return nil
	})
	db := sql.OpenDB(databaseConnector{driver: d, dsn: dsn})
	db.SetMaxOpenConns(1)
	return db, nil
}

type databaseConnector struct {
	driver *sqlite.Driver
	dsn    string
}

func (c databaseConnector) Driver() driver.Driver { return c.driver }

func (c databaseConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.driver.Open(c.dsn)
}

func (s *Store) Close() error                      { return s.db.Close() }
func (s *Store) Incarnation() api.StoreIncarnation { return s.incarnation }

func (s *Store) Identity() api.HostIdentity {
	return api.HostIdentity{Protocol: api.LifecycleProtocol, Host: s.host, Enrollment: s.enrollment, StoreIncarnation: s.incarnation}
}

// SetGate is called by the offline authority owner after verification.
func (s *Store) SetGate(ctx context.Context, gated bool) error {
	result, err := s.db.ExecContext(ctx, "UPDATE meta SET gated=? WHERE singleton=1 AND incarnation=? AND (? OR (restore_pending=0 AND NOT EXISTS(SELECT 1 FROM predecessor_cutover WHERE active=0) AND NOT EXISTS(SELECT 1 FROM restore_peer WHERE phase='held')))", gated, s.incarnation, gated)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count != 1 {
		return ErrGated
	}
	return err
}

// ConfigureBackupWitness runs before the installed gateway admits any work.
func (s *Store) ConfigureBackupWitness(path string) { s.backupWitness = path }

func (s *Store) checkMutation(ctx context.Context, tx *sql.Tx, incarnation api.StoreIncarnation) error {
	if e := s.checkGate(ctx, tx, incarnation); e != nil {
		return e
	}
	return s.spendWitness()
}

// One Store serializes transactions on one SQLite connection. The offline
// backup owner arms a new witness only while the gateway is stopped.
func (s *Store) spendWitness() error {
	if s.backupWitness == "" {
		return nil
	}
	if e := privatefile.SpendBackupWitness(s.backupWitness); e != nil {
		return e
	}
	s.backupWitness = ""
	return nil
}
func (s *Store) checkGate(ctx context.Context, tx *sql.Tx, incarnation api.StoreIncarnation) error {
	if incarnation != s.incarnation {
		return ErrIncarnation
	}
	var current api.StoreIncarnation
	var gated bool
	if err := tx.QueryRowContext(ctx, "SELECT incarnation, (gated OR restore_pending OR EXISTS(SELECT 1 FROM workspace_restore) OR EXISTS(SELECT 1 FROM predecessor_cutover WHERE active=0) OR EXISTS(SELECT 1 FROM restore_peer WHERE phase='held')) FROM meta WHERE singleton=1").Scan(&current, &gated); err != nil {
		return err
	}
	if current != incarnation {
		return ErrIncarnation
	}
	if gated {
		return ErrGated
	}
	return nil
}

func (s *Store) Verify(ctx context.Context) error {
	var integrity string
	if err := s.db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return errors.New("lifecycle database integrity check failed")
	}
	var table string
	var row int64
	var parent string
	var index int
	err := s.db.QueryRowContext(ctx, "PRAGMA foreign_key_check").Scan(&table, &row, &parent, &index)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return errors.Join(errors.New("lifecycle database foreign key check failed"), err)
}

func (s *Store) Target(ctx context.Context, id api.InstanceID) (api.LiveTarget, error) {
	var blob []byte
	var phase string
	if err := s.db.QueryRowContext(ctx, "SELECT binding,phase FROM instance WHERE id=?", id).Scan(&blob, &phase); err != nil {
		return api.LiveTarget{}, err
	}
	switch phase {
	case "active":
		binding, err := api.DecodeSessionBinding(blob)
		return api.LiveTarget{Address: api.LiveAddress{Enrollment: s.enrollment, Host: s.host, Instance: id}, Binding: binding}, err
	case "ended":
		return api.LiveTarget{}, ErrEnded
	case "reserved", "dispatching", "unresolved", "closing":
		return api.LiveTarget{}, ErrPendingBinding
	default:
		return api.LiveTarget{}, ErrBinding
	}
}

func (s *Store) OwnsTerminal(ctx context.Context, binding api.OwnedBinding) (bool, error) {
	raw, err := api.EncodeSessionBinding(binding)
	if err != nil {
		return false, err
	}
	var active bool
	err = s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM instance WHERE binding=? AND phase='active')", raw).Scan(&active)
	return active, err
}

func (s *Store) WatchCurrent() (uint64, <-chan struct{}) {
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	return s.viewRevision, s.viewChanged
}

func (s *Store) publishCurrent(ctx context.Context) {
	var revision uint64
	if err := s.db.QueryRowContext(ctx, "SELECT view_revision FROM meta WHERE singleton=1").Scan(&revision); err != nil {
		return
	}
	s.viewMu.Lock()
	defer s.viewMu.Unlock()
	if revision > s.viewRevision {
		s.viewRevision = revision
		close(s.viewChanged)
		s.viewChanged = make(chan struct{})
	}
}

func (s *Store) ReadLiveRows(ctx context.Context) (revision uint64, rows []LiveRow, result error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(ctx, "SELECT view_revision FROM meta WHERE singleton=1").Scan(&revision); err != nil {
		return 0, nil, err
	}
	rows, err = s.readLiveRows(ctx, tx)
	return revision, rows, err
}

func (s *Store) readLiveRows(ctx context.Context, tx *sql.Tx) (rows []LiveRow, result error) {
	query, err := tx.QueryContext(ctx, `SELECT id,phase,binding,name,group_name,workspace,status,display,observed_at,COALESCE(recovery_slot,'')
		FROM instance WHERE phase IN ('active','closing') ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { result = errors.Join(result, query.Close()) }()
	for query.Next() {
		var row LiveRow
		var binding, status, display []byte
		var observed int64
		if err := query.Scan(&row.Target.Address.Instance, &row.Phase, &binding, &row.Name, &row.Group, &row.Workspace, &status, &display, &observed, &row.SessionID); err != nil {
			return nil, err
		}
		row.Target.Address.Enrollment, row.Target.Address.Host = s.enrollment, s.host
		row.Target.Binding, err = api.DecodeSessionBinding(binding)
		if err != nil {
			return nil, err
		}
		if status != nil {
			if err := json.Unmarshal(status, &row.Status); err != nil {
				return nil, err
			}
		}
		if display != nil {
			if err := json.Unmarshal(display, &row.Display); err != nil {
				return nil, err
			}
		}
		row.ObservedAt = time.UnixMilli(observed).UTC()
		rows = append(rows, row)
	}
	if err := query.Err(); err != nil {
		return nil, err
	}
	if err := query.Close(); err != nil {
		return nil, err
	}
	return rows, nil
}

func isUniqueConflict(err error) bool {
	var failure *sqlite.Error
	return errors.As(err, &failure) && (failure.Code() == sqlitelib.SQLITE_CONSTRAINT_UNIQUE ||
		failure.Code() == sqlitelib.SQLITE_CONSTRAINT_PRIMARYKEY)
}

// Bootstrap completes the generation pinned in a pending first-install
// envelope. A populated store requires explicit offline recovery.
func Bootstrap(ctx context.Context, directory, host, enrollment, generation string) (_ *Store, result error) {
	store, err := Create(ctx, directory, host, enrollment, generation)
	if !errors.Is(err, os.ErrExist) {
		return store, err
	}
	store, err = Open(ctx, directory, host, enrollment, generation)
	if err != nil {
		return nil, err
	}
	defer func() {
		if result != nil {
			result = errors.Join(result, store.Close())
		}
	}()
	var populated bool
	if err := store.db.QueryRowContext(ctx, `SELECT restore_pending OR EXISTS(SELECT 1 FROM instance) OR EXISTS(SELECT 1 FROM operation) FROM meta WHERE singleton=1`).Scan(&populated); err != nil {
		return nil, err
	}
	if populated {
		return nil, errors.New("the bootstrap store already contains lifecycle history")
	}
	return store, nil
}
