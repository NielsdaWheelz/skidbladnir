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

// Directly connected disposable stores exercise the same prepare/commit/release decisions
// as the serving hosts. Resolution always starts at the requested slot's owner.
type reparentTestOwners map[string]*CloseService

func (o reparentTestOwners) ReadLifecycleParent(ctx context.Context, t api.LiveTarget) (api.ParentBinding, error) {
	return o[t.Address.Host].store.ReadFamilyParent(ctx, t, func(ctx context.Context, slot api.SessionAddress) (api.CloseMember, error) {
		return o[slot.Host].Family(ctx, slot)
	})
}
func (o reparentTestOwners) DeliverReparent(ctx context.Context, c api.ReparentParticipant) (api.ReparentAck, error) {
	g, err := o[c.Grant.Hub.Host].store.ParentGrant(ctx, c.Grant.Operation)
	if err != nil {
		return api.ReparentAck{}, err
	}
	return o[c.Member.Target.Address.Host].store.AcceptReparent(ctx, c, g)
}
func (o reparentTestOwners) ReadMovedExit(ctx context.Context, c api.ParentEndpoint) (api.MovedExit, error) {
	return o[c.Target.Address.Host].store.MovedExit(ctx, c)
}
func (o reparentTestOwners) SettleMovedExit(ctx context.Context, b api.ParentBinding) (api.MovedExit, error) {
	return o[b.Parent.Target.Address.Host].store.SettleMovedExit(ctx, b, o)
}

type lostParentAck struct{ reparentTestOwners }

