package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type groupCloseFixture struct{ dispatched []api.LiveTarget }

func (f *groupCloseFixture) CloseTarget(_ context.Context, _ api.OperationKey, target api.LiveTarget, _, _ string, _ api.CloseAuthority) api.CloseEffect {
	f.dispatched = append(f.dispatched, target)
	return api.CloseEffect{Phase: "closed", Terminal: "closed", ExitProof: "fixture effect"}
}

func (f *groupCloseFixture) ObserveCloseTarget(context.Context, api.OperationKey, api.LiveTarget, string, string) (api.CloseEffect, bool) {
	return api.CloseEffect{}, false
}

func TestCloseRestoredGroup(t *testing.T) {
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
	t.Cleanup(func() { must(store.Close()) })
	runtime := &groupCloseFixture{}
	s := NewCloseService(ctx, store, runtime, nil)
	_, err = store.db.ExecContext(ctx, "UPDATE meta SET gated=0")
	must(err)
	key := func() api.OperationKey { return api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()} }
	open := func(slot api.RecoverySessionID, pane string) api.LiveTarget {
		t.Helper()
		server := "v1-" + strings.Repeat("a", 32) + ".42.84"
		b := api.OwnedBinding{Server: server, Session: server + ".1", Pane: pane, Generation: api.NewUUID()}
		target := api.LiveTarget{Address: api.LiveAddress{Host: host, Enrollment: enrollment, Instance: api.InstanceID(api.NewUUID())}, Binding: b}
		raw, err := api.EncodeSessionBinding(b)
		must(err)
		must(closeTx(ctx, store.db, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "INSERT INTO instance(id,phase,binding) VALUES(?,'active',?)", target.Address.Instance, raw)
			must(err)
			old, err := recoverySessionAt(ctx, tx, slot)
			if errors.Is(err, sql.ErrNoRows) {
				must(insertRecoverySession(ctx, tx, slot, target.Address.Instance, 1, strings.Repeat("1", 64), recoveryIntent{Kind: "shell", Server: server, Pane: pane, CWD: "/work"}))
			} else {
				must(err)
				_, err = tx.ExecContext(ctx, "UPDATE instance SET phase='ended',exit_proof='fixture loss' WHERE id=?", old.Instance)
				must(err)
				must(bindRecoveryInstance(ctx, tx, old, target.Address.Instance))
			}
			_, err = tx.ExecContext(ctx, "UPDATE recovery_session SET live_executor=?,live_surface='shell' WHERE id=?", store.executor, slot)
			return err
		}))
		return target
	}
	p, c := api.RecoverySessionID(api.NewUUID()), api.RecoverySessionID(api.NewUUID())
	p0, c0 := open(p, "%1"), open(c, "%2")
	a := api.ChildAdmission{ID: api.NewUUID(), Parent: p0, ParentIncarnation: store.Incarnation(), DestinationHost: host, DestinationEnrollment: enrollment, Launch: key()}
	_, err = s.ReserveChild(ctx, a)
	must(err)
	must(closeTx(ctx, store.db, func(tx *sql.Tx) error {
		must(bindBirth(ctx, tx, a, "reserved", nil))
		must(bindBirth(ctx, tx, a, "dispatching", nil))
		return bindBirth(ctx, tx, a, "opened", &c0)
	}))
	must(s.Reconcile(ctx))
	p1, c1 := open(p, "%3"), open(c, "%4")
	preview := func(parent, child api.LiveTarget) api.ClosePlan {
		t.Helper()
		r, err := s.Put(ctx, enrollment, key(), api.CloseCommand{Kind: "leaf", Target: &parent, Mode: "terminal"})
		must(err)
		if r.Plan == nil || len(r.Plan.Members) != 2 || r.Plan.Members[0].Target != parent || r.Plan.Members[1].Target != child {
			t.Fatalf("restored group not planned against both current executions: %+v", r)
		}
		return *r.Plan
	}
	confirm := func(plan api.ClosePlan) api.CloseAttempt {
		t.Helper()
		r, err := s.Put(ctx, enrollment, key(), api.CloseCommand{Kind: "confirm", Plan: plan.ID, Digest: plan.Digest})
		must(err)
		if r.Attempt == nil {
			t.Fatalf("missing confirmation: %+v", r)
		}
		return *r.Attempt
	}
	old := preview(p1, c1)
	stale := confirm(old)
	c2 := open(c, "%6")
	root, child := who(stale, old.Members[0]), who(stale, old.Members[1])
	_, err = s.Participant(ctx, root, "prepare")
	must(err)
	if r, err := s.Participant(ctx, child, "prepare"); err != nil || r.Phase != api.MemberRefused {
		t.Fatalf("old attempt followed the replacement: %+v, %v", r, err)
	}
	must(s.reconcileFamily(ctx, enrollment, stale))
	staleDecision, err := s.Decision(ctx, stale)
	must(err)
	if staleDecision.Decision != "abort" {
		t.Fatal("committed without the exact child")
	}
	_, err = s.Participant(ctx, root, "abort")
	must(err)
	p2 := open(p, "%5")
	_, err = store.db.ExecContext(ctx, "UPDATE recovery_session SET live_executor='' WHERE id=?", c)
	must(err)
	blocked, err := s.Put(ctx, enrollment, key(), api.CloseCommand{Kind: "leaf", Target: &p2, Mode: "terminal"})
	must(err)
	if blocked.Phase != "refused" || len(runtime.dispatched) != 0 {
		t.Fatalf("pending child fell out of its group: %+v", blocked)
	}
	_, err = store.db.ExecContext(ctx, "UPDATE recovery_session SET live_executor=? WHERE id=?", store.executor, c)
	must(err)
	plan := preview(p2, c2)
	attempt := confirm(plan)
	root, child = who(attempt, plan.Members[0]), who(attempt, plan.Members[1])
	for _, q := range []api.CloseParticipant{root, child} {
		_, err := s.Participant(ctx, q, "prepare")
		must(err)
	}
	decision, err := s.Decision(ctx, attempt)
	must(err)
	must(s.decide(ctx, decision, "commit"))
	if _, err := s.Participant(ctx, root, "execute"); !errors.Is(err, ErrFamilyPending) {
		t.Fatalf("root executed before child: %v", err)
	}
	for _, q := range []api.CloseParticipant{child, root, child} {
		receipt, err := s.Participant(ctx, q, "execute")
		must(err)
		if receipt.Phase != "closed" {
			t.Fatalf("exact close not recorded: %+v", receipt)
		}
		if q == child && receipt.ParentCleanup != "pending" {
			t.Fatalf("closed successor hid its outstanding original edge: %+v", receipt)
		}
	}
	// One pass retires the birth edge. The next publishes its settled owner receipt.
	for range 2 {
		must(s.Reconcile(ctx))
	}
	closed, err := s.Get(ctx, enrollment, api.OperationKey{Incarnation: store.Incarnation(), ID: attempt.ID})
	must(err)
	if closed.Phase != "closed" || closed.ParentCleanup != "" {
		t.Fatalf("closed group never settled: %+v", closed)
	}
	if !slices.Equal(runtime.dispatched, []api.LiveTarget{c2, p2}) {
		t.Fatalf("unexpected close effects: %+v", runtime.dispatched)
	}
}
