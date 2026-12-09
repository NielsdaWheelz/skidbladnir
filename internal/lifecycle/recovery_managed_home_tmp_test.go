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

func TestManagedOwnerHomeRecovery(t *testing.T) {
	for _, home := range []bool{true, false} {
		name := "subscriber"
		if home {
			name = "owner home"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			s, err := Create(ctx, t.TempDir(), "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32), api.NewUUID())
			must(err)
			t.Cleanup(func() { s.Close() })
			exec := func(q string, args ...any) { t.Helper(); _, err := s.db.ExecContext(ctx, q, args...); must(err) }
			exec("UPDATE meta SET gated=0")
			conversation := api.AgentConversation{Provider: "Antigravity", Account: strings.Repeat("a", 64), Thread: api.NewUUID()}
			account := api.BoundSubscriber(conversation.Account)
			if home {
				account = api.BoundOwnerHome(conversation.Account)
			}
			b := api.ManagedBinding{Conversation: conversation.Thread, Account: account, Epoch: api.NewUUID()}
			writer := sessions.ManagedRecoveryWriter{Binding: b, Conversation: conversation, NativeThread: api.NewUUID(), Generation: api.NewUUID(), Boot: api.NewUUID(), PID: 102, Start: "1234"}
			raw, err := api.EncodeSessionBinding(b)
			must(err)
			id := api.InstanceID(api.NewUUID())
			exec("INSERT INTO instance(id,binding,phase,profile,workspace) VALUES(?,?,'active','test','/project')", id, raw)
			exec("INSERT INTO writer_claim(provider,account,native_thread,conversation,instance) VALUES('antigravity',?,?,?,?)", conversation.Account, writer.NativeThread, conversation.Thread, id)
			source := func() managedRecoverySource {
				t.Helper()
				src, err := readManagedRecoverySource(s.db.QueryRowContext(ctx, managedRecoverySources+" AND i.id=?", id))
				must(err)
				return src
			}
			sample := sessions.ManagedRecoveryObservation{Live: &writer, SettingsLaunch: writer.Generation, Settings: &sessions.RecoveryLaunchSettings{Profile: "test", CWD: "/project", ActiveAntigravity: home}}
			_, _, err = s.recordManagedObservation(ctx, source(), b, false, sample, false)
			must(err)
			current := func() api.RecoveryCurrentState {
				t.Helper()
				_, rows, err := s.ReadCurrent(ctx)
				must(err)
				if len(rows) != 1 {
					t.Fatalf("got %d rows", len(rows))
				}
				return rows[0].State
			}
			live := current()
			if live.Kind != "open" || live.Target == nil || live.Target.Binding != b || live.Surface != api.RecoveryChat || live.Readiness != api.RecoveryReady {
				t.Fatalf("wrong live state: %+v", live)
			}
			got, err := s.PlannedWorkerRecovery(ctx, conversation, b.Epoch)
			if home {
				if err == nil || got != (sessions.ManagedRecoveryWriter{}) {
					t.Fatalf("owner-home admitted for retirement: %+v", got)
				}
			} else if err != nil || got != writer {
				t.Fatalf("subscriber lost planned recovery: %+v, %v", got, err)
			}
			if !home {
				// The same epoch and scope string alone cannot turn a different admitted
				// account binding into the writer previously observed by this slot.
				changed := b
				changed.Account = api.BoundOwnerHome(conversation.Account)
				unexpected, err := api.EncodeSessionBinding(changed)
				must(err)
				exec("UPDATE instance SET binding=? WHERE id=?", unexpected, id)
				if _, err := s.PlannedWorkerRecovery(ctx, conversation, b.Epoch); err == nil {
					t.Fatal("planned retirement ignored changed account binding")
				}
				exec("UPDATE instance SET binding=? WHERE id=?", raw, id)
			}
			if _, err = s.PlannedWorkerRecovery(ctx, conversation, api.NewUUID()); err == nil {
				t.Fatal("stale epoch admitted")
			}
			_, loss, err := s.recordManagedObservation(ctx, source(), b, false, sessions.ManagedRecoveryObservation{Exited: &sessions.ManagedRecoveryExit{Writer: writer, Reason: "boot_changed"}}, false)
			must(err)
			if loss == nil || loss.Exit.Writer != writer {
				t.Fatal("lost exact exit evidence")
			}
			cold := current()
			if cold.Kind != "blocked" || cold.Reason != "checking_session_custody" || cold.Target != nil {
				t.Fatalf("wrong cold state: %+v", cold)
			}
			nextBinding := b
			nextBinding.Epoch = api.NewUUID()
			service := LaunchService{Store: s, Runtime: managedRecoveryProbe{binding: nextBinding}}
			for _, stale := range []*ManagedRecoveryLoss{nil, {Slot: loss.Slot, Instance: api.InstanceID(api.NewUUID()), Exit: loss.Exit}} {
				if _, err := service.ReopenRecovery(ctx, loss.Slot, stale); !errors.Is(err, ErrFamilyPending) {
					t.Fatalf("unproved loss returned %v", err)
				}
			}
			var count int
			must(s.db.QueryRowContext(ctx, "SELECT count(*) FROM operation").Scan(&count))
			if count != 0 {
				t.Fatal("missing loss proof consumed the recovery operation")
			}
			op := api.OperationKey{Incarnation: s.Incarnation(), ID: api.NewUUID()}
			cmd := api.ResolveRecoveryCreate{SessionID: loss.Slot.SessionID, ExpectedRevision: loss.Slot.Revision,
				Saved: api.SavedAddress{Host: s.host, Enrollment: s.enrollment, Conversation: conversation}}
			wrong := cmd
			wrong.Saved.Conversation.Thread = api.NewUUID()
			if _, _, _, err := service.prepareRecoveryChoice(ctx, op, op.ID, wrong, true, loss); err == nil {
				t.Fatal("automatic recovery accepted another chat")
			}
			if home {
				if _, _, _, err := service.prepareRecoveryChoice(ctx, op, op.ID, wrong, false, nil); err == nil {
					t.Fatal("picker substituted a chat in the selected home")
				}
			}
			slot, permit, _, err := service.prepareRecoveryChoice(ctx, op, op.ID, cmd, true, loss)
			must(err)
			if permit.Conversation == nil || *permit.Conversation != conversation || permit.NativeThread != writer.NativeThread ||
				permit.RecoverySettings == nil || permit.RecoverySettings.Profile != "test" || permit.RecoverySettings.ActiveAntigravity != home {
				t.Fatalf("lost exact route, chat, or original settings: %+v", permit)
			}
			exec("INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,instance) VALUES(?,?,'fixture','launch',x'7B7D',x'01','unresolved',?)", op.Incarnation, op.ID, id)
			if state := current(); state.Kind != "unverified" || state.Operation == nil || *state.Operation != op {
				t.Fatalf("hid in-flight operation: %+v", state)
			}
			exec("UPDATE operation SET phase='refused' WHERE incarnation=? AND id=?", op.Incarnation, op.ID)
			want := "choose"
			if home {
				want = "blocked"
			}
			if state := current(); state.Kind != want || state.Reason != "reopen_not_admitted" {
				t.Fatalf("wrong refused state: %+v", state)
			}
			admit := func(l *ManagedRecoveryLoss) error {
				return closeTx(ctx, s.db, func(tx *sql.Tx) error {
					return s.admitRecoveryLaunch(ctx, tx, op, recoveryAdmission{slot: slot, auto: true, managed: l}, api.InstanceID(api.NewUUID()), permit)
				})
			}
			changed := *loss
			changed.Exit.Writer.Generation = api.NewUUID()
			if err := admit(&changed); err == nil {
				t.Fatal("retired a different worker generation")
			}
			changed = *loss
			changed.Exit.Writer.Binding.Epoch = api.NewUUID()
			if err := admit(&changed); err == nil {
				t.Fatal("retired a worker from a different epoch")
			}
			receipt, err := service.ReopenRecovery(ctx, loss.Slot, loss)
			must(err)
			if receipt.Phase != api.LaunchOpened || receipt.Target == nil || receipt.Target.Binding != nextBinding {
				t.Fatalf("the exact recovery did not open a new worker epoch: %+v", receipt)
			}
			successor := receipt.Target.Address.Instance
			if successor == id {
				t.Fatal("reused the predecessor worker instance")
			}
			var successorNative string
			must(s.db.QueryRowContext(ctx, "SELECT native_thread FROM writer_claim WHERE instance=? AND account=? AND conversation=?",
				successor, conversation.Account, conversation.Thread).Scan(&successorNative))
			if successorNative != writer.NativeThread {
				t.Fatal("successor claimed a different native chat")
			}
			var phase string
			var held bool
			must(s.db.QueryRowContext(ctx, "SELECT phase,EXISTS(SELECT 1 FROM writer_claim WHERE instance=?) FROM instance WHERE id=?", id, id).Scan(&phase, &held))
			if phase != "ended" || held {
				t.Fatal("the exact retired predecessor kept its claim")
			}
			slot, err = scanRecoverySession(s.db.QueryRowContext(ctx, selectRecoverySession+" WHERE id=?", loss.Slot.SessionID))
			must(err)
			if slot.Instance != successor {
				t.Fatal("the original slot did not follow its successor")
			}
			if slot.Intent.AppThread != writer.Conversation.Thread || slot.Intent.NativeThread != writer.NativeThread || slot.Intent.SettingsData == "" {
				t.Fatal("lost original witnessed settings or thread")
			}
		})
	}
}

