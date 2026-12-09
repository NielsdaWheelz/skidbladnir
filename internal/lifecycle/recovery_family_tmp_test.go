package lifecycle

import (
	"errors"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestRecoveryFamilyCustody(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	host, enrollment := "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32)
	store, err := Create(ctx, t.TempDir(), host, enrollment, api.NewUUID())
	must(err)
	defer store.Close()
	db, inc := store.db, store.Incarnation()
	s := CloseService{Host: host, Enrollment: enrollment, Store: store}
	tx, err := db.BeginTx(ctx, nil)
	must(err)
	defer tx.Rollback()
	sqlExec := func(q string, args ...any) { t.Helper(); _, err := tx.ExecContext(ctx, q, args...); must(err) }
	sqlExec("UPDATE meta SET gated=0")
	newTarget := func(pane string) api.LiveTarget {
		t.Helper()
		server := "v1-" + strings.Repeat("a", 32) + ".42.84"
		b := api.OwnedBinding{Server: server, Session: server + ".1", Pane: pane, Generation: api.NewUUID()}
		id := api.InstanceID(api.NewUUID())
		raw, err := api.EncodeSessionBinding(b)
		must(err)
		sqlExec("INSERT INTO instance(id,phase,binding) VALUES(?,'active',?)", id, raw)
		return api.LiveTarget{Address: api.LiveAddress{Host: host, Enrollment: enrollment, Instance: id}, Binding: b}
	}
	slotFor := func(who api.LiveTarget) api.RecoverySessionID {
		t.Helper()
		b := who.Binding.(api.OwnedBinding)
		slot := api.RecoverySessionID(api.NewUUID())
		must(insertRecoverySession(ctx, tx, slot, who.Address.Instance, 1, strings.Repeat("1", 64), recoveryIntent{Kind: "shell", CWD: "/work", Server: b.Server, Pane: b.Pane}))
		sqlExec("UPDATE recovery_session SET live_executor=? WHERE id=?", store.executor, slot)
		return slot
	}
	old, unrelated := newTarget("%1"), newTarget("%2")
	parent, other := slotFor(old), slotFor(unrelated)
	child := newTarget("%3")
	childSlot := slotFor(child)
	birth := func(who api.LiveTarget) api.ChildAdmission {
		t.Helper()
		a := api.ChildAdmission{ID: api.NewUUID(), Parent: old, ParentIncarnation: inc, DestinationHost: host, DestinationEnrollment: enrollment, Launch: api.OperationKey{Incarnation: inc, ID: api.NewUUID()}}
		req, err := api.EncodeJSON(a)
		must(err)
		target, err := api.EncodeJSON(who)
		must(err)
		sqlExec("INSERT INTO edge(parent,admission,request,state,child) VALUES(?,?,?,'linked',?)", old.Address.Instance, a.ID, req, target)
		sqlExec("INSERT INTO birth_admission(id,launch,incarnation,request,phase,child,child_instance) VALUES(?,?,?,?,'ended',?,?)", a.ID, a.Launch.ID, inc, req, target, who.Address.Instance)
		sqlExec("UPDATE instance SET phase='ended',exit_proof='fixture loss' WHERE id=?", who.Address.Instance)
		return a
	}
	scoped := birth(child)
	imported := newTarget("%6")
	untracked := birth(imported)
	recover := func(slot api.RecoverySessionID, target api.LiveTarget) {
		t.Helper()
		row, err := recoverySessionAt(ctx, tx, slot)
		must(err)
		sqlExec("UPDATE instance SET phase='ended',exit_proof='fixture loss' WHERE id=?", row.Instance)
		must(bindRecoveryInstance(ctx, tx, row, target.Address.Instance))
		sqlExec("UPDATE recovery_session SET live_executor=? WHERE id=?", store.executor, slot)
	}
	next, otherNext := newTarget("%4"), newTarget("%5")
	recover(parent, next)
	recover(other, otherNext)
	if _, err := s.family(ctx, tx, next); !errors.Is(err, ErrFamilyPending) {
		t.Fatalf("recovered parent treated as a leaf: %v", err)
	}
	if _, err := s.family(ctx, tx, otherNext); err != nil {
		t.Fatalf("unrelated leaf blocked: %v", err)
	}
	// A participant can still commit an edge or a close after its endpoint's
	// runtime is gone. An unrelated family remains usable after each veto.
	oldMove, newMove := newTarget("%7"), newTarget("%8")
	moveSlot := slotFor(oldMove)
	sqlExec("INSERT INTO parent_participant(op,instance,grant,phase) VALUES('move',?,x'01','prepared')", oldMove.Address.Instance)
	recover(moveSlot, newMove)
	if _, err := s.family(ctx, tx, newMove); !errors.Is(err, ErrFamilyPending) {
		t.Fatalf("prepared move allowed leaf close: %v", err)
	}
	sqlExec("UPDATE parent_participant SET phase='aborted' WHERE op='move'")
	if _, err := s.family(ctx, tx, newMove); err != nil {
		t.Fatalf("aborted move still blocks: %v", err)
	}
	sqlExec("INSERT INTO participant(root,plan_incarnation,plan,attempt,instance,digest,phase,receipt) VALUES('fixture','inc','plan','attempt',?,'digest','unresolved',x'01')", oldMove.Address.Instance)
	if _, err := s.family(ctx, tx, newMove); !errors.Is(err, ErrFamilyPending) {
		t.Fatalf("previous close participant allowed leaf close: %v", err)
	}
	sqlExec("UPDATE participant SET phase='aborted' WHERE instance=?", oldMove.Address.Instance)
	if _, err := s.family(ctx, tx, newMove); err != nil {
		t.Fatalf("released close still blocks: %v", err)
	}
	// A delayed *committed* move can still install an edge on the old parent.
	survivor := newTarget("%9")
	survivorSlot := slotFor(survivor)
	survivorEndpoint := api.ParentEndpoint{Target: survivor, Incarnation: inc, SessionID: survivorSlot}
	priorEndpoint := api.ParentEndpoint{Target: oldMove, Incarnation: inc, SessionID: moveSlot}
	late := api.ReparentReceipt{Operation: api.OperationKey{Incarnation: inc, ID: api.NewUUID()}, Request: api.ReparentRequest{
		Expected: api.ParentBinding{Child: survivorEndpoint, Revision: api.BaseParentRevision}, Next: &priorEndpoint,
	}}
	must(applyParent(ctx, tx, late, priorEndpoint))
	must(applyParent(ctx, tx, late, survivorEndpoint))
	node, err := store.familyMembership(ctx, tx, newMove)
	must(err)
	if len(node.Children) != 1 || node.Children[0].Session != survivorEndpoint.Session() {
		t.Fatal("committed move lost across parent recovery")
	}
	back, err := store.readParent(ctx, tx, survivorEndpoint)
	must(err)
	if back.Parent == nil || back.Parent.Target != newMove || back.Parent.SessionID != moveSlot {
		t.Fatal("surviving child lost recovered parent")
	}

	row, err := recoverySessionAt(ctx, tx, parent)
	must(err)
	must(tx.Commit())
	operation := func() api.OperationKey { return api.OperationKey{Incarnation: inc, ID: api.NewUUID()} }
	close, err := s.Put(ctx, enrollment, operation(), api.CloseCommand{Kind: "leaf", Target: &next, Mode: "terminal"})
	if err != nil || close.Phase != "refused" || close.Reason != "pending_family" {
		t.Fatalf("leaf close escaped family gate: %+v, %v", close, err)
	}
	_, err = db.Exec("UPDATE instance SET phase='ended',exit_proof='fixture loss' WHERE id=?", next.Address.Instance)
	must(err)
	discard := func(want string) {
		t.Helper()
		receipt, err := s.Put(ctx, enrollment, operation(), api.CloseCommand{Kind: api.DiscardRecovery, Pending: &row.RecoverySlotRef})
		if err != nil || receipt.Phase != want {
			t.Fatalf("discard: %+v, %v", receipt, err)
		}
	}
	discard("refused")
	// Choosing a verified conversation keeps the slot and cannot lose its family.
	read, err := db.BeginTx(ctx, nil)
	must(err)
	choose, err := recoverySessionAllows(ctx, read, row.RecoverySlotRef, chooseRecoveryGuard)
	must(err)
	must(read.Rollback())
	if !choose {
		t.Fatal("the family close veto also prevented recovery of its conversation")
	}
	for _, a := range []api.ChildAdmission{scoped, untracked} {
		proof, err := s.BirthStatus(ctx, a)
		if err != nil || proof.CanRetire || proof.Historical || proof.Phase != "ended" {
			t.Fatalf("physical exit retired logical child: %+v, %v", proof, err)
		}
		if _, err := s.FinishChild(ctx, a); !errors.Is(err, ErrFamilyPending) {
			t.Fatalf("held edge retired: %v", err)
		}
	}
	for _, item := range []struct {
		a     api.ChildAdmission
		child api.LiveTarget
		slot  api.RecoverySessionID
	}{{scoped, child, childSlot}, {untracked, imported, ""}} {
		// One child had a slot at conversion. The other needs its own completed close.
		k := operation()
		_, err := db.Exec("INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,instance) VALUES(?,?,'owner','close',x'7B7D',x'01','closed',?)", inc, k.ID, item.child.Address.Instance)
		must(err)
		if item.slot != "" {
			_, err = db.Exec("UPDATE recovery_session SET close_incarnation=?,close_id=? WHERE id=?", inc, k.ID, item.slot)
			must(err)
		}
		proof, err := s.BirthStatus(ctx, item.a)
		if err != nil || !proof.CanRetire || proof.Phase != "ended" {
			t.Fatalf("terminal close not acknowledged: %+v, %v", proof, err)
		}
		var before, after int
		must(db.QueryRow("SELECT view_revision FROM meta").Scan(&before))
		got, err := s.FinishChild(ctx, item.a)
		must(db.QueryRow("SELECT view_revision FROM meta").Scan(&after))
		if after <= before {
			t.Fatal("historical edge changed without a new current revision")
		}
		if err != nil || got.Phase != "retired" {
			t.Fatalf("ended intent still held: %+v, %v", got, err)
		}
	}
	discard("closed")
}
