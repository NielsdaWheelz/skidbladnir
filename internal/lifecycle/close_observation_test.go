package lifecycle

import (
	"context"
	"database/sql"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func TestImportedObservationUpdatesWithoutAdmission(t *testing.T) {
	ctx := t.Context()
	host, enrollment := "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32)
	store, err := Create(ctx, t.TempDir(), host, enrollment, api.NewUUID())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := store.db.ExecContext(ctx, "UPDATE meta SET gated=0"); err != nil {
		t.Fatal(err)
	}
	server := "v1-" + strings.Repeat("a", 32) + ".42.84"
	binding := api.ImportedBinding{Server: server, Session: server + ".1", Pane: "%1", Birth: "42.68"}
	row := LiveRow{UpdateOnly: true, Target: api.LiveTarget{Binding: binding}}
	sample := func(want int) []LiveRow {
		t.Helper()
		revision, _, err := store.ReadLiveRows(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.ReconcileCurrentNative(ctx, revision, []LiveRow{row}); err != nil {
			t.Fatal(err)
		}
		_, rows, err := store.ReadLiveRows(ctx)
		if err != nil || len(rows) != want {
			t.Fatalf("rows = %+v, err = %v, want %d rows", rows, err, want)
		}
		return rows
	}
	sample(0)
	row.UpdateOnly = false
	admitted := sample(1)[0]
	row.UpdateOnly = true
	target, _ := admitted.Target.BindingTarget()
	row.Display = &api.Session{Open: api.SessionOpen{Kind: "direct", Target: &target}}
	binding.Birth = "42.69"
	row.Target.Binding = binding
	if wrong := sample(1)[0]; wrong.Display != nil {
		t.Fatal("an observation from another birth updated the admitted row")
	}
	row.Target.Binding = admitted.Target.Binding
	if updated := sample(1)[0]; updated.Target != admitted.Target || !reflect.DeepEqual(updated.Display, row.Display) {
		t.Fatalf("updated row = %+v", updated)
	}
	slot := api.RecoverySessionID(api.NewUUID())
	if err := closeTx(ctx, store.db, func(tx *sql.Tx) error {
		if err := insertRecoverySession(ctx, tx, slot, admitted.Target.Address.Instance, 1, strings.Repeat("1", 64), recoveryIntent{Kind: "shell", CWD: "/work", Server: server, Pane: binding.Pane}); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE recovery_session SET live_executor=? WHERE id=?", store.executor, slot)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	current := sessions.NewCurrentService(store)
	at := time.Now().UTC()
	check := func(sample *api.Session, want api.Session) {
		t.Helper()
		var observations map[api.SessionBinding]sessions.NativeObservation
		var timestamp time.Time
		if sample != nil {
			observations = map[api.SessionBinding]sessions.NativeObservation{admitted.Target.Binding: {Display: *sample}}
			timestamp = at
		}
		current.PublishNative(observations, timestamp)
		page, err := current.Snapshot(ctx, enrollment, "")
		if err != nil || len(page.Rows) != 1 || !reflect.DeepEqual(page.Rows[0].Display, &want) ||
			!page.Rows[0].StatusObservedAt.Equal(timestamp) {
			t.Fatalf("sample = %v: rows = %+v, err = %v, want display %+v", sample, page.Rows, err, want)
		}
	}
	unknown := row.Display.WithoutObservation()
	check(nil, unknown)
	row.Display.Foreground = "vim"
	row.Display.TerminalStatus = api.UnknownStatus(api.ReasonProviderUnrecognized)
	sample(1)
	check(row.Display, *row.Display)
	check(nil, unknown)
	check(row.Display, *row.Display)
}

type delayedCloseExit struct {
	dispatches, observations int
	first, next              api.CloseEffect
}

func (r *delayedCloseExit) CloseTarget(context.Context, api.OperationKey, api.LiveTarget, string, string, api.CloseAuthority) api.CloseEffect {
	r.dispatches++
	return r.first
}

func (r *delayedCloseExit) ObserveCloseTarget(context.Context, api.OperationKey, api.LiveTarget, string, string) (api.CloseEffect, bool) {
	r.observations++
	return r.next, true
}

func TestCheckLeafCloseRetainsRootWhenExitConfirmed(t *testing.T) {
	ctx := t.Context()
	host, enrollment := "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32)
	store, err := Create(ctx, t.TempDir(), host, enrollment, api.NewUUID())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	server := "v1-" + strings.Repeat("a", 32) + ".42.84"
	binding := api.OwnedBinding{Server: server, Session: server + ".1", Pane: "%1", Generation: api.NewUUID()}
	target := api.LiveTarget{Address: api.LiveAddress{Host: host, Enrollment: enrollment, Instance: api.InstanceID(api.NewUUID())}, Binding: binding}
	raw, err := api.EncodeSessionBinding(binding)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "UPDATE meta SET gated=0"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO instance(id,phase,binding) VALUES(?,'active',?)", target.Address.Instance, raw); err != nil {
		t.Fatal(err)
	}
	slot := api.RecoverySessionID(api.NewUUID())
	if err := closeTx(ctx, store.db, func(tx *sql.Tx) error {
		if err := insertRecoverySession(ctx, tx, slot, target.Address.Instance, 1, strings.Repeat("1", 64), recoveryIntent{Kind: "shell", CWD: "/work", Server: server, Pane: binding.Pane}); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE recovery_session SET live_executor=? WHERE id=?", store.executor, slot)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	runtime := &delayedCloseExit{first: api.CloseEffect{Phase: "unresolved", Reason: "raw_exit_unconfirmed", Terminal: "outer_closed"}, next: api.CloseEffect{Phase: "closed", Terminal: "closed", ExitProof: "fixture close"}}
	service := NewCloseService(ctx, store, runtime, nil)
	key := api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}
	first, err := service.Put(ctx, enrollment, key, api.CloseCommand{Kind: "leaf", Target: &target, Mode: "terminal"})
	if err != nil || first.Phase != "unresolved" || first.Root != target.Address {
		t.Fatalf("initial close %+v, err %v", first, err)
	}
	for range 2 {
		closed, err := service.Get(ctx, enrollment, key)
		if err != nil || closed.Phase != "closed" || closed.Root != target.Address {
			t.Fatalf("checked close %+v, want root %+v, err %v", closed, target.Address, err)
		}
	}
	if runtime.dispatches != 1 || runtime.observations != 1 {
		t.Fatalf("dispatched %d times, observed %d times", runtime.dispatches, runtime.observations)
	}
}

func TestDelayedImportedShellExit(t *testing.T) {
	ctx := t.Context()
	store, node := familySurveyOwner(t, "c")
	base := node.Live.Binding.(api.OwnedBinding)
	b := api.ImportedBinding{Server: base.Server, Session: base.Session, Pane: base.Pane, Birth: "42.68"}
	target := api.LiveTarget{Address: node.Live.Address, Binding: b}
	raw, err := api.EncodeSessionBinding(b)
	if err != nil {
		t.Fatal(err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE meta SET gated=0")
	exec("UPDATE recovery_session SET live_executor=? WHERE id=?", store.executor, node.SessionID)
	exec("UPDATE instance SET binding=? WHERE id=?", raw, target.Address.Instance)
	key := api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}
	proof := "tmux_session_closed/" + b.Session + "/" + b.Pane + "/" + b.Birth
	runtime := &delayedCloseExit{first: api.CloseEffect{Phase: "unresolved", Reason: "shell_exit_unconfirmed", Terminal: "outer_closed", ExitProof: proof}}
	service := NewCloseService(ctx, store, runtime, nil)
	closed, err := service.Put(ctx, store.enrollment, key, api.CloseCommand{Kind: "leaf", Target: &target, Mode: "terminal"})
	if err != nil || closed.Phase != api.CloseUnresolved {
		t.Fatalf("initial effect %+v: %v", closed, err)
	}
	check := func(want api.CloseEffect) {
		t.Helper()
		r, err := service.Get(ctx, store.enrollment, key)
		if err != nil || r.Root != target.Address || r.Effect == nil || *r.Effect != want || r.Phase != api.ClosePhase(want.Phase) {
			t.Fatalf("observed %+v / %+v: %v, want %+v", r, r.Effect, err, want)
		}
	}
	runtime.next = api.CloseEffect{Phase: "closed", Terminal: "closed", ExitProof: proof + "/42/69"}
	check(runtime.first)
	runtime.next.ExitProof = proof + "/42/68"
	exec("INSERT INTO writer_claim(provider,account,conversation,native_thread,instance) VALUES('codex',?,?,?,?)", strings.Repeat("c", 64), api.NewUUID(), api.NewUUID(), target.Address.Instance)
	check(runtime.first)
	exec("DELETE FROM writer_claim WHERE instance=?", target.Address.Instance)
	exec("INSERT INTO native_first_input(incarnation,id,instance,owner,target,digest,state,origin) VALUES(?,?,?,?,x'00','fixture','unresolved',x'00')", key.Incarnation, api.NewUUID(), target.Address.Instance, store.enrollment)
	check(runtime.first)
	exec("DELETE FROM native_first_input WHERE instance=?", target.Address.Instance)
	check(runtime.next)
	check(runtime.next)
	if runtime.dispatches != 1 || runtime.observations != 4 {
		t.Fatalf("dispatched %d, observed %d", runtime.dispatches, runtime.observations)
	}
}
