package lifecycle

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// A completed guard is a tombstone. A late prepare cannot reacquire it.
const restoreGuardSchema = `CREATE TABLE IF NOT EXISTS restore_peer(enrollment TEXT PRIMARY KEY, recovery TEXT NOT NULL, epoch INTEGER NOT NULL CHECK(epoch>0), phase TEXT NOT NULL CHECK(phase IN('held','released'))) STRICT;`

// Network reads can complete before a peer rotates. Check its last committed
// incarnation again in the transaction that authorizes the local effect.
func checkRestoredPeer(ctx context.Context, tx *sql.Tx, enrollment string, inc api.StoreIncarnation) error {
	var stale bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM restore_peer WHERE enrollment=? AND recovery!=?)", enrollment, inc).Scan(&stale); err != nil {
		return err
	}
	if stale {
		return ErrIncarnation
	}
	return nil
}

func checkReparentParticipants(ctx context.Context, tx *sql.Tx, r api.ReparentRequest) error {
	for _, p := range r.Members() {
		if err := checkRestoredPeer(ctx, tx, p.Target.Address.Enrollment, p.Incarnation); err != nil {
			return err
		}
	}
	return nil
}

// Every surviving distributed receipt participates in the comparison. Unrelated
// history can conservatively hold a recovery; a vanished grant cannot prove abort.
func familySurvey(ctx context.Context, tx *sql.Tx) (digest, blocker string, err error) {
	hash := sha256.New()
	tables := []string{"edge", "birth_admission", "predecessor_parent", "moved_parent", "close_plan", "close_attempt", "participant", "parent_grant", "parent_participant", "workspace_restore", "operation WHERE kind='close'"}
	var reviewed bool
	if e := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='reviewed_shell')").Scan(&reviewed); e != nil {
		return "", "", e
	}
	if reviewed {
		tables = append(tables, "reviewed_shell")
	}
	type source struct{ name, query string }
	var sources []source
	for _, t := range tables {
		sources = append(sources, source{t, "SELECT * FROM " + t + " ORDER BY rowid"})
	}
	// The original receipt, the slot it belongs to, and the slot's current
	// incoming link are distinct facts. Execution changes do not edit membership.
	// Tag each new row so a store with no family slots retains its prior digest.
	sources = append(sources, source{"", `SELECT 'family_link',id,family_edge,family_parent
		FROM recovery_session WHERE family_edge<>'' ORDER BY id`},
		source{"", `WITH originals(id) AS (
		SELECT parent FROM edge UNION SELECT child_instance FROM birth_admission
		UNION SELECT child FROM predecessor_parent UNION SELECT child FROM moved_parent
		UNION SELECT instance FROM participant UNION SELECT instance FROM parent_participant)
		SELECT 'family_origin',i.id,r.id,r.close_incarnation,r.close_id,r.member_root,r.member_attempt,
		       CASE WHEN r.member_root IS NOT NULL THEN r.instance END
		FROM originals o JOIN instance i ON i.id=o.id JOIN recovery_session r ON r.id=i.recovery_slot
		ORDER BY i.id`})
	for _, s := range sources {
		rows, e := tx.QueryContext(ctx, s.query)
		if e != nil {
			return "", "", e
		}
		if s.name != "" {
			fmt.Fprintln(hash, s.name)
		}
		cols, e := rows.Columns()
		if e != nil {
			rows.Close()
			return "", "", e
		}
		for rows.Next() {
			values := make([]any, len(cols))
			targets := make([]any, len(cols))
			for i := range values {
				targets[i] = &values[i]
			}
			if e = rows.Scan(targets...); e != nil {
				rows.Close()
				return "", "", e
			}
			if e = json.NewEncoder(hash).Encode(values); e != nil {
				rows.Close()
				return "", "", e
			}
		}
		if e = errors.Join(rows.Err(), rows.Close()); e != nil {
			return "", "", e
		}
	}
	var b sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT (
 SELECT problem FROM (
 SELECT 'parent grant '||op AS problem FROM parent_grant WHERE phase NOT IN ('aborted','done')
 UNION ALL SELECT 'parent participant '||op FROM parent_participant WHERE phase IN('prepared','applied')
 UNION ALL SELECT 'branch close participant '||plan FROM participant WHERE phase IN('prepared','dispatching','unresolved')
 UNION ALL SELECT 'branch close attempt '||id FROM close_attempt WHERE decision='preparing' OR (decision='commit' AND NOT EXISTS (SELECT 1 FROM operation o WHERE o.kind='close' AND o.incarnation=close_attempt.plan_incarnation AND o.id=close_attempt.plan AND o.phase='closed'))
 UNION ALL SELECT 'close operation '||id FROM operation WHERE kind='close' AND phase IN('closing','partial','unresolved')
 UNION ALL SELECT 'child admission '||id FROM birth_admission WHERE phase NOT IN ('canceled','refused','released','ended') OR (phase='ended' AND parent_settled=0)
 UNION ALL SELECT 'parent edge '||admission FROM edge WHERE state IN ('reserved','linked')
 UNION ALL SELECT 'predecessor child '||p.child FROM predecessor_parent p JOIN instance i ON i.id=p.child WHERE i.phase!='ended'
 UNION ALL SELECT 'moved child '||child FROM moved_parent WHERE cleaned=0 AND parent IS NOT NULL
 UNION ALL SELECT 'workspace recovery '||operation FROM workspace_restore
 ) LIMIT 1)`).Scan(&b)
	if err == nil && reviewed && !b.Valid {
		err = tx.QueryRowContext(ctx, "SELECT (SELECT 'reviewed shell input '||id FROM reviewed_shell WHERE input IN ('sending','unresolved') LIMIT 1)").Scan(&b)
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), b.String, err
}

func (s *Store) SurveyRestore(ctx context.Context, enrollment string, r api.RestoreSweep) (p api.RestoreSurvey, err error) {
	p.Capabilities = s.Capabilities()
	if !api.ValidEnrollment(enrollment) {
		return p, ErrIncarnation
	}
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, e := tx.ExecContext(ctx, restoreGuardSchema); e != nil {
			return e
		}
		var gated, pending bool
		var inc api.StoreIncarnation
		if e := tx.QueryRowContext(ctx, "SELECT incarnation,gated,restore_pending FROM meta").Scan(&inc, &gated, &pending); e != nil {
			return e
		}
		if inc != s.incarnation {
			return ErrIncarnation
		}
		var phase string
		e := tx.QueryRowContext(ctx, "SELECT recovery,epoch,phase FROM restore_peer WHERE enrollment=?", enrollment).Scan(&p.Recovery, &p.Epoch, &phase)
		if e != nil && !errors.Is(e, sql.ErrNoRows) {
			return e
		}
		p.Held = phase == "held"
		if r.Action == "observe" {
			p.Family, p.Blocker, err = familySurvey(ctx, tx)
			if err == nil && (pending || gated && !p.Held) {
				p.Blocker = "host authority is gated"
			}
			return err
		}
		if r.Peer != inc || !api.ValidUUID(string(r.Recovery)) || r.Epoch <= 0 || r.Epoch < p.Epoch || r.Epoch > p.Epoch+1 {
			return ErrIncarnation
		}
		if p.Epoch == r.Epoch && p.Recovery != r.Recovery {
			return ErrIncarnation
		}
		heldBefore := p.Held
		switch r.Action {
		case "hold":
			if pending || gated && !p.Held || (r.Epoch == p.Epoch && !p.Held) {
				return ErrGated
			}
			p.Family, p.Blocker, err = familySurvey(ctx, tx)
			if err == nil && r.Family != p.Family {
				p.Blocker = "family history differs from backup"
			}
			if err != nil || p.Blocker != "" {
				return err
			}
			phase = "held"
		case "release":
			phase = "released"
		default:
			return errors.New("unknown restore action")
		}
		if e := s.spendWitness(); e != nil {
			return e
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO restore_peer VALUES(?,?,?,?) ON CONFLICT(enrollment) DO UPDATE SET recovery=excluded.recovery,epoch=excluded.epoch,phase=excluded.phase`, enrollment, r.Recovery, r.Epoch, phase); err != nil {
			return err
		}
		p.Epoch, p.Recovery, p.Held = r.Epoch, r.Recovery, phase == "held"
		if p.Held {
			_, e = tx.ExecContext(ctx, "UPDATE meta SET gated=1")
			return e
		}
		if !gated || pending {
			return nil
		}
		// A release-before-hold does not own another reason for a gate.
		if !heldBefore {
			return nil
		}
		_, e = tx.ExecContext(ctx, "UPDATE meta SET gated=0 WHERE restore_pending=0 AND NOT EXISTS(SELECT 1 FROM restore_peer WHERE phase='held') AND NOT EXISTS(SELECT 1 FROM predecessor_cutover WHERE active=0)")
		return e
	})
	return
}

