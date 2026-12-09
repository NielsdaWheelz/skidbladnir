package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type birthOwnerPeer struct {
	ClosePeers
	birth  func(context.Context, api.ChildAdmission) (api.ChildDisposition, error)
	finish func(context.Context, api.ChildAdmission) (api.ChildDisposition, error)
	status func(context.Context, api.ChildAdmission) (api.ChildDisposition, error)
}

func (p birthOwnerPeer) BirthStatus(c context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
	return p.birth(c, a)
}
func (p birthOwnerPeer) FinishChild(c context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
	return p.finish(c, a)
}
func (p birthOwnerPeer) LifecycleParentStatus(c context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
	return p.status(c, a)
}

func TestBirthMembershipAcrossRecovery(t *testing.T) {
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	owner := func(letter string) *CloseService {
		t.Helper()
		h, e := "mh-"+strings.Repeat(letter, 32), "d-"+strings.Repeat(letter, 32)
		s, err := Create(ctx, t.TempDir(), h, e, api.NewUUID())
		must(err)
		t.Cleanup(func() { must(s.Close()) })
		_, err = s.db.Exec("UPDATE meta SET gated=0")
		must(err)
		return &CloseService{Store: s, Host: h, Enrollment: e}
	}
	born := func(o *CloseService, pane string, slot api.RecoverySessionID) api.LiveTarget {
		t.Helper()
		server := "v1-" + strings.Repeat("1", 32) + ".42.84"
		b := api.OwnedBinding{Server: server, Session: server + ".1", Pane: pane, Generation: api.NewUUID()}
		target := api.LiveTarget{Address: api.LiveAddress{Host: o.Host, Enrollment: o.Enrollment, Instance: api.InstanceID(api.NewUUID())}, Binding: b}
		raw, err := api.EncodeSessionBinding(b)
		must(err)
		must(closeTx(ctx, o.Store.db, func(tx *sql.Tx) error {
			if _, err := tx.Exec("INSERT INTO instance(id,phase,binding) VALUES(?,'active',?)", target.Address.Instance, raw); err != nil {
				return err
			}
			if slot == "" {
				return nil
			}
			old, err := recoverySessionAt(ctx, tx, slot)
			if errors.Is(err, sql.ErrNoRows) {
				return insertRecoverySession(ctx, tx, slot, target.Address.Instance, 1, strings.Repeat("1", 64), recoveryIntent{Kind: "shell", CWD: "/work", Pane: pane, Server: server})
			}
			if err != nil {
				return err
			}
			if _, err = tx.Exec("UPDATE instance SET phase='ended',exit_proof='fixture loss' WHERE id=?", old.Instance); err != nil {
				return err
			}
			return bindRecoveryInstance(ctx, tx, old, target.Address.Instance)
		}))
		return target
	}
	parent, child := owner("a"), owner("b")
	p := api.SessionAddress{Host: parent.Host, Enrollment: parent.Enrollment, SessionID: api.RecoverySessionID(api.NewUUID())}
	c := api.SessionAddress{Host: child.Host, Enrollment: child.Enrollment, SessionID: api.RecoverySessionID(api.NewUUID())}
	p0, c0 := born(parent, "%1", p.SessionID), born(child, "%1", "")
	a := api.ChildAdmission{ID: api.NewUUID(), Parent: p0, ParentIncarnation: parent.Store.Incarnation(), DestinationHost: child.Host, DestinationEnrollment: child.Enrollment, Launch: api.OperationKey{Incarnation: child.Store.Incarnation(), ID: api.NewUUID()}}
	_, err := parent.ReserveChild(ctx, a)
	must(err)
	must(closeTx(ctx, child.Store.db, func(tx *sql.Tx) error {
		for _, phase := range []string{"reserved", "dispatching"} {
			if err := bindBirth(ctx, tx, a, phase, nil); err != nil {
				return err
			}
		}
		return bindBirth(ctx, tx, a, "opened", &c0)
	}))
	parent.Peers = birthOwnerPeer{birth: child.BirthStatus}
	physical, err := parent.FinishChild(ctx, a)
	must(err)
	if physical.Phase != "linked" || physical.Child == nil || *physical.Child != c0 || physical.ChildSession != nil {
		t.Fatalf("physical birth requires a completed census: %+v", physical)
	}
	must(closeTx(ctx, child.Store.db, func(tx *sql.Tx) error {
		b := c0.Binding.(api.OwnedBinding)
		return insertRecoverySession(ctx, tx, c.SessionID, c0.Address.Instance, 1, strings.Repeat("1", 64), recoveryIntent{Kind: "shell", CWD: "/work", Pane: b.Pane, Server: b.Server})
	}))
	bad := func(ctx context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
		d, err := parent.FinishChild(ctx, a)
		if err == nil {
			wrong := c
			wrong.SessionID = api.RecoverySessionID(api.NewUUID())
			d.ChildSession = &wrong
		}
		return d, err
	}
	child.Peers = birthOwnerPeer{finish: bad, status: parent.ChildStatus}
	if err := child.Reconcile(ctx); !errors.Is(err, ErrFamilyChanged) {
		t.Fatalf("wrong echoed child accepted: %v", err)
	}
	b, err := child.BirthStatus(ctx, a)
	must(err)
	if b.ParentSession != nil {
		t.Fatal("failed proof pinned parent")
	}
	child.Peers = birthOwnerPeer{finish: parent.FinishChild, status: parent.ChildStatus}
	must(child.Reconcile(ctx))
	expect := func(s api.ChildDisposition) {
		t.Helper()
		if s.Admission != a || s.Child == nil || *s.Child != c0 || s.ParentSession == nil || *s.ParentSession != p || s.ChildSession == nil || *s.ChildSession != c {
			t.Fatalf("birth identity changed: %+v", s)
		}
	}
	b, err = child.BirthStatus(ctx, a)
	must(err)
	expect(b)
	d, err := parent.ChildStatus(ctx, a)
	must(err)
	expect(d)
	born(parent, "%2", p.SessionID)
	born(child, "%2", c.SessionID)
	d, err = parent.FinishChild(ctx, a)
	must(err)
	expect(d)
	b, err = child.BirthStatus(ctx, a)
	must(err)
	expect(b)
	// Only the remote parent host knows whether its original target survived.
	_, err = child.Store.db.ExecContext(ctx, "UPDATE recovery_session SET live_executor=?,live_surface='shell' WHERE id=?", child.Store.executor, c.SessionID)
	must(err)
	_, remoteRows, err := child.Store.ReadCurrent(ctx)
	must(err)
	if len(remoteRows) != 1 || remoteRows[0].State.Kind != "open" || remoteRows[0].Parent != nil || !remoteRows[0].ParentUnresolved {
		t.Fatalf("recovered remote birth published a stale parent: %+v", remoteRows)
	}
	parent.Peers = birthOwnerPeer{birth: func(ctx context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
		proof, err := child.BirthStatus(ctx, a)
		wrong := p
		wrong.Enrollment = c.Enrollment
		proof.ParentSession = &wrong
		return proof, err
	}}
	if _, err := parent.FinishChild(ctx, a); !errors.Is(err, ErrFamilyChanged) {
		t.Fatalf("wrong remote enrollment replaced stored birth: %v", err)
	}
	// Both physical instances exit before the first settlement. A remote HTTP
	// pending error has no Go sentinel, and either response may be lost.
	parent.Peers = birthOwnerPeer{birth: child.BirthStatus}
	p.SessionID = api.RecoverySessionID(api.NewUUID())
	c.SessionID = api.RecoverySessionID(api.NewUUID())
	p0, c0 = born(parent, "%4", p.SessionID), born(child, "%4", c.SessionID)
	a.ID, a.Launch.ID, a.Parent = api.NewUUID(), api.NewUUID(), p0
	_, err = parent.ReserveChild(ctx, a)
	must(err)
	must(closeTx(ctx, child.Store.db, func(tx *sql.Tx) error {
		for _, phase := range []string{"reserved", "dispatching"} {
			if err := bindBirth(ctx, tx, a, phase, nil); err != nil {
				return err
			}
		}
		if err := bindBirth(ctx, tx, a, "opened", &c0); err != nil {
			return err
		}
		return bindBirth(ctx, tx, a, "ended", &c0)
	}))
	born(parent, "%5", p.SessionID)
	born(child, "%5", c.SessionID)
	unavailable := errors.New("parent status unavailable")
	transportPending := func(ctx context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
		_, err := parent.FinishChild(ctx, a)
		if !errors.Is(err, ErrFamilyPending) {
			t.Fatalf("physically ended birth reopened: %v", err)
		}
		return api.ChildDisposition{}, errors.New("remote lifecycle_pending (503)")
	}
	child.Peers = birthOwnerPeer{finish: transportPending, status: func(context.Context, api.ChildAdmission) (api.ChildDisposition, error) {
		return api.ChildDisposition{}, unavailable
	}}
	if !errors.Is(child.Reconcile(ctx), unavailable) {
		t.Fatal("unavailable owner read accepted")
	}
	b, err = child.BirthStatus(ctx, a)
	must(err)
	if b.ParentSession != nil {
		t.Fatal("remote failure pinned a parent")
	}
	child.Peers = birthOwnerPeer{finish: transportPending, status: parent.ChildStatus}
	must(child.Reconcile(ctx))
	b, err = child.BirthStatus(ctx, a)
	must(err)
	expect(b)
	d, err = parent.ChildStatus(ctx, a)
	must(err)
	if d.Phase != "reserved" || d.Child != nil || d.ChildSession == nil || *d.ChildSession != c || d.ParentSession == nil || *d.ParentSession != p {
		t.Fatalf("logical settlement changed prior physical reservation: %+v", d)
	}
	t.Run("same-host current navigation", func(t *testing.T) {
		local := owner("c")
		store := local.Store
		pid, cid := api.RecoverySessionID(api.NewUUID()), api.RecoverySessionID(api.NewUUID())
		exec := func(q string, args ...any) { t.Helper(); _, e := store.db.ExecContext(ctx, q, args...); must(e) }
		open := func(pane string, slot api.RecoverySessionID) api.LiveTarget {
			t.Helper()
			target := born(local, pane, slot)
			exec("UPDATE recovery_session SET live_executor=?,live_surface='shell' WHERE id=?", store.executor, slot)
			return target
		}
		p0, c0 := open("%1", pid), open("%2", cid)
		a := api.ChildAdmission{ID: api.NewUUID(), Parent: p0, ParentIncarnation: store.Incarnation(), DestinationHost: local.Host, DestinationEnrollment: local.Enrollment, Launch: api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}}
		_, e := local.ReserveChild(ctx, a)
		must(e)
		must(closeTx(ctx, store.db, func(tx *sql.Tx) error {
			for _, phase := range []string{"reserved", "dispatching"} {
				if err := bindBirth(ctx, tx, a, phase, nil); err != nil {
					return err
				}
			}
			return bindBirth(ctx, tx, a, "opened", &c0)
		}))
		// The original process opened; its parent acknowledged the physical edge.
		// Its local reciprocal slot confirmation is still in flight.
		_, e = local.FinishChild(ctx, a)
		must(e)
		current := func(want *api.LiveTarget) uint64 {
			t.Helper()
			revision, rows, e := store.ReadCurrent(ctx)
			must(e)
			for _, row := range rows {
				if row.Slot.SessionID == cid {
					if row.State.Kind != "open" || row.ParentUnresolved != (want == nil) || (row.Parent == nil) != (want == nil) || want != nil && (*row.Parent != *want || row.ParentRevision != a.ID) {
						t.Fatalf("current child: parent=%+v unresolved=%t revision=%q, want %+v", row.Parent, row.ParentUnresolved, row.ParentRevision, want)
					}
					return revision
				}
			}
			t.Fatal("missing current child")
			return 0
		}
		// Freeze an actual branch plan before either endpoint changes.
		key := func() api.OperationKey { return api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()} }
		preview, e := local.Put(ctx, local.Enrollment, key(), api.CloseCommand{Kind: "leaf", Target: &p0, Mode: "terminal"})
		must(e)
		if preview.Plan == nil {
			t.Fatalf("missing close preview: %+v", preview)
		}
		confirmation, e := local.Put(ctx, local.Enrollment, key(), api.CloseCommand{Kind: "confirm", Plan: preview.Plan.ID, Digest: preview.Plan.Digest})
		must(e)
		if confirmation.Attempt == nil {
			t.Fatalf("missing frozen attempt: %+v", confirmation)
		}
		q := who(*confirmation.Attempt, preview.Plan.Members[0])
		c1 := open("%4", cid)
		before := current(nil)
		must(local.Reconcile(ctx))
		after := current(&p0)
		if after <= before {
			t.Fatal("first reciprocal confirmation did not advance current revision")
		}
		must(local.Reconcile(ctx))
		if current(&p0) != after {
			t.Fatal("repeated settlement changed view revision")
		}
		// A delayed prepare can still acquire the surviving parent's fence.
		// The old child prevents committing that old plan; its successor's
		// navigation must reflect both the hold and the subsequent release.
		change := func(action string, want *api.LiveTarget) uint64 {
			t.Helper()
			prior, signal := store.WatchCurrent()
			_, e := local.Participant(ctx, q, action)
			must(e)
			next := current(want)
			if next <= prior {
				t.Fatalf("%s left current revision at %d", action, next)
			}
			select {
			case <-signal:
			default:
				t.Fatalf("%s did not wake current reader", action)
			}
			_, e = local.Participant(ctx, q, action)
			must(e)
			if current(want) != next {
				t.Fatalf("duplicate %s advanced revision", action)
			}
			return next
		}
		change("prepare", nil)
		_, e = local.Decide(ctx, *confirmation.Attempt, "abort")
		must(e)
		change("abort", &p0)
		p1 := open("%3", pid)
		current(&p1)
		p1, c1 = open("%5", pid), open("%6", cid)
		current(&p1)
		exec("UPDATE recovery_session SET live_executor='' WHERE id=?", pid)
		current(nil)
		exec("UPDATE recovery_session SET live_executor=? WHERE id=?", store.executor, pid)
		exec("UPDATE birth_admission SET parent_slot=? WHERE id=?", api.NewUUID(), a.ID)
		current(nil)
		exec("UPDATE birth_admission SET parent_slot=? WHERE id=?", pid, a.ID)
		exec("INSERT INTO parent_participant(op,instance,grant,phase) VALUES('pending',?,x'01','prepared')", p0.Address.Instance)
		current(nil)
		exec("UPDATE parent_participant SET phase='aborted' WHERE op='pending'")
		current(&p1)
		// The complementary settlement order is a verified logical birth with
		// the historical physical reservation still held after the child's exit.
		exec("UPDATE edge SET state='reserved',child=NULL WHERE admission=?", a.ID)
		current(nil)
		exec("UPDATE birth_admission SET phase='ended' WHERE id=?", a.ID)
		current(&p1)
		encoded, e := api.EncodeJSON(c0)
		must(e)
		exec("UPDATE edge SET state='linked',child=? WHERE admission=?", encoded, a.ID)
		b, e := local.BirthStatus(ctx, a)
		must(e)
		d, e := local.ChildStatus(ctx, a)
		must(e)
		for _, d := range []api.ChildDisposition{b, d} {
			if d.Admission != a || d.Child == nil || *d.Child != c0 {
				t.Fatal("changed original birth receipt")
			}
		}
		if _, err := store.ReadParent(ctx, c1); !errors.Is(err, ErrFamilyPending) {
			t.Fatalf("reparent authority admitted displayed child: %v", err)
		}
		childEndpoint := api.ParentEndpoint{Target: c1, Incarnation: store.Incarnation()}
		parentEndpoint := api.ParentEndpoint{Target: p1, Incarnation: store.Incarnation()}
		grant := api.ReparentReceipt{Request: api.ReparentRequest{Expected: api.ParentBinding{Child: childEndpoint, Parent: &parentEndpoint, Revision: a.ID}}}
		if err := closeTx(ctx, store.db, func(tx *sql.Tx) error { return prepareParent(ctx, tx, store, grant, childEndpoint) }); !errors.Is(err, ErrFamilyPending) {
			t.Fatalf("reparent prepare admitted navigation projection: %v", err)
		}
		r, e := local.Put(ctx, local.Enrollment, api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}, api.CloseCommand{Kind: "leaf", Target: &p1, Mode: "terminal"})
		if e != nil || r.Reason != "pending_family" {
			t.Fatalf("leaf close admitted displayed parent: %+v %v", r, e)
		}
		exec("INSERT INTO moved_parent(child,child_endpoint,parent,revision) VALUES(?,x'7b7d',NULL,'later-detach')", c0.Address.Instance)
		current(nil)
	})

}
