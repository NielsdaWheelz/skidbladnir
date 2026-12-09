package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

type unavailableReplacementRuntime struct {
	LaunchRuntime
	revoked bool
}

func (unavailableReplacementRuntime) CreateLifecycleAgent(context.Context, sessions.LifecycleLaunchPermit, api.AgentLaunchRequest, group.Label) (sessions.LifecycleAgentResult, error) {
	return sessions.LifecycleAgentResult{}, sessions.ErrAgentLaunchPreflightUnavailable
}

func (r unavailableReplacementRuntime) RevokeLifecycleLaunch(context.Context, sessions.LifecycleLaunchPermit) (bool, error) {
	return r.revoked, nil
}

func TestManagedWriterReplacementArmsExactlyOnce(t *testing.T) {
	ctx := t.Context()
	host, enrollment := "mh-"+strings.Repeat("b", 32), "d-"+strings.Repeat("a", 32)
	store, err := Create(ctx, t.TempDir(), host, enrollment, api.NewUUID())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if err := store.SetGate(ctx, false); err != nil {
		t.Fatal(err)
	}
	launch := LaunchService{Store: store}
	old := api.InstanceID(api.NewUUID())
	birth, native := api.NewUUID(), api.NewUUID()
	conversation := api.ReviewConversation{Provider: "Codex", Account: strings.Repeat("a", 64), Thread: api.NewUUID()}
	binding, err := api.EncodeSessionBinding(api.ManagedBinding{Conversation: conversation.Thread, Account: api.BoundSubscriber(conversation.Account), Epoch: api.NewUUID()})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := store.db.ExecContext(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO instance(id,runtime_birth,phase,binding) VALUES(?,?,'active',?)", old, birth, binding)
	exec("INSERT INTO writer_claim(provider,account,conversation,native_thread,instance) VALUES('codex',?,?,?,?)",
		conversation.Account, conversation.Thread, native, old)
	slot := api.RecoverySessionID(api.NewUUID())
	intent := recoveryIntent{Kind: "managed", CWD: "/work", Profile: "codex-work", Provider: conversation.Provider,
		Account: conversation.Account, Settings: birth, AppThread: conversation.Thread, NativeThread: native, Evidence: "managed_peer"}
	if err := closeTx(ctx, store.db, func(tx *sql.Tx) error {
		return insertRecoverySession(ctx, tx, slot, old, 1, closeDigest(binding), intent)
	}); err != nil {
		t.Fatal(err)
	}
	reserve := func() (api.OperationKey, api.InstanceID, sessions.LifecycleLaunchPermit) {
		t.Helper()
		key := api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}
		id, generation := api.InstanceID(api.NewUUID()), api.NewUUID()
		exec("INSERT INTO instance(id,runtime_birth,phase) VALUES(?,?,'reserved')", id, generation)
		exec(`INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,instance)
			VALUES(?,?,?,'launch',x'7B7D',x'00','reserved',?)`, key.Incarnation, key.ID, enrollment, id)
		return key, id, sessions.LifecycleLaunchPermit{Generation: generation, Conversation: &conversation, NativeThread: native}
	}
	key, id, permit := reserve()
	proof := &writerReplacement{instance: old, birth: birth, binding: binding, proof: "verified exact exit"}
	refuses := func(replacement *writerReplacement) {
		t.Helper()
		won, err := launch.arm(ctx, key, id, permit, nil, replacement, nil, nil)
		if won || !errors.Is(err, ErrWriterClaim) {
			t.Fatalf("replacement was allowed across a live claim or fence: %v %v", won, err)
		}
	}
	refuses(nil)
	stale := *proof
	stale.birth = api.NewUUID()
	refuses(&stale)
	exec("INSERT INTO edge(parent,admission,request,state) VALUES(?,'pending',x'7B7D','reserved')", old)
	refuses(proof)
	exec("DELETE FROM edge WHERE admission='pending'")
	// A recovered slot can still owe custody under an earlier execution.
	earlier := api.InstanceID(api.NewUUID())
	exec("INSERT INTO instance(id,phase,recovery_slot,exit_proof) VALUES(?,'ended',?,'earlier exit')", earlier, slot)
	exec("INSERT INTO edge(parent,admission,request,state) VALUES(?,'earlier',x'7B7D','reserved')", earlier)
	refuses(proof)
	exec("DELETE FROM edge WHERE admission='earlier'")
	if _, err := store.Target(ctx, old); err != nil {
		t.Fatalf("refused arm ended the incumbent: %v", err)
	}
	if won, err := launch.arm(ctx, key, id, permit, nil, proof, nil, nil); !won || err != nil {
		t.Fatalf("verified replacement was not armed: %v %v", won, err)
	}
	var successor api.InstanceID
	if err := store.db.QueryRowContext(ctx, "SELECT instance FROM recovery_session WHERE id=?", slot).Scan(&successor); err != nil || successor != id {
		t.Fatalf("replacement lost the original slot: got %s, want %s, err %v", successor, id, err)
	}
	winner, winnerKey, winnerPermit := id, key, permit
	key, id, permit = reserve()
	refuses(proof)
	var phase, evidence string
	var writer api.InstanceID
	if err := store.db.QueryRowContext(ctx, `SELECT i.phase,i.exit_proof,w.instance FROM instance i,writer_claim w WHERE i.id=?`, old).
		Scan(&phase, &evidence, &writer); err != nil || phase != "ended" || evidence != proof.proof || writer != winner {
		t.Fatalf("wrong replacement state: phase=%q proof=%q writer=%q err=%v", phase, evidence, writer, err)
	}
	selection := launchSelection{original: api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}}
	launch.Runtime = unavailableReplacementRuntime{revoked: true}
	refused, err := launch.dispatch(ctx, winnerKey, winner, selection, winnerPermit, nil, nil)
	if err != nil || refused.Phase != api.LaunchRefused || refused.Reason != "writer_unavailable" {
		t.Fatalf("revoked replacement should return an observable refusal: %v %v", refused, err)
	}
	key, id, permit = reserve()
	if won, err := launch.arm(ctx, key, id, permit, nil, nil, nil, nil); !won || err != nil {
		t.Fatalf("a fresh exact retry could not claim the same saved conversation: %v %v", won, err)
	}
	launch.Runtime = unavailableReplacementRuntime{revoked: false}
	unresolved, err := launch.dispatch(ctx, key, id, selection, permit, nil, nil)
	if err != nil || unresolved.Phase != api.LaunchUnresolved {
		t.Fatalf("unrevoked executor must leave unresolved custody: %v %v", unresolved, err)
	}
	if err := store.db.QueryRowContext(ctx, "SELECT instance FROM writer_claim").Scan(&writer); err != nil || writer != id {
		t.Fatalf("unrevoked executor yielded the claim: %v %v", writer, err)
	}
}