// ResolveRestored is called under the offline locks with every peer fenced.
// Only exact surviving active objects can inherit the original logical instance.
type NativeExitObserver func(context.Context, api.SessionBinding) (string, error)

func (s *Store) ResolveRestored(ctx context.Context, a Adoption, peers []api.RestoreSurvey, observe NativeExitObserver) error {
	return s.resolveRestored(ctx, a, peers, observe, false)
}
func (s *Store) CheckRestoredRuntime(ctx context.Context, a Adoption, observe NativeExitObserver) error {
	return s.resolveRestored(ctx, a, nil, observe, true)
}
func (s *Store) resolveRestored(ctx context.Context, a Adoption, peers []api.RestoreSurvey, observe NativeExitObserver, preview bool) error {
	return closeTx(ctx, s.db, func(tx *sql.Tx) error {
		var inc api.StoreIncarnation
		var pending bool
		if err := tx.QueryRowContext(ctx, "SELECT incarnation,restore_pending FROM meta").Scan(&inc, &pending); err != nil {
			return err
		}
		if inc != s.incarnation || !pending {
			return ErrIncarnation
		}
		if len(a.Qualification.Blockers) > 0 {
			return errors.New(strings.Join(a.Qualification.Blockers, "; "))
		}
		for _, p := range peers {
			if p.Blocker != "" {
				return fmt.Errorf("%s: %s", p.Capabilities.Host, p.Blocker)
			}
		}
		_, b, e := familySurvey(ctx, tx)
		if e != nil {
			return e
		}
		if b != "" {
			return fmt.Errorf("family custody requires reconciliation: %s", b)
		}
		var hasOrigin bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE name='restore_origin')").Scan(&hasOrigin); err != nil {
			return err
		}
		if hasOrigin && len(a.Instances) > 0 {
			var checked bool
			if err := tx.QueryRowContext(ctx, "SELECT local_family_checked FROM restore_origin").Scan(&checked); err != nil {
				return err
			}
			if !checked {
				return errors.New("surviving runtime has no independent local family-history witness")
			}
		}
		var conflict sql.NullString
		if e = tx.QueryRowContext(ctx, `SELECT (SELECT id FROM restore_source WHERE phase!='active' LIMIT 1)`).Scan(&conflict); e != nil {
			return e
		}
		if conflict.Valid {
			return fmt.Errorf("original operation custody remains unresolved for instance %s", conflict.String)
		}
		if e = tx.QueryRowContext(ctx, "SELECT (SELECT recovery FROM restore_peer WHERE phase='held' LIMIT 1)").Scan(&conflict); e != nil {
			return e
		}
		if conflict.Valid {
			return fmt.Errorf("peer restore %s still holds authority", conflict.String)
		}
		var cutover bool
		if e = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM predecessor_cutover WHERE active=0)").Scan(&cutover); e != nil {
			return e
		}
		if cutover {
			return errors.New("restored predecessor cutover lacks a final decision")
		}
		live := map[api.SessionBinding]AdoptedInstance{}
		physical := map[[2]string]bool{}
		ended := map[string]string{}
		for _, v := range a.Instances {
			if _, ok := live[v.Binding]; ok {
				return ErrBinding
			}
			switch b := v.Binding.(type) {
			case api.OwnedBinding:
				physical[[2]string{b.Server, b.Pane}] = true
			case api.ImportedBinding:
				physical[[2]string{b.Server, b.Pane}] = true
			}
			live[v.Binding] = v
		}
		rows, e := tx.QueryContext(ctx, `SELECT i.id,i.binding,i.profile,i.server_lifetime,i.pane_id,w.provider,w.account,w.conversation,w.native_thread FROM restore_source p JOIN instance i ON p.id=i.id LEFT JOIN writer_claim w ON w.instance=i.id`)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var id, profile string
			var server, pane sql.NullString
			var raw []byte
			var provider, account, conversation, native sql.NullString
			if e = rows.Scan(&id, &raw, &profile, &server, &pane, &provider, &account, &conversation, &native); e != nil {
				return e
			}
			binding, e := api.DecodeSessionBinding(raw)
			if e != nil {
				return e
			}
			v, ok := live[binding]
			if !ok {
				// Offline restore already holds the old gateway, runtime and family gates.
				// A native death is monotone. A missing row or a moved pane is not a death.
				if observe != nil && profile == "" && !provider.Valid && server.Valid && pane.Valid && !physical[[2]string{server.String, pane.String}] {
					stamp, err := observe(ctx, binding)
					if err != nil {
						return err
					}
					if stamp != "" {
						ended[id] = stamp
						continue
					}
				}
				return fmt.Errorf("no current runtime custody proof for restored instance %s", id)
			}
			c := v.Conversation
			if provider.Valid != (c != nil) || c != nil && (!strings.EqualFold(provider.String, c.Provider) || account.String != c.Account || conversation.String != c.Thread || native.String != v.NativeThread) {
				return fmt.Errorf("writer custody changed for %s", id)
			}
			delete(live, binding)
		}
		if e = errors.Join(rows.Err(), rows.Close()); e != nil {
			return e
		}
		if len(live) > 0 {
			return fmt.Errorf("%d live runtime bindings absent from backup; original birth and family custody required", len(live))
		}
		if preview {
			return nil
		}
		if _, e = tx.ExecContext(ctx, "UPDATE instance SET phase='active' WHERE id IN(SELECT id FROM restore_source WHERE phase='active')"); e != nil {
			return e
		}
		for id, stamp := range ended {
			if _, e = tx.ExecContext(ctx, "UPDATE instance SET phase='ended',exit_proof=? WHERE id=?", stamp, id); e != nil {
				return e
			}
		}
		for _, p := range peers {
			if !api.ValidEnrollment(p.Capabilities.Enrollment) || !api.ValidUUID(string(p.Capabilities.StoreIncarnation)) {
				return ErrIncarnation
			}
			if _, e = tx.ExecContext(ctx, `INSERT INTO restore_peer VALUES(?,?,1,'released') ON CONFLICT(enrollment) DO UPDATE SET recovery=excluded.recovery,phase='released'`, p.Capabilities.Enrollment, p.Capabilities.StoreIncarnation); e != nil {
				return e
			}
		}
		if _, e = tx.ExecContext(ctx, "DELETE FROM restore_source"); e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, "UPDATE meta SET restore_pending=0,gated=0 WHERE incarnation=?", inc)
		return e
	})
}

// A fresh backup must exclude work which already holds a durable dispatch.
// Such work could otherwise complete without a subsequent admission check.
func (s *Store) CheckBackupCut(ctx context.Context) error {
	return closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if e := s.checkGate(ctx, tx, s.incarnation); e != nil {
			return e
		}
		var pending bool
		if e := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM instance WHERE phase IN('reserved','dispatching','unresolved','closing')) OR EXISTS(SELECT 1 FROM operation WHERE (kind='launch' AND phase IN('reserved','dispatching')) OR (kind='close' AND phase IN('closing','unresolved','partial')))`).Scan(&pending); e != nil {
			return e
		}
		if pending {
			return fmt.Errorf("outstanding lifecycle operations: %w", ErrFamilyPending)
		}
		_, b, e := familySurvey(ctx, tx)
		if e != nil {
			return e
		}
		if b != "" {
			return fmt.Errorf("outstanding family custody %s: %w", b, ErrFamilyPending)
		}
		return nil
	})
}
