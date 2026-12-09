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
}
