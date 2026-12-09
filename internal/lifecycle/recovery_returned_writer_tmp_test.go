package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestReturnedClaudeReleasesOnlyItsSettledWriter(t *testing.T) {
	for _, scenario := range []string{"switched", "ordinary_shell", "manual_nonce", "different_generation", "different_binding", "different_wait", "different_claim", "different_permit", "unsettled_birth", "busy_close", "busy_launch", "close_participant", "parent_participant"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			store, err := Create(ctx, t.TempDir(), "mh-"+strings.Repeat("b", 32), "d-"+strings.Repeat("a", 32), api.NewUUID())
			must(err)
			t.Cleanup(func() { store.Close() })
			exec := func(statement string, args ...any) {
				t.Helper()
				_, err := store.db.ExecContext(ctx, statement, args...)
				must(err)
			}
			exec("UPDATE meta SET gated=0")
			instance, slot := api.InstanceID(api.NewUUID()), api.RecoverySessionID(api.NewUUID())
			generation, wait := api.NewUUID(), strings.Repeat("c", 64)
			server := tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("a", 32), PID: "14", StartTime: "15"}
			binding := api.NewOwnedBinding(api.Target{TmuxID: "$1", PaneID: "%1", IdentityToken: server.SessionToken("$1")}, generation)
			row, err := api.EncodeSessionBinding(binding)
			must(err)
			exec("INSERT INTO instance(id,runtime_birth,binding,phase) VALUES(?,?,?,'active')", instance, generation, row)
			a := api.AgentConversation{Provider: "Claude", Account: strings.Repeat("a", 64), Thread: api.NewUUID()}
			b := api.NewUUID()
			must(closeTx(ctx, store.db, func(tx *sql.Tx) error {
				return insertRecoverySession(ctx, tx, slot, instance, 1, a.Account, recoveryIntent{Kind: "native", CWD: "/work", Server: binding.Server,
					Pane: binding.Pane, Profile: "claude-work2", Provider: a.Provider, Account: a.Account, Settings: generation,
					AppThread: b, NativeThread: b, Evidence: "claude_registry"})
			}))
			exec("UPDATE recovery_session SET wait_key=? WHERE id=?", wait, slot)
			cmd, err := api.EncodeCreateCommand(api.ResolveRecoveryCreate{SessionID: slot, ExpectedRevision: 1,
				Saved: api.SavedAddress{Host: store.host, Enrollment: store.enrollment, Conversation: a}})
			must(err)
			permit, err := api.EncodeJSON(sessions.LifecycleLaunchPermit{Generation: generation, Conversation: &a, NativeThread: a.Thread,
				RecoverySettings: &sessions.RecoveryLaunchSettings{Profile: "claude-work2", NativeClaudeExplicitBypass: true}})
			must(err)
			key := api.OperationKey{Incarnation: store.incarnation, ID: api.NewUUID()}
			receipt, err := api.EncodeJSON(api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchOpened,
				Target: &api.LiveTarget{Address: api.LiveAddress{Host: store.host, Enrollment: store.enrollment, Instance: instance}, Binding: binding}})
			must(err)
			exec("INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,instance,permit,receipt) VALUES(?,?,'owner','launch',?,x'01','opened',?,?,?)",
				key.Incarnation, key.ID, cmd, instance, permit, receipt)
			exec("INSERT INTO writer_claim(provider,account,native_thread,conversation,instance) VALUES('claude',?,?,?,?)", a.Account, a.Thread, a.Thread, instance)
			shell := sessions.RecoverySelection{Server: server, Pane: binding.Pane, CWD: "/after", Observed: true, Mode: "shell",
				Root: process.Observation{PID: 16, StartIdentity: "17"}, Bindings: []api.SessionBinding{binding}, ReturnedWaitKey: wait, ReturnedWaitLaunch: generation}
			shell.Foreground = shell.Root
			switch scenario {
			case "ordinary_shell":
				exec("DELETE FROM writer_claim WHERE instance=?", instance)
				shell.ReturnedWaitLaunch = ""
			case "manual_nonce":
				shell.ReturnedWaitLaunch = ""
			case "different_generation":
				shell.ReturnedWaitLaunch = api.NewUUID()
			case "different_binding":
				other := binding
				other.Generation = api.NewUUID()
				shell.Bindings = []api.SessionBinding{other}
				data, err := api.EncodeSessionBinding(other)
				must(err)
				exec("UPDATE instance SET binding=? WHERE id=?", data, instance)
			case "different_wait":
				shell.ReturnedWaitKey = strings.Repeat("d", 64)
			case "different_claim":
				exec("UPDATE writer_claim SET native_thread=? WHERE instance=?", b, instance)
			case "different_permit":
				exec("UPDATE operation SET permit=CAST(json_set(CAST(permit AS TEXT),'$.generation',?) AS BLOB) WHERE id=?", api.NewUUID(), key.ID)
			case "unsettled_birth":
				exec("UPDATE operation SET phase='partial' WHERE id=?", key.ID)
			case "busy_close", "busy_launch":
				kind, phase := "close", "needs_confirmation"
				if scenario == "busy_launch" {
					kind, phase = "launch", "reserved"
				}
				exec("INSERT INTO operation(incarnation,id,owner,kind,request,fingerprint,phase,instance) VALUES(?,?,'other',?,?,x'01',?,?)",
					key.Incarnation, api.NewUUID(), kind, []byte("{}"), phase, instance)
			case "close_participant":
				exec("INSERT INTO participant(root,plan_incarnation,plan,attempt,instance,digest,phase,receipt) VALUES('r','i','p','a',?,'d','prepared',x'01')", instance)
			case "parent_participant":
				exec("INSERT INTO parent_participant(op,instance,grant,phase) VALUES('move',?,x'01','applied')", instance)
			}
			collect := func(context.Context) (sessions.RecoverySelectionBatch, error) {
				return sessions.RecoverySelectionBatch{Selections: []sessions.RecoverySelection{shell}}, nil
			}
			_, _, err = store.observeRecovery(ctx, collect, false)
			must(err)
			var intent, surface, phase string
			var held bool
			var retained []byte
			must(store.db.QueryRowContext(ctx, `SELECT r.kind,r.live_surface,i.phase,o.receipt,EXISTS(SELECT 1 FROM writer_claim w WHERE w.instance=i.id)
				FROM recovery_session r JOIN instance i ON i.id=r.instance JOIN operation o ON o.instance=i.id WHERE r.id=? AND o.id=?`, slot, key.ID).
				Scan(&intent, &surface, &phase, &retained, &held))
			wantShell := scenario == "switched" || scenario == "ordinary_shell"
			if (intent == "shell") != wantShell || (surface == "shell") != wantShell || held == wantShell || phase != "active" || !bytes.Equal(receipt, retained) {
				t.Fatalf("intent=%s surface=%s held=%t instance=%s receipt unchanged=%t", intent, surface, held, phase, bytes.Equal(receipt, retained))
			}
			if scenario == "parent_participant" {
				exec("UPDATE parent_participant SET phase='released' WHERE instance=?", instance)
				_, _, err = store.observeRecovery(ctx, collect, false)
				must(err)
				must(store.db.QueryRowContext(ctx, `SELECT kind,EXISTS(SELECT 1 FROM writer_claim WHERE instance=?) FROM recovery_session WHERE id=?`, instance, slot).Scan(&intent, &held))
				if intent != "shell" || held {
					t.Fatalf("released participant left intent=%s held=%t", intent, held)
				}
			}
		})
	}
}
