package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// Upgrade a format-4 row whose old CHECK could represent only an unknown
// conversation. Preserve the existing instance, family custody and revision.
func TestRecoveryIdentifiesPreUpgradeNativeWithoutLaunchSettings(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	host, enrollment := "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32)
	generation := api.NewUUID()
	path := filepath.Join(dir, "lifecycle-"+generation+".sqlite")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(path, nil, 0600))
	db, err := connect(path)
	must(err)
	instance := api.InstanceID(api.NewUUID())
	slot := api.RecoverySessionID(api.NewUUID())
	account := strings.Repeat("c", 64)
	must(closeTx(ctx, db, func(tx *sql.Tx) error {
		oldSchema := strings.Replace(recoverySessionSchema, "CONSTRAINT recovery_identity_independent", "CHECK(reason='' OR app_thread='' AND native_thread='' AND evidence=''),", 1)
		if _, err := tx.ExecContext(ctx, strings.Replace(hostSchema, "CHECK(format=5)", "CHECK(format=4)", 1)+closeSchema+reparentSchema+cutoverSchema+oldSchema+sealCloseCutover); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO meta(singleton,format,host,generation,incarnation,gated) VALUES(1,?,?,?,?,0)", 4, host, generation, api.NewUUID()); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO instance(id,phase) VALUES(?,'reserved')", instance); err != nil {
			return err
		}
		intent := recoveryIntent{Kind: "native", CWD: "/work", Server: "v1-" + account[:32] + ".12.34", Pane: "%1", Profile: "work", Provider: "Codex", Account: account, Reason: "title_unverified"}
		if err := insertRecoverySession(ctx, tx, slot, instance, 1, account, intent); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO predecessor_family_unresolved(slot,edge) VALUES(?,'original')", slot)
		return err
	}))
	must(db.Close())
	store, err := Open(ctx, dir, host, enrollment, generation)
	must(err)
	defer store.Close()
	must(store.Verify(ctx))
	var format int
	must(store.db.QueryRowContext(ctx, "SELECT format FROM meta").Scan(&format))
	if format != Format {
		t.Fatalf("old gateway could still open upgraded format %d", format)
	}
	var edge string
	must(store.db.QueryRowContext(ctx, "SELECT edge FROM predecessor_family_unresolved WHERE slot=?", slot).Scan(&edge))
	if edge != "original" {
		t.Fatal(edge)
	}
	read := func() recoverySession {
		t.Helper()
		got, err := scanRecoverySession(store.db.QueryRowContext(ctx, selectRecoverySession+" WHERE id=?", slot))
		must(err)
		return got
	}
	old := read()
	if old.Instance != instance || old.Revision != 1 || old.Intent.NativeThread != "" {
		t.Fatalf("upgrade changed the original slot: %+v", old)
	}
	sample := sessions.RecoverySelection{Mode: "title", Provider: agentruntime.ProviderCodex, Report: "test chat"}
	native := api.NewUUID()
	app := api.AgentConversation{Thread: api.NewUUID(), Provider: "Codex", Account: account}
	settle := func(from recoverySession, result sessions.ResolvedRecoverySelection) {
		t.Helper()
		must(store.settleRecovery(ctx, func(context.Context, sessions.RecoverySelection) (sessions.ResolvedRecoverySelection, error) {
			return result, nil
		}, RecoveryObservation{slot: from, sample: sample}, false))
	}
	known := sessions.ResolvedRecoverySelection{Reason: "original_launch_settings_unverified", Conversation: app, NativeThread: native}
	settle(old, known)
	found := read()
	if found.Intent.NativeThread != native || found.Intent.AppThread != app.Thread || found.Intent.Title != sample.Report || found.Intent.Evidence != "codex_title" || found.Intent.SettingsData != "" || found.Intent.Reason != known.Reason {
		t.Fatalf("missing settings erased or promoted a selected id: %+v", found.Intent)
	}
	if _, ok := found.Intent.saved(store); ok {
		t.Fatal("observation became launch authority")
	}
	candidates, err := store.NativeRecoveryCandidates(ctx)
	must(err)
	if len(candidates) != 0 {
		t.Fatal(candidates)
	}
	_, err = (LaunchService{Store: store}).ReopenRecovery(ctx, found.RecoverySlotRef, nil)
	if !errors.Is(err, ErrFamilyPending) {
		t.Fatalf("unexpected auto reopen: %v", err)
	}
	settle(found, sessions.ResolvedRecoverySelection{Reason: "title_catalog_unavailable"})
	if got := read(); got.Intent != found.Intent || got.Revision != found.Revision {
		t.Fatalf("transient failure displaced the selection: %+v", got)
	}
	// A newer OSC invalidates before lookup. A delayed answer for the old
	// title cannot restore it, even when the foreground process survives.
	next := found.Intent
	next.Reason, next.AppThread, next.NativeThread, next.Title, next.Evidence = "title_unverified", "", "", "", ""
	must(closeTx(ctx, store.db, func(tx *sql.Tx) error {
		return invalidateRecoveryObservation(ctx, tx, found, 2, strings.Repeat("d", 64), next)
	}))
	settle(found, known)
	if read().Intent.AppThread != "" {
		t.Fatal("stale title reacquired its old conversation")
	}
	settle(read(), sessions.ResolvedRecoverySelection{Reason: "title_not_unique"})
	if got := read().Intent; got.AppThread != "" || got.Reason != "title_not_unique" {
		t.Fatal(got)
	}
}
