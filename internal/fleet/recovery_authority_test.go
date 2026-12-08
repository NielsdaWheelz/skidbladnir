package fleet

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

func TestRecoveryFenceRestagesAfterInterruptedPublish(t *testing.T) {
	dir := t.TempDir()
	host, enrollment := "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32)
	from, abandoned, next := api.NewUUID(), api.NewUUID(), api.NewUUID()
	handle := filepath.Join(dir, "machine-handle")
	fleetPath := filepath.Join(dir, "fleet.json")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	d := document{Machine: machineAuthority{ID: host, Generation: from}, Fleet: membership{DeviceID: enrollment, State: state{Members: []Member{{DeviceID: enrollment, Kind: "computer", Machine: host}}}}}
	base, err := json.Marshal(d)
	must(err)
	must(privatefile.WriteAuthority(fleetPath, base))
	must(writeHandle(handle, handleEnvelope{ID: host, Minimum: 2, Bootstrap: from}))
	original, err := os.ReadFile(handle)
	must(err)
	old, err := ReadRecoveryAuthority(dir, handle)
	must(err)
	if !old.Upgrade || old.Fenced {
		t.Fatal("unexpected original state")
	}
	must(old.BackupForRecovery(filepath.Join(dir, "lifecycle-before-"+abandoned)))
	// The old generation still owns the fleet document, but its gateway
	// must be fenced before the first incompatible layout byte is written.
	h, err := machine.Parse(host)
	must(err)
	dirs, err := workdir.New(dir, "")
	must(err)
	layoutPath := filepath.Join(dir, "workspace.json")
	manager, err := sessions.New(sessions.Config{Machine: h, Workdir: dirs, CheckpointPath: layoutPath, TmuxPath: "/unused/tmux"})
	must(err)
	layout := []byte(fmt.Sprintf(`{"schema":2,"machine":%q,"savedAt":"2026-12-08T13:00:00Z","source":{"bootId":%q,"processStartIdentity":"1","server":{"epoch":%q,"pid":"1","startTime":"1"}},"sessions":[],"windows":[],"attempted":false,"agents":{}}`, host, api.NewUUID(), "v1-"+strings.Repeat("f", 32)))
	must(privatefile.WriteAuthority(layoutPath, layout))
	must(manager.CheckRecoveryLayout())
	if err := manager.CheckPublishedRecoveryLayout(); err == nil {
		t.Fatal("old layout visible as current")
	}
	var converted bool
	afterLayout := errors.New("crash after layout rename")
	commitLayout := func() error {
		f, err := ActiveFormat(handle)
		must(err)
		current, err := ReadLocal(dir)
		must(err)
		if f != LifecycleFormat || current.LifecycleGeneration != from {
			t.Fatal("layout outside fence/publication interval")
		}
		must(manager.ConvertRecoveryLayout())
		must(manager.CheckPublishedRecoveryLayout())
		if !converted {
			converted = true
			return afterLayout
		}
		return nil
	}
	if err := old.Publish(abandoned, commitLayout); !errors.Is(err, afterLayout) {
		t.Fatal(err)
	}
	archived, err := privatefile.ReadAll(fmt.Sprintf("%s.predecessor-%x", layoutPath, sha256.Sum256(layout)))
	must(err)
	if !bytes.Equal(layout, archived) {
		t.Fatal("original workspace bytes lost")
	}
	cut, err := privatefile.ReadAll(layoutPath)
	must(err)
	a, err := ReadRecoveryAuthority(dir, handle)
	must(err)
	if !a.Upgrade || !a.Fenced || a.Local.LifecycleGeneration != from {
		t.Fatal("did not recognize interrupted publication")
	}
	if err := old.Publish(next, commitLayout); err == nil {
		t.Fatal("published from stale handle bytes")
	}
	backup := filepath.Join(dir, "lifecycle-before-"+next)
	must(a.BackupForRecovery(backup))
	b, err := os.ReadFile(filepath.Join(backup, "machine-handle"))
	must(err)
	if !bytes.Equal(original, b) {
		t.Fatal("archived interrupted handle instead of original")
	}
	must(a.Publish(next, commitLayout))
	again, err := privatefile.ReadAll(layoutPath)
	must(err)
	if !bytes.Equal(cut, again) {
		t.Fatal("retry changed converted layout")
	}
	b, err = os.ReadFile(filepath.Join(backup, "fleet.json"))
	must(err)
	if !bytes.Equal(base, b) {
		t.Fatal("original fleet changed")
	}
	current, err := ReadRecoveryAuthority(dir, handle)
	must(err)
	if current.Upgrade || !current.Fenced || current.Local.LifecycleGeneration != next || current.Local.Computer(host) != enrollment {
		t.Fatal("incomplete publication")
	}
	if err := a.Publish(next, commitLayout); err == nil {
		t.Fatal("second publication")
	}
	// Missing fleet with an existing settled handle cannot mint a new host.
	must(writeHandle(handle, handleEnvelope{ID: host, Minimum: 2}))
	if err := CheckMissingFleet(handle); err == nil {
		t.Fatal("accepted dormant old bootstrap")
	}
	if err := CheckMissingFleet(filepath.Join(dir, "unused")); err != nil {
		t.Fatal(err)
	}
}
