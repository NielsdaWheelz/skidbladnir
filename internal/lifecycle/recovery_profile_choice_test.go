package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// A legacy slot may use today's profile only through the owner's explicit
// choice. The permit must not attest to the predecessor's access settings.
type nativeProfileChoice struct {
	LaunchRuntime
	server            tmux.ServerIdentity
	creates           int
	observationBudget time.Duration
}

func (p nativeProfileChoice) PrepareLifecycleAgent(_ context.Context, _ api.StoreIncarnation, generation string, r api.AgentLaunchRequest, background, aside bool) (sessions.LifecycleLaunchPermit, error) {
	if r.Profile != "work" || r.CWD != "/work" || r.Interface != api.LaunchNative || r.Conversation == nil || r.ExpectedAccount != r.Conversation.Account || background || aside {
		return sessions.LifecycleLaunchPermit{}, errors.New("unexpected native profile selection")
	}
	return sessions.LifecycleLaunchPermit{Generation: generation, Conversation: r.Conversation, NativeThread: r.Conversation.Thread, Server: p.server}, nil
}

func (p *nativeProfileChoice) CreateLifecycleAgent(_ context.Context, permit sessions.LifecycleLaunchPermit, _ api.AgentLaunchRequest, _ group.Label) (sessions.LifecycleAgentResult, error) {
	p.creates++
	return sessions.LifecycleAgentResult{Receipt: api.AgentLaunchReceipt{LaunchID: permit.Generation, State: "unknown", Interface: api.LaunchNative}}, nil
}

func (p *nativeProfileChoice) ObserveLifecycleAgent(ctx context.Context, permit sessions.LifecycleLaunchPermit) (sessions.LifecycleAgentResult, error) {
	if deadline, ok := ctx.Deadline(); ok {
		p.observationBudget = time.Until(deadline)
	}
	to := permit.Destination
	target := api.Target{TmuxID: to.Session, PaneID: to.Pane, IdentityToken: to.Server.SessionToken(to.Session)}
	binding := api.NewOwnedBinding(target, permit.Generation)
	sample := sessions.RecoverySelection{Pane: to.Pane, Server: to.Server, CWD: "/work", Profile: "work", Mode: "registry", Observed: true, Provider: agentruntime.ProviderClaude,
		Root: process.Observation{PID: 222, StartIdentity: "10"}, Foreground: process.Observation{PID: 223, StartIdentity: "11"},
		Account: permit.Conversation.Account, Thread: permit.NativeThread, Report: permit.NativeThread, Bindings: []api.SessionBinding{binding}}
	return sessions.LifecycleAgentResult{
		Receipt: api.AgentLaunchReceipt{LaunchID: permit.Generation, State: "created", Interface: api.LaunchNative}, Conversation: permit.Conversation,
		NativeThread: permit.NativeThread, Binding: binding, RecoveredNative: &sessions.RecoveredNativeSelection{
			Source: sessions.RecoverySource{Server: to.Server, BootID: api.NewUUID(), ProcessStartIdentity: "1"}, Selection: sample,
		},
	}, nil
}

