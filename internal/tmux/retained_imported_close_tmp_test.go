package tmux

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
)

func TestRetainedServerClosesOnlyTheExactImportedPane(t *testing.T) {
	binary := os.Getenv("SKID_TEST_RETAINED_TMUX")
	if binary == "" {
		t.Skip("supply the retained tmux executable explicitly")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("absolute tmux executable required")
	}
	dir, err := os.MkdirTemp("/tmp", "skid-close-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const name = "retained-close"
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, binary, append([]string{"-L", name, "-f", "/dev/null"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %s: %v %s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("new-session", "-d", "-s", "retained", "--", "/bin/sleep", "25")
	t.Cleanup(func() {
		if out, err := exec.Command(binary, "-N", "-L", name, "kill-server").CombinedOutput(); err != nil {
			t.Errorf("private server cleanup: %v %s", err, out)
		}
	})
	run("set-option", "-s", "exit-empty", "off")
	run("set-option", "-s", ServerEpochOption, "v1-"+strings.Repeat("a", 32))
	client, err := New(binary, name)
	if err != nil {
		t.Fatal(err)
	}
	observed, present, err := client.InspectServer(ctx)
	if err != nil || !present || run("display-message", "-p", "#{version}") != RetainedBasePaneVersion {
		t.Fatalf("need the outgoing base pane server: %v", err)
	}
	t.Run("guarded desktop attachment", func(t *testing.T) {
		if err := client.ProbePaneClient(ctx, observed.Identity); err != nil {
			t.Fatal(err)
		}
	})
	bind := func() ImportedCloseTarget {
		t.Helper()
		fields := strings.Split(run("display-message", "-p", "-t", "retained", "#{session_id}|#{pane_id}|#{pane_pid}"), "|")
		pid, err := strconv.Atoi(fields[2])
		if err != nil {
			t.Fatal(err)
		}
		p, err := process.Observe(process.PID(pid))
		if err != nil {
			t.Fatal(err)
		}
		target, err := client.ResolveImportedClose(ctx, PaneTarget{Server: observed.Identity, SessionID: fields[0], PaneID: fields[1], ProcessID: pid, Root: fields[2] + "." + string(p.StartIdentity)}, false)
		if err != nil {
			t.Fatal(err)
		}
		return target
	}
	old := bind()
	for _, touch := range []bool{false, true} {
		attachment, err := client.AttachPane(ctx, ctx, old.pane, nil, 80, 24, touch)
		if err != nil {
			t.Fatal(err)
		}
		if attachment.ClipboardForwarding() {
			t.Error("the base server advertised desktop clipboard forwarding")
		}
		if err := attachment.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := client.ResolveImportedClose(ctx, old.pane, false); err != nil {
		t.Fatalf("exact imported pane on retained server refused: %v", err)
	}
	key := api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()}
	run("respawn-pane", "-k", "-t", old.pane.PaneID, "--", "/bin/sleep", "25")
	if _, err := client.ResolveImportedClose(ctx, old.pane, false); err == nil {
		t.Fatal("respawned pane inherited old close authority")
	}
	if attached, err := client.AttachPane(ctx, ctx, old.pane, nil, 80, 24, false); err == nil {
		_ = attached.Close()
		t.Fatal("respawned pane inherited old desktop attachment authority")
	}
	if _, outcome := client.CloseImportedSession(ctx, old, key, api.NewUUID()); outcome != "not_sent" {
		t.Fatalf("stale target reached effect: %s", outcome)
	}
	current := bind()
	key.ID = api.NewUUID()
	if _, outcome := client.CloseImportedSession(ctx, current, key, api.NewUUID()); outcome != "closed" || run("display-message", "-p", "#{server_sessions}") != "0" {
		t.Fatalf("exact close not observed: %s", outcome)
	}
}