// Observe exactly which grant the store passes to the runtime.
type managedRecoveryProbe struct {
	LaunchRuntime
	binding api.ManagedBinding
}

func (managedRecoveryProbe) PrepareRecoveryAgent(_ context.Context, _ api.OperationKey, generation string, mode api.LaunchMode, saved api.AgentConversation, native string, _ sessions.RecoveryTitle, settings sessions.RecoveryLaunchSettings) (sessions.LifecycleLaunchPermit, api.AgentLaunchRequest, error) {
	if mode != api.LaunchManaged {
		return sessions.LifecycleLaunchPermit{}, api.AgentLaunchRequest{}, errors.New("unexpected launch mode")
	}
	return sessions.LifecycleLaunchPermit{Generation: generation, Conversation: &saved, NativeThread: native, RecoverySettings: &settings}, api.AgentLaunchRequest{Profile: settings.Profile, CWD: settings.CWD, Interface: mode}, nil
}

func (p managedRecoveryProbe) CreateLifecycleAgent(_ context.Context, permit sessions.LifecycleLaunchPermit, _ api.AgentLaunchRequest, _ group.Label) (sessions.LifecycleAgentResult, error) {
	return sessions.LifecycleAgentResult{
		Receipt: api.AgentLaunchReceipt{LaunchID: permit.Generation, State: "created", Interface: api.LaunchManaged},
		Binding: p.binding, Conversation: permit.Conversation, NativeThread: permit.NativeThread,
	}, nil
}
