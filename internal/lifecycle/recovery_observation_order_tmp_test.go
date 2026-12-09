package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestRecoveryCensusCannotOverwriteLaterVerifiedOpen(t *testing.T) {
	for _, reason := range []string{"receiver_missing", "receiver_invalid", "absent_pane", "new_slot"} {
		t.Run(reason, func(t *testing.T) {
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
			_, err = store.db.ExecContext(ctx, "UPDATE meta SET gated=0")
			must(err)
			instance := api.InstanceID(api.NewUUID())
			slot := api.RecoverySessionID(api.NewUUID())
			generation := api.NewUUID()
			server := tmux.ServerIdentity{Epoch: "v1-" + strings.Repeat("c", 32), PID: "14", StartTime: "15"}
			source := sessions.RecoverySource{Server: server, BootID: api.NewUUID(), ProcessStartIdentity: "18"}
			binding := api.NewOwnedBinding(api.Target{TmuxID: "$1", PaneID: "%1", IdentityToken: server.SessionToken("$1")}, generation)
			account := strings.Repeat("a", 64)
			chat := api.AgentConversation{Provider: "Codex", Account: account, Thread: api.NewUUID()}
			proof := sessions.RecoverySelection{Server: server, Pane: binding.Pane, CWD: "/work", Observed: true, Mode: "writable",
				Provider: agentruntime.ProviderCodex, Profile: "work", Account: account, Thread: chat.Thread,
				Bindings: []api.SessionBinding{binding}, Producer: generation, Revision: 2, Report: account, SettingsLaunch: generation,
				Root: process.Observation{PID: 16, StartIdentity: "17"}, Foreground: process.Observation{PID: 16, StartIdentity: "17"}}
			missing := proof
			missing.Mode, missing.Thread, missing.Revision, missing.Report, missing.Reason = "", "", 0, "bad file", reason
			if reason == "new_slot" {
				missing.Reason = "receiver_missing"
			}
			batch := sessions.RecoverySelectionBatch{Source: source, Selections: []sessions.RecoverySelection{missing}}
			if reason == "absent_pane" {
				batch.Selections = nil
			}
			encoded, err := api.EncodeSessionBinding(binding)
			must(err)
			_, err = store.db.ExecContext(ctx, "INSERT INTO instance(id,binding,phase) VALUES(?,?,'active')", instance, encoded)
			must(err)
			// An unrelated, still unregistered shell in the same census must progress.
			sibling := api.InstanceID(api.NewUUID())
			shellBinding := api.NewOwnedBinding(api.Target{TmuxID: "$2", PaneID: "%2", IdentityToken: server.SessionToken("$2")}, api.NewUUID())
			shell := sessions.RecoverySelection{Server: server, Pane: shellBinding.Pane, CWD: "/other", Mode: "shell", Observed: true,
				Root: process.Observation{PID: 18, StartIdentity: "19"}, Bindings: []api.SessionBinding{shellBinding}}
			shell.Foreground = shell.Root
			batch.Selections = append(batch.Selections, shell)
			encoded, err = api.EncodeSessionBinding(shellBinding)
			must(err)
			_, err = store.db.ExecContext(ctx, "INSERT INTO instance(id,binding,phase) VALUES(?,?,'active')", sibling, encoded)
			must(err)
			register := func(tx *sql.Tx) error {
				return insertRecoverySession(ctx, tx, slot, instance, 1, account, recoveryIntent{Kind: "native", CWD: proof.CWD,
					Server: binding.Server, Pane: binding.Pane, Profile: string(proof.Profile), Provider: chat.Provider,
					Account: account, Settings: generation, AppThread: chat.Thread, NativeThread: chat.Thread, Evidence: "codex_receiver"})
			}
			if reason != "new_slot" {
				must(closeTx(ctx, store.db, register))
			}
			opened := func() {
				must(closeTx(ctx, store.db, func(tx *sql.Tx) error {
					if reason == "new_slot" {
						if err := register(tx); err != nil {
							return err
						}
					}
					return store.recordRecoveryOpen(ctx, tx, instance, proof.CWD, sessions.LifecycleAgentResult{Receipt: api.AgentLaunchReceipt{
						Interface: api.LaunchNative, State: "created", LaunchID: generation}, Binding: binding, Conversation: &chat, NativeThread: chat.Thread,
						RecoveredNative: &sessions.RecoveredNativeSelection{Source: source, Selection: proof}})
				}))
			}
			// The bytes have been sampled. Complete the verified open before the batch is applied.
			collect := func(context.Context) (sessions.RecoverySelectionBatch, error) { opened(); return batch, nil }
			read := func() recoverySession {
				v, e := scanRecoverySession(store.db.QueryRowContext(ctx, selectRecoverySession+" WHERE id=?", slot))
				must(e)
				return v
			}
			_, _, e := store.observeRecovery(ctx, collect, false)
			if after := read(); after.Intent.NativeThread != chat.Thread || after.LiveSurface != api.RecoveryChat || after.PaneMissing {
				t.Fatalf("stale %s displaced verified open: reason=%q surface=%q", reason, after.Intent.Reason, after.LiveSurface)
			}
			if !errors.Is(e, ErrCurrentChanged) {
				t.Fatalf("missing next-cadence resample: %v", e)
			}
			var surface string
			must(store.db.QueryRowContext(ctx, "SELECT live_surface FROM recovery_session WHERE instance=?", sibling).Scan(&surface))
			if surface != "shell" {
				t.Fatalf("unaffected shell registration delayed: %q", surface)
			}
			_, _, e = store.observeRecovery(ctx, func(context.Context) (sessions.RecoverySelectionBatch, error) { return batch, nil }, false)
			must(e)
			after := read()
			if reason == "absent_pane" {
				if !after.PaneMissing || after.LiveExecutor != "" {
					t.Fatal("fresh absence left a live pane")
				}
				return
			}
			if after.Intent.Reason != missing.Reason || after.Intent.NativeThread != "" || after.LiveSurface == api.RecoveryChat {
				t.Fatalf("genuinely later %s did not invalidate: reason=%q surface=%q", reason, after.Intent.Reason, after.LiveSurface)
			}
		})
	}
}