func TestLostNativeSlotRequiresExplicitProfileChoice(t *testing.T) {
	ctx := t.Context()
	store, node := familySurveyOwner(t, "a")
	server := tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("a", 32), PID: "42", StartTime: "84"}
	dest := tmux.RecoveryDestination{Server: server, Session: "$1", Window: "@1", Pane: "%1", Serial: "1", Nonce: api.NewUUID()}
	raw, err := json.Marshal(dest)
	if err != nil {
		t.Fatal(err)
	}
	account := strings.Repeat("b", 64)
	saved := api.SavedAddress{Host: store.host, Enrollment: store.enrollment, Conversation: api.AgentConversation{Provider: "Claude", Account: account, Thread: api.NewUUID()}}
	if _, err = store.db.Exec("UPDATE instance SET phase='ended',exit_proof='workspace_source_exited/test' WHERE id=?", node.Live.Address.Instance); err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.Exec(`UPDATE recovery_session SET kind='native', provider='Claude',profile='work',account=?,
		reason='title_unverified', host_boot=?,native_pid=42,native_start='84',pane_missing=1,destination=? WHERE id=?`, account, api.NewUUID(), string(raw), node.SessionID); err != nil {
		t.Fatal(err)
	}
	_, rows, err := store.ReadCurrent(ctx)
	if err != nil || len(rows) != 1 || rows[0].State.Kind != "choose" || rows[0].State.Reason != "choose_reopen_settings" {
		t.Fatalf("lost slot: %+v %v", rows, err)
	}
	ref := rows[0].Slot
	key := api.OperationKey{Incarnation: store.incarnation, ID: api.NewUUID()}
	generation := api.NewUUID()
	runner := &nativeProfileChoice{server: server}
	svc := LaunchService{Store: store, Runtime: runner}
	cmd := api.ResolveRecoveryCreate{SessionID: ref.SessionID, ExpectedRevision: ref.Revision, Saved: saved}
	if _, _, _, err := svc.prepareRecoveryChoice(ctx, key, generation, cmd, false, nil); !errors.Is(err, errRecoverySettings) {
		t.Fatalf("implicit settings: %v", err)
	}
	cmd.UseProfileSettings = true
	if _, _, _, err := svc.prepareRecoveryChoice(ctx, key, generation, cmd, true, nil); err == nil {
		t.Fatal("automatic use of profile defaults")
	}
	_, permit, _, err := svc.prepareRecoveryChoice(ctx, key, generation, cmd, false, nil)
	if err != nil || permit.Destination == nil || *permit.Destination != dest || permit.RecoverySettings != nil {
		t.Fatalf("manual choice: %+v %v", permit, err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(store.SetGate(ctx, false))
	_, err = store.db.Exec("UPDATE instance SET name='original pane',group_name='project' WHERE id=?", node.Live.Address.Instance)
	must(err)
	// A reader from a restarted gateway has not observed this sibling yet.
	// Its last scoped candidate can withhold a duplicate. It cannot claim it.
	other := api.InstanceID(api.NewUUID())
	sibling := api.RecoverySessionID(api.NewUUID())
	otherTarget := api.Target{TmuxID: "$2", PaneID: "%2", IdentityToken: server.SessionToken("$2")}
	otherBinding := api.NewOwnedBinding(otherTarget, api.NewUUID())
	encoded, err := api.EncodeSessionBinding(otherBinding)
	must(err)
	must(closeTx(ctx, store.db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO instance(id,phase,binding) VALUES(?,'active',?)", other, encoded); err != nil {
			return err
		}
		i := recoveryIntent{Kind: "native", Provider: "Claude", Profile: "work", Account: account, AppThread: saved.Conversation.Thread, NativeThread: saved.Conversation.Thread,
			Evidence: "claude_registry", Reason: "original_launch_settings_unverified", CWD: "/work", Server: otherBinding.Server, Pane: "%2"}
		return insertRecoverySession(ctx, tx, sibling, other, 1, account, i)
	}))
	refusal, err := svc.Put(ctx, "owner", "", key, cmd, nil)
	must(err)
	if refusal.Phase != api.LaunchRefused || refusal.Reason != errRecoveryAlreadyOpen.Error() || runner.creates != 0 {
		t.Fatalf("duplicate: %+v", refusal)
	}
	_, err = store.db.Exec("UPDATE instance SET phase='ended',exit_proof='test' WHERE id=?", other)
	must(err)
	replay, err := svc.Put(ctx, "owner", "", key, cmd, nil)
	must(err)
	if replay.Operation != refusal.Operation || replay.Phase != refusal.Phase || replay.Reason != refusal.Reason || runner.creates != 0 {
		t.Fatalf("original refusal was resent: %+v", replay)
	}
	nextKey := api.OperationKey{Incarnation: store.incarnation, ID: api.NewUUID()}
	stale := cmd
	stale.ExpectedRevision++
	replay, err = svc.Put(ctx, "owner", "", api.OperationKey{Incarnation: store.incarnation, ID: api.NewUUID()}, stale, nil)
	must(err)
	if replay.Phase != api.LaunchRefused || runner.creates != 0 {
		t.Fatalf("stale slot dispatched: %+v", replay)
	}
	dispatched, err := svc.Put(ctx, "owner", "", nextKey, cmd, nil)
	must(err)
	if dispatched.Phase != api.LaunchUnresolved || runner.creates != 1 {
		t.Fatalf("expected one unknown dispatch: %+v", dispatched)
	}
	store.executor = api.NewUUID()
	must(svc.ObserveRecoveryAttempts(ctx))
	var phase string
	must(store.db.QueryRow("SELECT phase FROM operation WHERE incarnation=? AND id=?", nextKey.Incarnation, nextKey.ID).Scan(&phase))
	if phase != "opened" || runner.observationBudget <= time.Second {
		t.Fatalf("background observation: phase=%s budget=%s", phase, runner.observationBudget)
	}
	opened, err := svc.Get(ctx, "owner", nextKey)
	must(err)
	if opened.Phase != api.LaunchOpened || opened.Target == nil || opened.Saved == nil || opened.Saved.Conversation != saved.Conversation || runner.creates != 1 {
		t.Fatalf("restart lost the original admitted choice: %+v", opened)
	}
	var name, displayGroup, cwd string
	must(store.db.QueryRowContext(ctx, "SELECT name,group_name,workspace FROM instance WHERE id=?", opened.Target.Address.Instance).Scan(&name, &displayGroup, &cwd))
	if name != "original pane" || displayGroup != "project" || cwd != "/work" {
		t.Fatalf("reconciled display: %q %q %q", name, displayGroup, cwd)
	}
	_, rows, err = store.ReadCurrent(ctx)
	must(err)
	for _, row := range rows {
		if row.Slot.SessionID == ref.SessionID {
			if row.State.Kind != "open" || row.State.Readiness != api.RecoveryNeedsChoice || row.Candidate == nil || row.Candidate.Thread != saved.Conversation.Thread || row.Candidate.Evidence != "claude_registry" {
				t.Fatalf("successor: %+v", row)
			}
			return
		}
	}
	t.Fatal("reopened slot disappeared")

}
