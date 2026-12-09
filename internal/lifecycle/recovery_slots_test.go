package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestRecoverySlotFences(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "host.sqlite")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := connect(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	inc := api.StoreIncarnation(api.NewUUID())
	store := Store{host: "mh-" + strings.Repeat("b", 32), enrollment: "d-" + strings.Repeat("a", 32), incarnation: inc}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	exec := func(q string, args ...any) { t.Helper(); _, e := tx.ExecContext(ctx, q, args...); must(e) }
	exec(hostSchema + closeSchema + reparentSchema + recoverySessionSchema)
	exec("INSERT INTO meta(singleton,format,host,generation,incarnation,gated) VALUES (1,?,'macbook','g',?,0)", Format, inc)
	instance := api.InstanceID(api.NewUUID())
	exec("INSERT INTO instance(id,phase) VALUES(?,'reserved')", instance)
	slot := api.RecoverySessionID(api.NewUUID())
	get := func() recoverySession { t.Helper(); s, e := recoverySessionAt(ctx, tx, slot); must(e); return s }
	origin := strings.Repeat("a", 64)
	lost := recoveryIntent{Kind: "native", CWD: "/work", Server: "v1-" + strings.Repeat("a", 32) + ".12.34", Pane: "%0",
		Provider: "Codex", Profile: "work", Account: origin, Settings: api.NewUUID(), Reason: "receiver_unavailable"}
	must(insertRecoverySession(ctx, tx, slot, instance, 100, origin, lost))
	if e := insertRecoverySession(ctx, tx, api.RecoverySessionID(api.NewUUID()), "", 100, origin, lost); e == nil {
		t.Fatal("two slots claimed the same pane")
	}
	first := get()
	must(invalidateRecoveryObservation(ctx, tx, first, 101, strings.Repeat("b", 64), lost))
	live := lost
	live.AppThread, live.NativeThread, live.Evidence, live.Reason = api.NewUUID(), api.NewUUID(), "codex_receiver", ""
	if e := settleRecoveryObservation(ctx, tx, first, 102, live); !errors.Is(e, errRecoverySessionChanged) {
		t.Fatalf("stale sample: %v", e)
	}
	must(settleRecoveryObservation(ctx, tx, get(), 102, live))
	known := get()
	if known.Revision != 3 || known.ObservationRevision != 2 || known.Intent != live {
		t.Fatal(known)
	}
	must(invalidateRecoveryObservation(ctx, tx, known, 103, strings.Repeat("c", 64), lost))
	pending := get()
	saved, _ := live.saved(&store)
	choose := api.OperationKey{Incarnation: inc, ID: api.NewUUID()}
	body, e := api.EncodeCreateCommand(api.ResolveRecoveryCreate{SessionID: slot, ExpectedRevision: pending.Revision, Saved: saved})
	must(e)
	op := func(key api.OperationKey, kind, phase string, instance any, request []byte) {
		t.Helper()
		exec("INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,instance) VALUES(?,?,'owner',?,?,x'01',?,?)", key.Incarnation, key.ID, kind, request, phase, instance)
	}
	successor := api.InstanceID(api.NewUUID())
	exec("INSERT INTO instance(id,phase) VALUES(?,'reserved')", successor)
	refused := api.OperationKey{Incarnation: inc, ID: api.NewUUID()}
	op(refused, "launch", "reserved", successor, body)
	var before, after int64
	must(tx.QueryRowContext(ctx, "SELECT view_revision FROM meta").Scan(&before))
	exec("UPDATE operation SET phase='refused' WHERE id=?", refused.ID)
	must(tx.QueryRowContext(ctx, "SELECT view_revision FROM meta").Scan(&after))
	state, err := pendingRecoveryState(ctx, tx, pending)
	must(err)
	if state.Reason != "reopen_not_admitted" || after != before+1 {
		t.Fatalf("refusal before binding was hidden from its slot and view: %+v, %d -> %d", state, before, after)
	}
	op(choose, "launch", "reserved", successor, body)
	live.Evidence = "owner_choice"
	busy := api.OperationKey{Incarnation: inc, ID: api.NewUUID()}
	op(busy, "launch", "unresolved", instance, []byte("{}"))
	if e := store.chooseRecoverySession(ctx, tx, choose, pending, live); !errors.Is(e, errRecoverySessionChanged) {
		t.Fatalf("ignored unknown delivery: %v", e)
	}
	exec("UPDATE operation SET phase='refused' WHERE id=?", busy.ID)
	must(store.chooseRecoverySession(ctx, tx, choose, pending, live))
	if e := store.chooseRecoverySession(ctx, tx, choose, pending, live); !errors.Is(e, errRecoverySessionChanged) {
		t.Fatalf("repeated choice: %v", e)
	}
	selected := get()
	must(bindRecoveryInstance(ctx, tx, selected, successor))
	if e := invalidateRecoveryObservation(ctx, tx, selected, 104, strings.Repeat("d", 64), lost); !errors.Is(e, errRecoverySessionChanged) {
		t.Fatalf("old generation: %v", e)
	}
	beforeClose := get()
	closeKey := api.OperationKey{Incarnation: inc, ID: api.NewUUID()}
	op(closeKey, "close", "closing", successor, []byte(`{"kind":"one"}`))
	must(closeRecoverySession(ctx, tx, beforeClose.RecoverySlotRef, closeKey))
	closed := get()
	if closed.Close != closeKey {
		t.Fatal("slot lost the exact close fence")
	}
	if e := invalidateRecoveryObservation(ctx, tx, closed, 105, strings.Repeat("e", 64), lost); !errors.Is(e, errRecoverySessionChanged) {
		t.Fatalf("closed observation: %v", e)
	}
	if e := restoreRefusedRecoveryClose(ctx, tx, closed.RecoverySlotRef, closeKey); !errors.Is(e, errRecoverySessionChanged) {
		t.Fatalf("unproved refusal: %v", e)
	}
	exec("UPDATE operation SET phase='refused' WHERE id=?", closeKey.ID)
	must(restoreRefusedRecoveryClose(ctx, tx, closed.RecoverySlotRef, closeKey))
	if get().Intent != live {
		t.Fatal("lost original intent on close refusal")
	}
	// A remote coordinator's plan has no local operation. Its exact member
	// journal owns the close fence until it reports a pre-effect refusal.
	who := api.CloseParticipant{Instance: successor, Incarnation: inc, Attempt: api.CloseAttempt{
		Root: api.LiveAddress{Host: "mh-" + strings.Repeat("c", 32), Enrollment: store.enrollment, Instance: api.InstanceID(api.NewUUID())},
		Plan: api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()}, ID: api.NewUUID(), Digest: origin}}
	member := api.MemberReceipt{Participant: who, Phase: "dispatching"}
	encoded, e := api.EncodeJSON(member)
	must(e)
	exec("INSERT INTO participant(root,plan_incarnation,plan,attempt,instance,digest,phase,receipt) VALUES(?,?,?,?,?,?,?,?)", who.Attempt.Root.Host, who.Attempt.Plan.Incarnation, who.Attempt.Plan.ID, who.Attempt.ID, who.Instance, who.Attempt.Digest, member.Phase, encoded)
	must(closeRecoveryMember(ctx, tx, get().RecoverySlotRef, who))
	if get().MemberAttempt != who.Attempt.ID {
		t.Fatal("remote member receipt lost")
	}
	member.Phase, member.Effect = "refused", &api.CloseEffect{Phase: "refused", Terminal: "not_sent"}
	encoded, e = api.EncodeJSON(member)
	must(e)
	exec("UPDATE participant SET phase=?,receipt=? WHERE instance=?", member.Phase, encoded, successor)
	must(restoreRefusedRecoveryMember(ctx, tx, get().RecoverySlotRef, who))
	discard := func(want bool) {
		t.Helper()
		allowed, e := recoverySessionAllows(ctx, tx, get().RecoverySlotRef, discardRecoveryGuard)
		must(e)
		if allowed != want {
			t.Fatalf("canDiscard=%t, want %t", allowed, want)
		}
	}
	discard(false)
	exec("UPDATE instance SET phase='ended' WHERE id=?", successor)
	discard(false) // the successor dispatch remains reserved
	server := tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("c", 32), PID: "14", StartTime: "15"}
	generation := api.NewUUID()
	binding := api.NewOwnedBinding(api.Target{TmuxID: "$1", PaneID: "%1", IdentityToken: server.SessionToken("$1")}, generation)
	encoded, err = api.EncodeSessionBinding(binding)
	must(err)
	exec("UPDATE instance SET phase='active',binding=? WHERE id=?", encoded, successor)
	var viewBefore int64
	must(tx.QueryRowContext(ctx, "SELECT view_revision FROM meta").Scan(&viewBefore))
	proof := sessions.RecoverySelection{
		Server: server, Pane: "%1", CWD: live.CWD, Observed: true, Mode: "writable",
		Profile: agentruntime.ProfileKey(live.Profile), Provider: agentruntime.ProviderCodex,
		Account: live.Account, Thread: live.NativeThread, Producer: generation, Revision: 2, Report: origin,
		Bindings: []api.SessionBinding{binding}, SettingsLaunch: generation,
		Root:       process.Observation{PID: 16, StartIdentity: "17"},
		Foreground: process.Observation{PID: 16, StartIdentity: "17"},
	}
	must(store.recordRecoveryOpen(ctx, tx, successor, live.CWD, sessions.LifecycleAgentResult{
		Receipt: api.AgentLaunchReceipt{Interface: api.LaunchNative, State: "created", LaunchID: generation}, Binding: binding,
		Conversation: &saved.Conversation, NativeThread: live.NativeThread,
		RecoveredNative: &sessions.RecoveredNativeSelection{
			Source:    sessions.RecoverySource{Server: server, BootID: api.NewUUID(), ProcessStartIdentity: "18"},
			Selection: proof,
		},
	}))
	var viewOpened int64
	must(tx.QueryRowContext(ctx, "SELECT view_revision FROM meta").Scan(&viewOpened))
	if viewOpened != viewBefore+1 {
		t.Fatalf("opened native slot did not publish once: %d -> %d", viewBefore, viewOpened)
	}
	reopened := get()
	if reopened.LiveSurface != api.RecoveryChat || reopened.Origin != proof.Origin() ||
		reopened.NativePID != int(proof.Foreground.PID) || reopened.NativeStart != string(proof.Foreground.StartIdentity) ||
		reopened.ProducerRevision != int64(proof.Revision) || reopened.Intent.Settings != generation ||
		reopened.ObservationRevision != beforeClose.ObservationRevision+1 {
		t.Fatalf("opened native slot did not replace predecessor evidence: %+v", reopened)
	}
	exec("UPDATE instance SET phase='ended' WHERE id=?", successor)
	exec("UPDATE operation SET phase='ended' WHERE id=?", choose.ID)
	discard(true)
	exec("INSERT INTO writer_claim(provider,account,native_thread,conversation,instance) VALUES(?,?,?,?,?)", "codex", live.Account, live.NativeThread, live.AppThread, successor)
	discard(false)
	exec("DELETE FROM writer_claim WHERE instance=?", successor)
	discard(true)
	ref := get().RecoverySlotRef
	drop := api.OperationKey{Incarnation: inc, ID: api.NewUUID()}
	body, e = api.EncodeJSON(api.CloseCommand{Kind: api.DiscardRecovery, Pending: &ref})
	must(e)
	op(drop, "close", "closed", nil, body)
	must(tx.QueryRowContext(ctx, "SELECT view_revision FROM meta").Scan(&viewBefore))
	must(closeRecoverySession(ctx, tx, ref, drop))
	discard(false)
	slots, e := recoverySessions(ctx, tx)
	must(e)
	if len(slots) != 1 {
		t.Fatal(slots)
	}
	var revision int64
	must(tx.QueryRowContext(ctx, "SELECT view_revision FROM meta").Scan(&revision))
	if revision != viewBefore+1 {
		t.Fatalf("discard did not publish once: %d -> %d", viewBefore, revision)
	}
}

func TestRecoveryChoiceUsesSlotLaunchSettings(t *testing.T) {
	command := api.ResolveRecoveryCreate{
		SessionID: api.RecoverySessionID(api.NewUUID()), ExpectedRevision: 7,
		Saved: api.SavedAddress{Host: "mh-" + strings.Repeat("b", 32), Enrollment: "d-" + strings.Repeat("a", 32),
			Conversation: api.AgentConversation{Provider: "Codex", Account: strings.Repeat("a", 64), Thread: api.NewUUID()}},
	}
	selected, err := selectCreate(command)
	if err != nil || selected.choice == nil || *selected.choice != command ||
		selected.saved == nil || *selected.saved != command.Saved || selected.options.ValidInterface() {
		t.Fatalf("recovery command must wait for slot-owned options: %v", err)
	}
	command.ExpectedRevision = 0
	if _, err := selectCreate(command); !errors.Is(err, ErrLaunchCommand) {
		t.Fatalf("invalid recovery choice passed selection: %v", err)
	}
}
