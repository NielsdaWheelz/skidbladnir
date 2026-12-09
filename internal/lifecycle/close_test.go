package lifecycle

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type pendingCloseRuntime struct {
	t                *testing.T
	key              api.OperationKey
	address          api.LiveAddress
	closes, observes int
}

func (r *pendingCloseRuntime) CloseTarget(_ context.Context, key api.OperationKey, target api.LiveTarget, _, _ string, _ api.CloseAuthority) api.CloseEffect {
	r.closes++
	r.check(key, target.Address)
	return api.CloseEffect{Phase: api.EffectPending}
}

func (r *pendingCloseRuntime) ObserveCloseTarget(_ context.Context, key api.OperationKey, target api.LiveTarget, _, _ string) (api.CloseEffect, bool) {
	r.observes++
	r.check(key, target.Address)
	return api.CloseEffect{Phase: api.EffectClosed, Writer: "provider_released", ExitProof: "exact writer exit"}, true
}

func (r *pendingCloseRuntime) check(key api.OperationKey, address api.LiveAddress) {
	r.t.Helper()
	if key != r.key || address != r.address {
		r.t.Fatalf("close changed operation or target: %v %v", key, address)
	}
}

func TestPendingManagedCloseReconcilesItsOriginalTarget(t *testing.T) {
	ctx := t.Context()
	address := api.LiveAddress{Host: "mh-" + strings.Repeat("b", 32), Enrollment: "d-" + strings.Repeat("a", 32), Instance: api.InstanceID(api.NewUUID())}
	store, err := Create(ctx, t.TempDir(), address.Host, address.Enrollment, api.NewUUID())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.SetGate(ctx, false); err != nil {
		t.Fatal(err)
	}
	account := strings.Repeat("a", 64)
	target := api.LiveTarget{Address: address, Binding: api.ManagedBinding{
		Conversation: api.NewUUID(), Account: api.BoundSubscriber(account), Epoch: api.NewUUID(),
	}}
	binding, err := api.EncodeSessionBinding(target.Binding)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO instance(id,runtime_birth,phase,binding) VALUES(?,?,'active',?)", address.Instance, api.NewUUID(), binding); err != nil {
		t.Fatal(err)
	}
	if _, err := store.db.ExecContext(ctx, "INSERT INTO writer_claim(provider,account,conversation,native_thread,instance) VALUES('codex',?,?,?,?)",
		account, target.Binding.(api.ManagedBinding).Conversation, api.NewUUID(), address.Instance); err != nil {
		t.Fatal(err)
	}
	slot := api.RecoverySessionID(api.NewUUID())
	if err := closeTx(ctx, store.db, func(tx *sql.Tx) error {
		if err := insertRecoverySession(ctx, tx, slot, address.Instance, 1, closeDigest(binding), recoveryIntent{Kind: "managed", Reason: "fixture"}); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "UPDATE recovery_session SET live_executor=? WHERE id=?", store.executor, slot)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	key := api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}
	runtime := &pendingCloseRuntime{t: t, key: key, address: address}
	service := NewCloseService(ctx, store, runtime, nil)
	command := api.CloseCommand{Kind: "leaf", Target: &target, Mode: "managed", RunAs: api.CloseSelectedLogin}
	if pending, err := service.Put(ctx, address.Enrollment, key, command); err != nil || pending.Phase != api.CloseClosing {
		t.Fatalf("expected a pending close: %+v, %v", pending, err)
	}
	for range 2 {
		closed, err := service.Get(ctx, address.Enrollment, key)
		if err != nil || closed.Root != address || closed.Phase != api.CloseClosed ||
			closed.Effect == nil || closed.Effect.ExitProof != "exact writer exit" {
			t.Fatalf("original close was not confirmed for its exact target: %+v, %v", closed, err)
		}
	}
	if runtime.closes != 1 || runtime.observes != 1 {
		t.Fatalf("expected one close effect and one reconciliation, got %d and %d", runtime.closes, runtime.observes)
	}
}
