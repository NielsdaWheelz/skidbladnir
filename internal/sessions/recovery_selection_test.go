package sessions

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

func TestRecoverySelectionNoticesAtomicReplacementWithoutTitleOrActivity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "registry")
	b := RecoverySelectionBatch{files: map[string]os.FileInfo{path: nil}}
	if b.Changed() {
		t.Fatal("unchanged absence")
	}
	write := func(path string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("same length"), 0600); err != nil {
			t.Fatal(err)
		}
		stamp := time.Unix(12345, 0)
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	write(path)
	if !b.Changed() {
		t.Fatal("missed first report")
	}
	b.files[path], _ = os.Stat(path)
	if b.Changed() {
		t.Fatal("stable report changed")
	}
	tmp := filepath.Join(dir, "next")
	write(tmp)
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	if !b.Changed() {
		t.Fatal("missed a new report with the same mtime and size")
	}
}

func TestRecoverySelectionOriginBindsTitleAndPhysicalPane(t *testing.T) {
	original := RecoverySelection{Observed: true, Foreground: process.Observation{PID: 72, StartIdentity: "32"}, Pane: "%3", Root: process.Observation{PID: 71, StartIdentity: "31"},
		Bindings: []api.SessionBinding{api.OwnedBinding{Generation: "generation", Session: "one"}},
		Report:   "old", Mode: "title"}
	linked := original
	linked.Bindings = []api.SessionBinding{api.OwnedBinding{Generation: "generation", Session: "two"}}
	if linked.Origin() != original.Origin() {
		t.Fatal("another link duplicated a physical selection")
	}
	failed := original
	failed.Observed, failed.Reason = false, "foreground_unavailable"
	if failed.Origin() != "" || failed.Subject() != original.Subject() {
		t.Fatal("a failed read fabricated an observation or lost the known subject")
	}
	displaced := original
	displaced.Thread, displaced.Mode, displaced.Report, displaced.Reason = "", "", "missing", "title_missing"
	if displaced.Origin() == "" || displaced.Origin() == original.Origin() {
		t.Fatal("registered disappearance failed to invalidate the source")
	}
	linked.CWD = "/other"
	if linked.Origin() == original.Origin() {
		t.Fatal("title layout cwd change retained stale origin")
	}
	linked.CWD = original.CWD
	linked.Report = "new"
	if linked.Origin() == original.Origin() {
		t.Fatal("new pane title did not advance the origin")
	}
}
