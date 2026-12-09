package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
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
		var unfinished, moving bool
		if e := tx.QueryRowContext(ctx, `SELECT incarnation,gated,EXISTS(SELECT 1 FROM predecessor_cutover WHERE active=0),
			EXISTS(SELECT 1 FROM parent_grant WHERE phase NOT IN ('done','aborted')) OR
			EXISTS(SELECT 1 FROM parent_participant WHERE phase IN ('prepared','applied'))
			FROM meta WHERE singleton=1 AND format=3 AND host=? AND generation=?`, host, from).Scan(&incarnation, &gated, &unfinished, &moving); e != nil {
			return errors.Join(errors.New("expected the published format-3 lifecycle authority"), e)
		}
		if !api.ValidUUID(string(incarnation)) {
			return ErrIncarnation
		}
		if unfinished {
			return errors.New("finish the previous fleet lifecycle cutover on its original release before upgrading")
		}
		if moving {
			return errors.New("settle the existing reparent on its original release before upgrading")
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
	if err := clone.adoptLocalFamily(ctx); err != nil {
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

// A stopped format-3 copy can prove its same-host links from both old owners'
// records. An unpaired edge remains pending, regardless of its live placement.
func (s *Store) adoptLocalFamily(ctx context.Context) error {
	return closeTx(ctx, s.db, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT e.admission,e.parent,e.child,p.binding,r.id
			FROM edge e JOIN instance p ON p.id=e.parent JOIN recovery_session r ON r.id=p.recovery_slot AND r.instance=p.id
			WHERE e.state='linked' AND e.child_slot IS NULL`)
		if err != nil {
			return err
		}
		type pending struct {
			key        string
			parent     api.InstanceID
			child      api.LiveTarget
			binding    []byte
			parentSlot api.RecoverySessionID
		}
		var links []pending
		for rows.Next() {
			var item pending
			var raw []byte
			if err = rows.Scan(&item.key, &item.parent, &raw, &item.binding, &item.parentSlot); err != nil {
				break
			}
			if err = json.Unmarshal(raw, &item.child); err != nil {
				break
			}
			if item.child.Address.Host == s.host && item.child.Address.Enrollment == s.enrollment && item.child.Valid() {
				links = append(links, item)
			}
		}
		if err = errors.Join(err, rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, item := range links {
			childBinding, err := api.EncodeSessionBinding(item.child.Binding)
			if err != nil {
				return err
			}
			var slot api.RecoverySessionID
			err = tx.QueryRowContext(ctx, `SELECT r.id FROM instance i JOIN recovery_session r ON r.id=i.recovery_slot AND r.instance=i.id
				WHERE i.id=? AND i.binding=? AND r.close_id IS NULL`, item.child.Address.Instance, childBinding).Scan(&slot)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			var raw []byte
			var original sql.NullString
			var moved bool
			err = tx.QueryRowContext(ctx, `SELECT parent,NULL,1 FROM moved_parent WHERE child=? AND revision=?
				UNION ALL SELECT parent,parent_incarnation,0 FROM predecessor_parent WHERE child=? AND edge_key=?
				AND NOT EXISTS(SELECT 1 FROM moved_parent WHERE child=?)`, item.child.Address.Instance, item.key, item.child.Address.Instance, item.key, item.child.Address.Instance).
				Scan(&raw, &original, &moved)
			if errors.Is(err, sql.ErrNoRows) || err == nil && raw == nil {
				continue
			}
			if err != nil {
				return err
			}
			p := api.ParentEndpoint{Incarnation: api.StoreIncarnation(original.String)}
			if moved {
				err = json.Unmarshal(raw, &p)
			} else {
				err = json.Unmarshal(raw, &p.Target)
			}
			if err != nil {
				return err
			}
			if p.Incarnation != s.incarnation ||
				p.Target.Address != (api.LiveAddress{Host: s.host, Enrollment: s.enrollment, Instance: item.parent}) {
				continue
			}
			parentBinding, err := api.EncodeSessionBinding(p.Target.Binding)
			if err != nil {
				return err
			}
			if !bytes.Equal(parentBinding, item.binding) {
				continue
			}
			parent := api.SessionAddress{Host: s.host, Enrollment: s.enrollment, SessionID: item.parentSlot}
			if err := confirmFamilyLink(ctx, tx, slot, api.FamilyLink{Session: parent, Revision: item.key}); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE edge SET child_slot=? WHERE admission=?", slot, item.key); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, "UPDATE predecessor_parent SET child_incarnation=? WHERE child=? AND edge_key=? AND child_incarnation IS NULL", s.incarnation, item.child.Address.Instance, item.key); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE recovery_session AS r SET family_edge=m.revision FROM moved_parent m
			WHERE r.instance=m.child AND m.parent IS NULL AND r.family_edge='' AND r.close_id IS NULL`)
		if err != nil {
			return err
		}
		// Births can still settle with their original owners. There is no
		// continuation for an unpaired old move or converted registration.
		var unpaired bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM edge e JOIN instance i ON i.id=e.parent
			WHERE (i.phase!='ended' OR i.recovery_slot IS NOT NULL) AND e.state IN ('linked','reserved') AND e.child_slot IS NULL
			AND (e.admission GLOB 'move:*' OR e.admission GLOB 'legacy/*')) OR EXISTS(
			SELECT 1 FROM moved_parent m JOIN instance i ON i.id=m.child LEFT JOIN recovery_session r ON r.id=i.recovery_slot
			WHERE (i.phase!='ended' OR r.id IS NOT NULL) AND m.cleaned=0 AND m.parent IS NOT NULL AND COALESCE(r.family_edge,'')!=m.revision) OR EXISTS(
			SELECT 1 FROM predecessor_parent p JOIN instance i ON i.id=p.child LEFT JOIN recovery_session r ON r.id=i.recovery_slot
			WHERE (i.phase!='ended' OR r.id IS NOT NULL) AND p.cleaned=0 AND NOT EXISTS(SELECT 1 FROM moved_parent m WHERE m.child=p.child)
			AND NOT EXISTS(SELECT 1 FROM edge e WHERE e.admission=p.edge_key AND e.state='retired') AND COALESCE(r.family_edge,'')!=p.edge_key)`).Scan(&unpaired)
		if err == nil && unpaired {
			return errors.New("unpaired recovery family; settle it on the original release before upgrading")
		}
		return err
	})
}
