package tmux

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestRecoveryDestinationValidation(t *testing.T) {
	d := RecoveryDestination{Server: ServerIdentity{Epoch: "v1-" + strings.Repeat("a", 32), PID: "1", StartTime: "1"}, Session: "$4", Window: "@5", Pane: "%6", Nonce: api.NewUUID(), Serial: "17"}
	if !d.Valid() {
		t.Fatal("valid empty destination rejected")
	}
	for _, serial := range []string{"", "0", "017", "-1", "18446744073709551616"} {
		bad := d
		bad.Serial = serial
		if bad.Valid() {
			t.Fatalf("invalid serial accepted: %q", serial)
		}
	}
}

// The Mac rehearsal supplies a candidate binary and a private TMPDIR. Create
// both source and destination inside a new tmux socket directory. Only fixture
// sessions are removed; no provider, shell init file, or user history is run.
func TestNativeEmptyRecoveryPane(t *testing.T) {
	bin := os.Getenv("SKID_TEST_RECOVERY_TMUX")
	if bin == "" {
		t.Skip("requires an explicit tmux candidate")
	}
	if !filepath.IsAbs(bin) {
		t.Fatal("absolute tmux candidate required")
	}
	// Darwin socket paths are short. The directory and its socket are private.
	dir, err := os.MkdirTemp("/tmp", "skid-cells-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := os.RemoveAll(dir); e != nil {
			t.Error(e)
		}
	})
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	const socket = "qualification"
	client, err := New(bin, socket)
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, bin, append([]string{"-L", socket, "-f", "/dev/null"}, args...)...)
		out, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("tmux %s: %v: %s", args[0], e, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("new-session", "-d", "-s", "seed", "-x", "100", "-y", "35", "-c", dir, "--", "/bin/sleep", "600")
	t.Cleanup(func() {
		out, e := exec.Command(bin, "-N", "-L", socket, "kill-server").CombinedOutput()
		if e != nil {
			t.Errorf("private server cleanup: %v %s", e, out)
		}
	})
	run("set-option", "-g", "default-shell", "/bin/bash")
	run("set-option", "-s", "exit-empty", "off")
	run("set-option", "-s", "exit-unattached", "off")
	run("set-option", "-s", ServerEpochOption, "v1-"+strings.Repeat("a", 32))
	run("set-option", "-t", "seed", "@skid_character", "fixture")
	run("split-window", "-d", "-h", "-t", "seed", "-c", dir, "--", "/bin/sleep", "600")
	run("split-window", "-d", "-v", "-t", "seed", "-c", dir, "--", "/bin/sleep", "600")
	run("split-window", "-d", "-h", "-t", "seed", "-c", dir, "--", "/bin/sleep", "600")
	run("select-layout", "-t", "seed", "tiled")
	serverInfo, ok, e := client.InspectServer(ctx)
	if !ok || e != nil {
		t.Fatalf("private source: %v", e)
	}
	server := serverInfo.Identity
	session := run("display-message", "-p", "-t", "seed", "#{session_id}")
	recipe, e := client.CaptureWorkspace(ctx, server, []string{session})
	if e != nil {
		t.Fatal(e)
	}
	run("kill-session", "-t", session)
	shell, e := client.ValidateRecoveryServer(ctx, server)
	if e != nil {
		t.Fatal(e)
	}
	panes := recipe.Windows[0].Panes
	reserved := map[string]string{}
	for _, p := range panes {
		reserved[p.Key] = api.NewUUID()
	}
	omit := map[string]bool{panes[3].Key: true}
	m, e := client.WithShell(shell).RestoreWorkspace(ctx, server, shell, recipe, reserved, omit)
	if os.Getenv("SKID_TEST_EXPECT_OLD_TMUX") == "1" {
		if !errors.Is(e, ErrAttachmentCapabilityMissing) {
			t.Fatalf("stock refused incorrectly: %v", e)
		}
		if got := run("display-message", "-p", "#{server_sessions}"); got != "0" {
			t.Fatalf("old server mutated: %s", got)
		}
		return
	}
	if e != nil {
		t.Fatal(e)
	}
	sid := m.Sessions[session]
	actual, e := client.CaptureWorkspace(ctx, server, []string{sid})
	if e != nil {
		t.Fatal(e)
	}
	if len(actual.Windows) != 1 || len(actual.Windows[0].Panes) != 3 {
		t.Fatal("incorrect surviving layout")
	}
	for _, p := range actual.Windows[0].Panes {
		if p.PID != 0 || p.CWD != dir || p.Nonce == "" || p.EmptySerial == "" {
			t.Fatalf("bad inert pane: %+v", p)
		}
	}
	dests := make([]RecoveryDestination, 3)
	for i := range dests {
		d := m.Reservations[panes[i].Key]
		d.Session = sid
		if e := client.RequireRecoveryDestination(ctx, d); e != nil {
			t.Fatal(e)
		}
		dests[i] = d
	}
	incarnation := api.NewUUID()
	launch := func(d RecoveryDestination, id string) (bool, error) {
		_, accepted, e := client.LaunchInRecoveryPane(ctx, dir, incarnation, id, d, []string{"--", "/bin/sleep", "600"})
		return accepted, e
	}
	// New empty birth on the same native id inherits the nonce.
	stale := dests[0]
	run("respawn-pane", "-E", "-t", stale.target())
	if got := run("display-message", "-p", "-t", stale.target(), "#{"+recoveryNonceOption+"}|#{pane_empty_serial}"); got == stale.Nonce+"|"+stale.Serial || !strings.HasPrefix(got, stale.Nonce+"|") {
		t.Fatalf("empty replacement not established: %s", got)
	}
	if accepted, e := launch(stale, api.NewUUID()); e != nil || accepted {
		t.Fatalf("claimed stale empty destination: %v %v", accepted, e)
	}
	// A third party can fill an empty cell. Preserve its exact existing writer.
	occupied := dests[1]
	run("respawn-pane", "-t", occupied.target(), "--", "/bin/sleep", "600")
	pid := run("display-message", "-p", "-t", occupied.target(), "#{pane_pid}")
	if pid == "" {
		t.Fatal("missing competing writer birth")
	}
	if accepted, e := launch(occupied, api.NewUUID()); e != nil || accepted {
		t.Fatalf("claimed active target: %v %v", accepted, e)
	}
	if got := run("display-message", "-p", "-t", occupied.target(), "#{pane_pid}"); got != pid {
		t.Fatal("competing writer changed")
	}
	before := run("display-message", "-p", "-t", sid, "#{pane_id}")
	d := dests[2]
	id := api.NewUUID()
	if accepted, e := launch(d, id); e != nil || !accepted {
		t.Fatalf("exact empty target refused: %v %v", accepted, e)
	}
	ws, wp, e := client.ObserveLaunch(ctx, server, id)
	if e != nil || ws != sid || wp != d.Pane {
		t.Fatalf("wrong recorded birth: %q %q %v", ws, wp, e)
	}
	if after := run("display-message", "-p", "-t", sid, "#{pane_id}"); after != before {
		t.Fatal("changed user's selected pane")
	}
	if accepted, e := launch(d, id); e != nil || accepted {
		t.Fatal("replayed launch")
	}
	if _, found := m.Panes[panes[3].Key]; found {
		t.Fatal("omitted pane mapped into successor")
	}
}