func (o lostParentAck) SettleMovedExit(ctx context.Context, b api.ParentBinding) (api.MovedExit, error) {
	if _, err := o.reparentTestOwners.SettleMovedExit(ctx, b); err != nil {
		return api.MovedExit{}, err
	}
	return api.MovedExit{}, context.DeadlineExceeded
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
		return NewCloseService(ctx, s, nil, nil)
	}
	born := func(o *CloseService, pane string, slot api.RecoverySessionID) api.LiveTarget {
		t.Helper()
		server := "v1-" + strings.Repeat("1", 32) + ".42.84"
		b := api.OwnedBinding{Server: server, Session: server + ".1", Pane: pane, Generation: api.NewUUID()}
		target := api.LiveTarget{Address: api.LiveAddress{Host: o.store.host, Enrollment: o.store.enrollment, Instance: api.InstanceID(api.NewUUID())}, Binding: b}
		raw, err := api.EncodeSessionBinding(b)
		must(err)
		must(closeTx(ctx, o.store.db, func(tx *sql.Tx) error {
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
	p := api.SessionAddress{Host: parent.store.host, Enrollment: parent.store.enrollment, SessionID: api.RecoverySessionID(api.NewUUID())}
	c := api.SessionAddress{Host: child.store.host, Enrollment: child.store.enrollment, SessionID: api.RecoverySessionID(api.NewUUID())}
	p0, c0 := born(parent, "%1", p.SessionID), born(child, "%1", "")
	a := api.ChildAdmission{ID: api.NewUUID(), Parent: p0, ParentIncarnation: parent.store.Incarnation(), DestinationHost: child.store.host, DestinationEnrollment: child.store.enrollment, Launch: api.OperationKey{Incarnation: child.store.Incarnation(), ID: api.NewUUID()}}
	_, err := parent.ReserveChild(ctx, a)
	must(err)
	must(closeTx(ctx, child.store.db, func(tx *sql.Tx) error {
		for _, phase := range []string{"reserved", "dispatching"} {
			if err := bindBirth(ctx, tx, a, phase, nil); err != nil {
				return err
			}
		}
		return bindBirth(ctx, tx, a, "opened", &c0)
	}))
	parent.peers = birthOwnerPeer{birth: child.BirthStatus}
	physical, err := parent.FinishChild(ctx, a)
	must(err)
	if physical.Phase != "linked" || physical.Child == nil || *physical.Child != c0 || physical.ChildSession != nil {
		t.Fatalf("physical birth requires a completed census: %+v", physical)
	}
	must(closeTx(ctx, child.store.db, func(tx *sql.Tx) error {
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
	child.peers = birthOwnerPeer{finish: bad, status: parent.ChildStatus}
	if err := child.Reconcile(ctx); !errors.Is(err, ErrFamilyChanged) {
		t.Fatalf("wrong echoed child accepted: %v", err)
	}
	b, err := child.BirthStatus(ctx, a)
	must(err)
	if b.ParentSession != nil {
		t.Fatal("failed proof pinned parent")
	}
	child.peers = birthOwnerPeer{finish: parent.FinishChild, status: parent.ChildStatus}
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
	p1 := born(parent, "%2", p.SessionID)
	c1 := born(child, "%2", c.SessionID)
	d, err = parent.FinishChild(ctx, a)
	must(err)
	expect(d)
	b, err = child.BirthStatus(ctx, a)
	must(err)
	expect(b)
	// Only the remote parent host knows whether its original target survived.
	_, err = child.store.db.ExecContext(ctx, "UPDATE recovery_session SET live_executor=?,live_surface='shell' WHERE id=?", child.store.executor, c.SessionID)
	must(err)
	_, remoteRows, err := child.store.ReadCurrent(ctx)
	must(err)
	if len(remoteRows) != 1 || remoteRows[0].State.Kind != "open" || remoteRows[0].Parent != nil || !remoteRows[0].ParentUnresolved {
		t.Fatalf("recovered remote birth published a stale parent: %+v", remoteRows)
	}
	parent.peers = birthOwnerPeer{birth: func(ctx context.Context, a api.ChildAdmission) (api.ChildDisposition, error) {
		proof, err := child.BirthStatus(ctx, a)
		wrong := p
		wrong.Enrollment = c.Enrollment
		proof.ParentSession = &wrong
		return proof, err
	}}
	if _, err := parent.FinishChild(ctx, a); !errors.Is(err, ErrFamilyChanged) {
		t.Fatalf("wrong remote enrollment replaced stored birth: %v", err)
	}
	t.Run("move recovered remote birth", func(t *testing.T) {
		ready := func(o *CloseService, id api.RecoverySessionID) {
			_, err := o.store.db.ExecContext(ctx, "UPDATE recovery_session SET live_executor=?,live_surface='shell' WHERE id=?", o.store.executor, id)
			must(err)
		}
		ready(parent, p.SessionID)
		newSlot := api.RecoverySessionID(api.NewUUID())
		destination := born(parent, "%9", newSlot)
		ready(parent, newSlot)
		peers := reparentTestOwners{parent.store.host: parent, child.store.host: child}
		prior, err := peers.ReadLifecycleParent(ctx, c1)
		must(err)
		if prior.Parent == nil || prior.Parent.Target != p1 || prior.Parent.Session() != p || prior.Revision != a.ID {
			t.Fatal("wrong original membership")
		}
		_, err = child.store.ReadFamilyParent(ctx, c1, func(ctx context.Context, addr api.SessionAddress) (api.CloseMember, error) {
			proof, e := parent.Family(ctx, addr)
			if e == nil {
				proof.Membership.Children[0].Revision = api.NewUUID()
			}
			return proof, e
		})
		if !errors.Is(err, ErrFamilyChanged) {
			t.Fatalf("accepted the wrong remote edge revision: %v", err)
		}
		to, err := peers.ReadLifecycleParent(ctx, destination)
		must(err)
		request := api.ReparentRequest{Hub: parent.store.Capabilities(), Fleet: strings.Repeat("e", 64), Expected: prior, Next: &to.Child}
		key := api.OperationKey{Incarnation: parent.store.Incarnation(), ID: api.NewUUID()}
		grant, err := parent.store.RunReparent(ctx, key, request, peers)
		must(err)
		if grant.Phase != "done" {
			t.Fatalf("move stayed %s: %s", grant.Phase, grant.Reason)
		}
		old, err := parent.store.FamilyMembership(ctx, p1)
		must(err)
		if len(old.Children) != 0 {
			t.Fatal("old parent retained the transferred edge")
		}
		c2 := born(child, "%8", c.SessionID)
		p2 := born(parent, "%8", newSlot)
		ready(parent, newSlot)
		ready(child, c.SessionID)
		now, err := peers.ReadLifecycleParent(ctx, c2)
		must(err)
		if now.Parent == nil || now.Parent.Target != p2 || now.Parent.SessionID != newSlot || now.Revision != "move:"+key.String() {
			t.Fatal("moved membership lost on second recovery")
		}
		oldGrant, err := parent.store.RunReparent(ctx, key, request, peers)
		must(err)
		if !sameParentValue(oldGrant, grant) {
			t.Fatal("old grant changed after a later recovery")
		}
		if _, err := peers.ReadLifecycleParent(ctx, c1); err == nil {
			t.Fatal("superseded child returned current authority")
		}
		if _, err := child.store.MovedExit(ctx, prior.Child); err == nil {
			t.Fatal("natural loss authorized edge cleanup")
		}
		claimed, err := peers.ReadLifecycleParent(ctx, p2)
		must(err)
		cycle := api.ReparentRequest{Hub: parent.store.Capabilities(), Fleet: request.Fleet, Expected: claimed, Next: &now.Child}
		blocked, err := parent.store.RunReparent(ctx, api.OperationKey{Incarnation: key.Incarnation, ID: api.NewUUID()}, cycle, peers)
		must(err)
		if blocked.Phase != "aborted" {
			t.Fatalf("accepted a logical cycle: %+v", blocked)
		}
		var closedOp = api.OperationKey{Incarnation: child.store.incarnation, ID: api.NewUUID()}
		must(closeTx(ctx, child.store.db, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, "INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,instance,phase) VALUES(?,?,'test','close',x'7B7D',x'01',?,'closed')", closedOp.Incarnation, closedOp.ID, c2.Address.Instance); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE recovery_session SET close_incarnation=?,close_id=? WHERE id=?", closedOp.Incarnation, closedOp.ID, c.SessionID); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE instance SET phase='ended',exit_proof='fixture normal close' WHERE id=?", c2.Address.Instance)
			return err
		}))
		must(child.store.ReconcileMoved(ctx, peers))
		// Format 3 kept the old predecessor row after a later move. It
		// remains evidence, not an additional current obligation.
		original, err := api.EncodeJSON(p0)
		must(err)
		archive := "legacy/" + strings.Repeat("1", 64)
		_, err = child.store.db.ExecContext(ctx, "INSERT INTO predecessor_parent(child,parent,edge_key,parent_incarnation) VALUES(?,?,?,?)", c1.Address.Instance, original, archive, parent.store.Incarnation())
		must(err)
		cleanup, err := child.parentCleanup(ctx, c2.Address.Instance)
		must(err)
		if cleanup != "" {
			t.Fatal("superseded predecessor hid the exact edge's settled receipt")
		}
		remaining, err := parent.store.FamilyMembership(ctx, p2)
		must(err)
		if len(remaining.Children) != 0 {
			t.Fatal("terminally closed successor retained a moved edge")
		}
		birth, err := child.BirthStatus(ctx, a)
		must(err)
		expect(birth)
	})
	// Both physical instances exit before the first settlement. A remote HTTP
	// pending error has no Go sentinel, and either response may be lost.
	parent.peers = birthOwnerPeer{birth: child.BirthStatus}
	p.SessionID = api.RecoverySessionID(api.NewUUID())
	c.SessionID = api.RecoverySessionID(api.NewUUID())
	p0, c0 = born(parent, "%4", p.SessionID), born(child, "%4", c.SessionID)
	a.ID, a.Launch.ID, a.Parent = api.NewUUID(), api.NewUUID(), p0
	_, err = parent.ReserveChild(ctx, a)
	must(err)
	must(closeTx(ctx, child.store.db, func(tx *sql.Tx) error {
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
	child.peers = birthOwnerPeer{finish: transportPending, status: func(context.Context, api.ChildAdmission) (api.ChildDisposition, error) {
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
	child.peers = birthOwnerPeer{finish: transportPending, status: parent.ChildStatus}
	must(child.Reconcile(ctx))
	b, err = child.BirthStatus(ctx, a)
	must(err)
	expect(b)
	d, err = parent.ChildStatus(ctx, a)
	must(err)
	if d.Phase != "reserved" || d.Child != nil || d.ChildSession == nil || *d.ChildSession != c || d.ParentSession == nil || *d.ParentSession != p {
		t.Fatalf("logical settlement changed prior physical reservation: %+v", d)
	}
	t.Run("converted remote edge waits for retirement acknowledgement", func(t *testing.T) {
		f, g := owner("d"), owner("e")
		ps, cs := api.RecoverySessionID(api.NewUUID()), api.RecoverySessionID(api.NewUUID())
		parent, child := born(f, "%1", ps), born(g, "%1", cs)
		edge := "legacy/" + strings.Repeat("d", 64)
		address := api.SessionAddress{Host: f.store.host, Enrollment: f.store.enrollment, SessionID: ps}
		pt, err := api.EncodeJSON(parent)
		must(err)
		ct, err := api.EncodeJSON(child)
		must(err)
		_, err = f.store.db.ExecContext(ctx, "INSERT INTO edge(parent,admission,request,state,child,child_slot) VALUES(?,?,x'7b7d','linked',?,?)", parent.Address.Instance, edge, ct, cs)
		must(err)
		must(closeTx(ctx, g.store.db, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, "INSERT INTO predecessor_parent(child,parent,edge_key,parent_incarnation,child_incarnation) VALUES(?,?,?,?,?)",
				child.Address.Instance, pt, edge, f.store.Incarnation(), g.store.Incarnation()); err != nil {
				return err
			}
			return confirmFamilyLink(ctx, tx, cs, api.FamilyLink{Session: address, Revision: edge})
		}))
		pin := func(k string) error {
			return closeTx(ctx, g.store.db, func(tx *sql.Tx) error {
				return confirmFamilyLink(ctx, tx, cs, api.FamilyLink{Session: address, Revision: k})
			})
		}
		must(pin(edge))
		if !errors.Is(pin("legacy/"+strings.Repeat("c", 64)), ErrFamilyChanged) {
			t.Fatal("adoption accepted an already pinned different edge")
		}
		endpoint := api.ParentEndpoint{Target: child, SessionID: cs, Incarnation: g.store.Incarnation()}
		replaced := born(g, "%2", cs)
		born(f, "%2", ps)
		if _, err := g.store.MovedExit(ctx, endpoint); err == nil {
			t.Fatal("physical exit retired a live logical child")
		}
		op := api.OperationKey{Incarnation: g.store.Incarnation(), ID: api.NewUUID()}
		must(closeTx(ctx, g.store.db, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx, "INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,instance,phase) VALUES(?,?,'test','close',x'7B7D',x'01',?,'closed')", op.Incarnation, op.ID, replaced.Address.Instance); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE recovery_session SET close_incarnation=?,close_id=? WHERE id=?", op.Incarnation, op.ID, cs); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, "UPDATE instance SET phase='ended',exit_proof='logical close' WHERE id=?", replaced.Address.Instance)
			return err
		}))
		if !errors.Is(pin(edge), ErrFamilyChanged) {
			t.Fatal("adoption acknowledged a closed slot")
		}
		peers := reparentTestOwners{f.store.host: f, g.store.host: g}
		proof, err := g.store.MovedExit(ctx, endpoint)
		must(err)
		wrong := proof.Binding
		p := *wrong.Parent
		p.SessionID = api.RecoverySessionID(api.NewUUID())
		wrong.Parent = &p
		if _, err := f.store.SettleMovedExit(ctx, wrong, peers); err == nil {
			t.Fatal("wrong parent slot retired a historical edge")
		}
		err = g.store.ReconcileMoved(ctx, lostParentAck{peers})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("missing lost-ack result: %v", err)
		}
		pending, err := g.parentCleanup(ctx, replaced.Address.Instance)
		must(err)
		if pending != "pending" {
			t.Fatal("child reported cleanup before authenticated parent acknowledgement")
		}
		must(g.store.ReconcileMoved(ctx, peers))
		pending, err = g.parentCleanup(ctx, replaced.Address.Instance)
		must(err)
		var state string
		must(f.store.db.QueryRowContext(ctx, "SELECT state FROM edge WHERE admission=?", edge).Scan(&state))
		if pending != "" || state != "retired" {
			t.Fatalf("retirement did not settle: %s %s", pending, state)
		}
	})
	t.Run("same-host current navigation", func(t *testing.T) {
		local := owner("c")
		store := local.store
		pid, cid := api.RecoverySessionID(api.NewUUID()), api.RecoverySessionID(api.NewUUID())
		exec := func(q string, args ...any) { t.Helper(); _, e := store.db.ExecContext(ctx, q, args...); must(e) }
		open := func(pane string, slot api.RecoverySessionID) api.LiveTarget {
			t.Helper()
			target := born(local, pane, slot)
			exec("UPDATE recovery_session SET live_executor=?,live_surface='shell' WHERE id=?", store.executor, slot)
			return target
		}
		p0, c0 := open("%1", pid), open("%2", cid)
		a := api.ChildAdmission{ID: api.NewUUID(), Parent: p0, ParentIncarnation: store.Incarnation(), DestinationHost: local.store.host, DestinationEnrollment: local.store.enrollment, Launch: api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}}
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
		// Freeze an actual branch plan before either endpoint changes.
		key := func() api.OperationKey { return api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()} }
		preview, e := local.Put(ctx, local.store.enrollment, key(), api.CloseCommand{Kind: "leaf", Target: &p0, Mode: "terminal"})
		must(e)
		if preview.Plan == nil {
			t.Fatalf("missing close preview: %+v", preview)
		}
		confirmation, e := local.Put(ctx, local.store.enrollment, key(), api.CloseCommand{Kind: "confirm", Plan: preview.Plan.ID, Digest: preview.Plan.Digest})
		must(e)
		if confirmation.Attempt == nil {
			t.Fatalf("missing frozen attempt: %+v", confirmation)
		}
		q := who(*confirmation.Attempt, preview.Plan.Members[0])
		// A frozen parent participant hides navigation until its abort.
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
		decision, e := local.Decision(ctx, *confirmation.Attempt)
		must(e)
		e = local.decide(ctx, decision, "abort")
		must(e)
		change("abort", &p0)
		p1, c1 := open("%3", pid), open("%4", cid)
		current(&p1)
		p1, c1 = open("%5", pid), open("%6", cid)
		current(&p1)
		linked, err := store.ReadParent(ctx, c1)
		if err != nil || linked.Parent == nil || linked.Parent.Target != p1 || linked.Revision != a.ID {
			t.Fatalf("settled recovered birth did not yield its current parent: %+v %v", linked, err)
		}
		exec("UPDATE recovery_session SET live_executor='' WHERE id=?", pid)
		current(nil)
		exec("UPDATE recovery_session SET live_executor=? WHERE id=?", store.executor, pid)
		exec("UPDATE edge SET child_slot=? WHERE admission=?", api.NewUUID(), a.ID)
		current(nil)
		exec("UPDATE edge SET child_slot=? WHERE admission=?", cid, a.ID)
		exec("INSERT INTO parent_participant(op,instance,grant,phase) VALUES('pending',?,x'01','prepared')", p0.Address.Instance)
		current(nil)
		exec("UPDATE parent_participant SET phase='aborted' WHERE op='pending'")
		current(&p1)
		// The complementary settlement order is a verified logical birth with
		// the historical physical reservation still held after the child's exit.
		exec("UPDATE edge SET state='reserved',child=NULL WHERE admission=?", a.ID)
		current(&p1)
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
		present, err := store.ReadParent(ctx, c1)
		must(err)
		if present.Parent == nil || present.Parent.Target != p1 || present.Child.SessionID != cid || present.Parent.SessionID != pid {
			t.Fatal("lost the settled stable endpoints")
		}
		grant := api.ReparentReceipt{Request: api.ReparentRequest{Expected: present}}
		must(closeTx(ctx, store.db, func(tx *sql.Tx) error { return prepareParent(ctx, tx, store, grant, present.Child) }))
		stale := present.Child
		stale.Target = c0
		if err := closeTx(ctx, store.db, func(tx *sql.Tx) error { return prepareParent(ctx, tx, store, grant, stale) }); err == nil {
			t.Fatal("historical child admitted to a new move")
		}

	})

}
