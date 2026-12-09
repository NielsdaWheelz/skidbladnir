package lifecycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

const cutoverSchema = `CREATE TABLE IF NOT EXISTS predecessor_cutover(singleton INTEGER PRIMARY KEY CHECK(singleton=1), snapshot BLOB NOT NULL, ledger BLOB NOT NULL, decision TEXT NOT NULL DEFAULT '', active INTEGER NOT NULL DEFAULT 0 CHECK(active IN(0,1))) STRICT;
CREATE TABLE IF NOT EXISTS predecessor_family_unresolved(slot TEXT NOT NULL REFERENCES recovery_session(id) ON DELETE CASCADE, edge TEXT NOT NULL, PRIMARY KEY(slot,edge)) STRICT;` + restoreGuardSchema

func upgradeCutover(ctx context.Context, tx *sql.Tx, host, enrollment string) error {
	if _, err := tx.ExecContext(ctx, cutoverSchema); err != nil {
		return err
	}
	var present bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM pragma_table_info('predecessor_parent') WHERE name='parent_incarnation')").Scan(&present); err != nil {
		return err
	}
	if !present {
		if _, err := tx.ExecContext(ctx, "ALTER TABLE predecessor_parent ADD COLUMN parent_incarnation TEXT"); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE predecessor_parent SET parent_incarnation=(SELECT incarnation FROM meta)
			WHERE (SELECT restore_pending FROM meta)=0 AND json_extract(CAST(parent AS TEXT),'$.address.host')=?
			AND json_extract(CAST(parent AS TEXT),'$.address.enrollment')=?`, host, enrollment)
		return err
	}
	return nil
}

func (s *Store) StagePredecessorSnapshot(ctx context.Context, p api.PredecessorSnapshot, l sessions.PredecessorFamily) error {
	if p.Capabilities != s.Capabilities() || p.Generation != s.generation || p.Roster[s.host] != s.enrollment || l.SHA256 != p.Ledger || closeDigest(l.Bytes) != p.Ledger || len(l.Blockers) > 0 {
		return ErrFamilyChanged
	}
	snap, e := api.EncodeJSON(p)
	if e != nil {
		return e
	}
	ledger, e := api.EncodeJSON(l)
	if e != nil {
		return e
	}
	return closeTx(ctx, s.db, func(tx *sql.Tx) error {
		var gated bool
		if e := tx.QueryRowContext(ctx, "SELECT gated FROM meta WHERE singleton=1").Scan(&gated); e != nil {
			return e
		}
		if !gated {
			return ErrFamilyChanged
		}
		if _, e := tx.ExecContext(ctx, "INSERT INTO predecessor_cutover(singleton,snapshot,ledger) VALUES(1,?,?) ON CONFLICT DO NOTHING", snap, ledger); e != nil {
			return e
		}
		var old, oldLedger []byte
		if e := tx.QueryRowContext(ctx, "SELECT snapshot,ledger FROM predecessor_cutover").Scan(&old, &oldLedger); e != nil {
			return e
		}
		if !bytes.Equal(old, snap) || !bytes.Equal(oldLedger, ledger) {
			return errors.New("staged predecessor snapshot differs from the original")
		}
		return nil
	})
}

func (s *Store) PredecessorPublication(ctx context.Context) (p api.PredecessorPublication, active bool, err error) {
	var raw []byte
	if err = s.db.QueryRowContext(ctx, "SELECT snapshot,decision,active FROM predecessor_cutover WHERE singleton=1").Scan(&raw, &p.Decision, &active); err != nil {
		return
	}
	p.SnapshotDigest = closeDigest(raw)
	if err = json.Unmarshal(raw, &p.Snapshot); err != nil {
		return
	}
	// A format upgrade can move an already sealed vote to a new physical
	// generation. Its exact original bytes still identify the peer decision.
	if p.Snapshot.Capabilities != s.Capabilities() || !api.ValidUUID(p.Snapshot.Generation) || !active && p.Snapshot.Generation != s.generation {
		err = ErrIncarnation
	}
	return
}

// A terminated installer can leave this host published and gated for an
// arbitrary time. Its gateway can observe and seal the same decision again.
func (s *Store) CompletePredecessor(ctx context.Context, peers map[string]api.PredecessorPublication) error {
	own, active, err := s.PredecessorPublication(ctx)
	if err != nil || active {
		return err
	}
	if len(peers) != len(own.Snapshot.Roster) {
		return ErrFamilyPending
	}
	snapshots := map[string]api.PredecessorSnapshot{}
	hashes := map[string]string{}
	for host, enrollment := range own.Snapshot.Roster {
		p, ok := peers[host]
		q := p.Snapshot
		c := q.Capabilities
		if !ok || !api.ValidSHA256(p.SnapshotDigest) || q.Fleet != own.Snapshot.Fleet || !maps.Equal(q.Roster, own.Snapshot.Roster) || c.Protocol != api.LifecycleProtocol || c.Host != host || c.Enrollment != enrollment || !api.ValidUUID(string(c.StoreIncarnation)) || !api.ValidUUID(q.Generation) || !api.ValidSHA256(q.Ledger) {
			return fmt.Errorf("%s: incompatible predecessor snapshot", host)
		}
		snapshots[host] = q
		hashes[host] = p.SnapshotDigest
	}
	supplied, _ := api.EncodeJSON(snapshots[s.host])
	local, _ := api.EncodeJSON(own.Snapshot)
	if hashes[s.host] != own.SnapshotDigest || !bytes.Equal(supplied, local) {
		return ErrFamilyChanged
	}
	// Each owner hashes its persisted bytes. Decoding a peer through a newer
	// optional-field schema must not change the decision.
	raw, e := api.EncodeJSON(hashes)
	if e != nil {
		return e
	}
	decision := fmt.Sprintf("%x", sha256.Sum256(raw))
	for _, p := range peers {
		if p.Decision != "" && p.Decision != decision {
			return errors.New("peer voted a different predecessor cutover")
		}
	}
	if own.Decision == "" {
		var data []byte
		if err = s.db.QueryRowContext(ctx, "SELECT ledger FROM predecessor_cutover WHERE singleton=1").Scan(&data); err != nil {
			return err
		}
		var ledger sessions.PredecessorFamily
		if err = json.Unmarshal(data, &ledger); err != nil {
			return err
		}
		if err = s.stageFrozenFamily(ctx, ledger, snapshots, decision); err != nil {
			return err
		}
		result, err := s.db.ExecContext(ctx, "UPDATE predecessor_cutover SET decision=? WHERE singleton=1 AND (decision='' OR decision=?) AND (SELECT incarnation FROM meta WHERE singleton=1)=?", decision, decision, s.incarnation)
		if err != nil {
			return err
		}
		n, e := result.RowsAffected()
		if e != nil || n != 1 {
			return errors.Join(e, ErrIncarnation)
		}
	}
	for host, p := range peers {
		if host != s.host && p.Decision != decision {
			return fmt.Errorf("await predecessor decision from %s: %w", host, ErrFamilyPending)
		}
	}
	return closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, "UPDATE predecessor_cutover SET active=1 WHERE singleton=1 AND decision=?", decision); e != nil {
			return e
		}
		r, e := tx.ExecContext(ctx, "UPDATE meta SET gated=0 WHERE singleton=1 AND incarnation=? AND restore_pending=0 AND NOT EXISTS(SELECT 1 FROM restore_peer WHERE phase='held') AND EXISTS(SELECT 1 FROM predecessor_cutover WHERE active=1 AND decision=?)", s.incarnation, decision)
		if e != nil {
			return e
		}
		n, e := r.RowsAffected()
		if e != nil || n != 1 {
			return errors.Join(e, ErrIncarnation)
		}
		return nil
	})
}
