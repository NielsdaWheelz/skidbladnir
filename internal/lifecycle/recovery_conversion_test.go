package lifecycle

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// Keep the last source connection open, with committed frames after a checkpoint.
// A main-file-only copy would silently omit the unsettled work and family grant.
func TestRecoveryUpgradePreservesWALHistory(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	host, enrollment := "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32)
	from, to, inc, id, op := api.NewUUID(), api.NewUUID(), api.NewUUID(), api.NewUUID(), api.NewUUID()
	path := filepath.Join(dir, "lifecycle-"+from+".sqlite")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(path, nil, 0600))
	db, err := connect(path)
	must(err)
	defer db.Close()
	exec := func(q string, args ...any) { t.Helper(); _, err := db.ExecContext(ctx, q, args...); must(err) }
	exec(strings.Replace(hostSchema, "CHECK(format=4)", "CHECK(format=3)", 1) + closeSchema + reparentSchema + cutoverSchema)
	exec("INSERT INTO meta(singleton,format,host,generation,incarnation,gated) VALUES(1,3,?,?,?,0)", host, from, inc)
	exec("PRAGMA wal_checkpoint(TRUNCATE)")
	exec("INSERT INTO instance(id,phase) VALUES(?,'unresolved')", id)
	exec("INSERT INTO writer_claim VALUES('codex','account','thread','public',?)", id)
	receipt := []byte(`{"phase":"unresolved","custody":"held"}`)
	exec("INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,instance,receipt) VALUES(?,?,'owner','launch',x'7B7D',x'F0','unresolved',?,?)", inc, op, id, receipt)
	exec("INSERT INTO parent_grant(op,request,phase) VALUES(?,x'0123','committing')", op)
	exec("INSERT INTO restore_peer VALUES(?,'restore',1,'held')", enrollment)
	exec("INSERT INTO edge(parent,admission,request,state) VALUES(?,'child',x'AB','reserved')", id)
	snapshot, err := api.EncodeJSON(api.PredecessorSnapshot{
		Capabilities: api.HostCapabilities{Protocol: api.LifecycleProtocol, Host: host, Enrollment: enrollment, StoreIncarnation: api.StoreIncarnation(inc)},
		Generation:   from,
	})
	must(err)
	exec("INSERT INTO predecessor_cutover(singleton,snapshot,ledger,decision) VALUES(1,?,x'0123','frozen')", snapshot)
	err = StageRecoveryUpgrade(ctx, dir, host, enrollment, from, api.NewUUID(), func(*Store) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "finish the previous fleet lifecycle cutover") {
		t.Fatal("unfinished predecessor vote was not held", err)
	}
	exec("UPDATE predecessor_cutover SET active=1")
	refused := func(reason string) {
		t.Helper()
		next := api.NewUUID()
		err := StageRecoveryUpgrade(ctx, dir, host, enrollment, from, next, func(*Store) error { return nil })
		if err == nil || !strings.Contains(err.Error(), reason) {
			t.Fatalf("unsafe publication was not refused for %s: %v", reason, err)
		}
		if _, err := os.Stat(filepath.Join(dir, "lifecycle-"+next+".sqlite")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("unsafe upgrade left a published candidate", err)
		}
	}
	refused("settle the existing reparent")
	exec("UPDATE parent_grant SET phase='done' WHERE op=?", op)
	remote := api.LiveTarget{Address: api.LiveAddress{Host: "mh-" + strings.Repeat("c", 32), Enrollment: "d-" + strings.Repeat("d", 32), Instance: api.InstanceID(api.NewUUID())},
		Binding: api.OwnedBinding{Server: "v1-" + strings.Repeat("a", 32) + ".42.84", Session: "v1-" + strings.Repeat("a", 32) + ".42.84.1", Pane: "%2", Generation: api.NewUUID()}}
	raw, err := api.EncodeJSON(remote)
	must(err)
	exec("INSERT INTO edge(parent,admission,request,state,child) VALUES(?,'move:unpaired',x'AB','linked',?)", id, raw)
	refused("unpaired recovery family")
	exec("UPDATE edge SET state='retired' WHERE admission='move:unpaired'")
	archived := api.NewUUID()
	exec("INSERT INTO instance(id,phase,exit_proof) VALUES(?,'ended','old exit')", archived)
	exec("INSERT INTO predecessor_parent(child,parent,edge_key,parent_incarnation) VALUES(?,?,?,?)", archived, raw, "legacy/"+strings.Repeat("1", 64), api.NewUUID())
	exec("INSERT INTO edge(parent,admission,request,state,child) VALUES(?,? ,x'AB','linked',?)", archived, "legacy/"+strings.Repeat("2", 64), raw)
	digest := func(path string) [32]byte {
		t.Helper()
		b, err := os.ReadFile(path)
		must(err)
		return sha256.Sum256(b)
	}
	head, wal := digest(path), digest(path+"-wal")
	foreign := api.NewUUID()
	wantRefusal := errors.New("coverage incomplete")
	err = StageRecoveryUpgrade(ctx, dir, host, enrollment, from, foreign, func(*Store) error { return wantRefusal })
	if !errors.Is(err, wantRefusal) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "lifecycle-"+foreign+".sqlite")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed census published a candidate", err)
	}
	must(StageRecoveryUpgrade(ctx, dir, host, enrollment, from, to, func(s *Store) error {
		var gated bool
		must(s.db.QueryRowContext(ctx, "SELECT gated FROM meta").Scan(&gated))
		if !gated {
			t.Fatal("census was not gated")
		}
		return nil
	}))
	if digest(path) != head || digest(path+"-wal") != wal {
		t.Fatal("source bytes changed")
	}
	newStore, err := Open(ctx, dir, host, enrollment, to)
	must(err)
	defer newStore.Close()
	vote, complete, err := newStore.PredecessorPublication(ctx)
	must(err)
	if !complete || vote.SnapshotDigest != closeDigest(snapshot) || vote.Snapshot.Generation != from || vote.Decision != "frozen" {
		t.Fatal("lagging peer lost its original frozen publication")
	}
	var got []byte
	var claims, edges, grants, archivedParents, slots, holds int
	var physical string
	var gated bool
	must(newStore.db.QueryRowContext(ctx, `SELECT generation,gated,(SELECT receipt FROM operation WHERE incarnation=? AND id=? AND phase='unresolved'),
		(SELECT count(*) FROM writer_claim WHERE instance=?),(SELECT count(*) FROM edge WHERE admission='child' AND state='reserved'),
		(SELECT count(*) FROM parent_grant WHERE op=? AND request=x'0123' AND phase='done'),
		(SELECT count(*) FROM predecessor_parent p JOIN edge e ON e.parent=p.child WHERE p.child=? AND p.parent=? AND e.state='linked'),
		(SELECT count(*) FROM recovery_session),(SELECT count(*) FROM restore_peer WHERE phase='held') FROM meta`,
		inc, op, id, op, archived, raw).Scan(&physical, &gated, &got, &claims, &edges, &grants, &archivedParents, &slots, &holds))
	if physical != to || gated || string(newStore.Incarnation()) != inc || !bytes.Equal(got, receipt) || claims != 1 || edges != 1 || grants != 1 || archivedParents != 1 || slots != 0 || holds != 1 {
		t.Fatal("clone changed identity, custody, gate or receipts, or invented recovery slots")
	}
}
