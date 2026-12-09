package sessions

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestImportedAlternateShellNavigation(t *testing.T) {
	binary := os.Getenv("SKID_TEST_RETAINED_TMUX")
	if binary == "" {
		t.Skip("supply a real patched tmux executable")
	}
	dir, err := os.MkdirTemp("/tmp", "skid-alt-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("HOME", dir)
	t.Setenv("SHELL", "/bin/bash")
	t.Setenv("TMUX", "")
	t.Setenv("TMUX_PANE", "")
	conf := filepath.Join(dir, "tmux.conf")
	if err := os.WriteFile(conf, []byte("set -g default-shell /bin/bash\nset -s exit-empty off\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	const socket = "imported-surface"
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, binary, append([]string{"-L", socket, "-f", conf}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %s: %v %s", args[0], err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("new-session", "-d", "-s", "fixture")
	defer run("kill-server")
	run("set-option", "-s", tmux.ServerEpochOption, "v1-"+strings.Repeat("b", 32))
	run("send-keys", "-t", "fixture:", "printf 'original_%s\\n' alternate", "Enter")
	for deadline := time.Now().Add(2 * time.Second); !strings.Contains(run("capture-pane", "-p", "-t", "fixture:"), "original_alternate"); {
		if time.Now().After(deadline) {
			t.Fatal("private alternate shell did not print")
		}
		time.Sleep(10 * time.Millisecond)
	}
	client, err := tmux.New(binary, socket)
	if err != nil {
		t.Fatal(err)
	}
	server, ok, err := client.InspectServer(ctx)
	if err != nil || !ok {
		t.Fatalf("private server not observed: %v", err)
	}
	m := &Manager{tmux: client}
	m.admitted.Store(&server.Identity)
	m.settings.Store(&runtimeSettings{shellPath: "/bin/zsh"})
	fields := strings.Split(run("display-message", "-p", "-t", "fixture:", "#{session_id}|#{pane_id}|#{pane_pid}"), "|")
	pid, err := strconv.Atoi(fields[2])
	if err != nil {
		t.Fatal(err)
	}
	root, err := process.Observe(process.PID(pid))
	if err != nil {
		t.Fatal(err)
	}
	target := TerminalTarget{TmuxID: fields[0], IdentityToken: server.Identity.SessionToken(fields[0]), PaneID: fields[1], Root: fields[2] + "." + string(root.StartIdentity)}
	live := func(target TerminalTarget) api.LiveTarget {
		binding := api.NewOwnedBinding(api.Target{TmuxID: target.TmuxID, IdentityToken: target.IdentityToken, PaneID: target.PaneID}, "")
		return api.LiveTarget{Binding: api.ImportedBinding{Server: binding.Server, Session: binding.Session, Pane: binding.Pane, Birth: target.Root}}
	}
	t.Run("read", func(t *testing.T) {
		_, read, err := m.ReadTerminal(ctx, target, 4096)
		if err != nil || !strings.Contains(read.Text, "original_alternate") {
			t.Fatalf("exact alternate shell rejected from read: %v", err)
		}
	})
	t.Run("attach", func(t *testing.T) {
		admitted, err := m.AdmitTerminal(ctx, live(target))
		if err != nil {
			t.Fatalf("exact alternate shell rejected from attach: %v", err)
		}
		attached, err := m.OpenTerminal(ctx, ctx, admitted, terminal.Resize{Columns: 80, Rows: 24}, false)
		if err != nil {
			t.Fatal(err)
		}
		if err := attached.Close(); err != nil {
			t.Fatal(err)
		}
	})
	if _, err := m.ResolveTerminal(ctx, target); !errors.Is(err, ErrTerminalTargetChanged) {
		t.Fatal("an alternate shell inherited the semantic control contract")
	}
	if _, err := m.NativeLaunchSetup(ctx, live(target)); !errors.Is(err, ErrTerminalUnavailable) {
		t.Fatal("an alternate shell inherited launch setup")
	}
	if _, err := m.CheckoutTerminal(ctx, live(target)); !errors.Is(err, ErrTerminalTargetChanged) {
		t.Fatal("an alternate shell inherited checkout setup")
	}
	pin := m.nativeClosePin(agentBirth{}, api.Target{Root: target.Root}, pid, "")
	if pin.Provider || pin.PID != root.PID || pin.Start != root.StartIdentity {
		t.Fatalf("the exact idle alternate root was not recorded as a shell: %+v", pin)
	}
	wrong := target
	wrong.Root = fields[2] + "." + string(root.StartIdentity) + "0"
	if _, _, err := m.ReadTerminal(ctx, wrong, 4096); err == nil {
		t.Fatal("the same pane and pid were accepted with the wrong kernel birth")
	}
	admitted, err := m.AdmitTerminal(ctx, live(target))
	if err != nil {
		t.Fatal(err)
	}
	run("respawn-pane", "-k", "-t", target.PaneID)
	if _, _, err := m.ReadTerminal(ctx, target, 4096); err == nil {
		t.Fatal("old birth read the replacement pane")
	}
	if _, err := m.AdmitTerminal(ctx, live(target)); err == nil {
		t.Fatal("old birth admitted the replacement pane")
	}
	if attached, err := m.OpenTerminal(ctx, ctx, admitted, terminal.Resize{Columns: 80, Rows: 24}, false); err == nil {
		_ = attached.Close()
		t.Fatal("a visit admitted before the respawn attached to the replacement")
	}
}

func TestImportedShellCloseAwaitsPinnedRootExit(t *testing.T) {
	root, err := process.Observe(process.PID(os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	pin := nativeClosePin{PID: root.PID, Start: root.StartIdentity}
	if effect := nativeCloseEffect(ctx, pin, "", "exact close marker"); effect.Phase != api.EffectUnresolved || effect.Writer != "" {
		t.Fatalf("a terminal marker reported the observed live shell closed: %+v", effect)
	}
	pin.Start += "0"
	if effect := nativeCloseEffect(ctx, pin, "", "exact close marker"); effect.Phase != api.EffectClosed || effect.Writer != "" || !strings.HasSuffix(effect.ExitProof, "/"+string(pin.Start)) {
		t.Fatalf("the pinned earlier root did not settle as a shell: %+v", effect)
	}
}
