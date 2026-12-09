package lifecycle

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type delayedCloseExit struct{ dispatches, observations int }

func (r *delayedCloseExit) CloseTarget(context.Context, api.OperationKey, api.LiveTarget, string, string, api.CloseAuthority) api.CloseEffect {
	r.dispatches++
	return api.CloseEffect{Phase: "unresolved", Reason: "raw_exit_unconfirmed", Terminal: "outer_closed"}
}

func (r *delayedCloseExit) ObserveCloseTarget(context.Context, api.OperationKey, api.LiveTarget, string, string) (api.CloseEffect, bool) {
	r.observations++
	return api.CloseEffect{Phase: "closed", Terminal: "closed", ExitProof: "fixture close"}, true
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
	runtime := &delayedCloseExit{}
	service := CloseService{Store: store, Host: host, Enrollment: enrollment, Runtime: runtime}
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
