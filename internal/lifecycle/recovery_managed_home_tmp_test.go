package lifecycle

import (
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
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
			readiness := api.RecoveryReady
			if home {
				readiness = api.RecoveryCannotOpen
			}
			if live.Kind != "open" || live.Target == nil || live.Target.Binding != b || live.Surface != api.RecoveryChat || live.Readiness != readiness {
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
			if home {
				cold := current()
				if cold.Kind != "blocked" || cold.Reason != "provider_cannot_verify_selected_login" || cold.Target != nil {
					t.Fatalf("wrong cold state: %+v", cold)
				}
				_, err = (LaunchService{Store: s}).ReopenRecovery(ctx, loss.Slot, loss)
				if err == nil {
					t.Fatal("unattended reopen accepted")
				}
				var count int
				must(s.db.QueryRowContext(ctx, "SELECT count(*) FROM operation").Scan(&count))
				if count != 0 {
					t.Fatalf("reserved %d impossible launches", count)
				}
				// An already dispatched operation still owns the unresolved result. Once
				// it is refused, this slot again exposes its actual missing cold grant.
				op := api.OperationKey{Incarnation: s.Incarnation(), ID: api.NewUUID()}
				exec("INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,instance) VALUES(?,?,'fixture','launch',x'7B7D',x'01','unresolved',?)", op.Incarnation, op.ID, id)
				if state := current(); state.Kind != "unverified" || state.Operation == nil || *state.Operation != op {
					t.Fatalf("hid in-flight operation: %+v", state)
				}
				exec("UPDATE operation SET phase='refused' WHERE incarnation=? AND id=?", op.Incarnation, op.ID)
				if state := current(); state.Kind != "blocked" || state.Reason != cold.Reason {
					t.Fatalf("prior refusal lost actual cold block: %+v", state)
				}
			}
			ref := source().slot
			slot, err := scanRecoverySession(s.db.QueryRowContext(ctx, selectRecoverySession+" WHERE id=?", ref.SessionID))
			must(err)
			if slot.Intent.AppThread != writer.Conversation.Thread || slot.Intent.NativeThread != writer.NativeThread || slot.Intent.SettingsData == "" {
				t.Fatal("lost original witnessed settings or thread")
			}
		})
	}
}
