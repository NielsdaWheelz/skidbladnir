package workload

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestScopePlacement(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	const id = "1bafd45e-2f02-4012-b3ee-18cd827ae2f4"
	payload := []string{"/path/$release's skid", "terminal-exec", "", "abc"}
	shell, unit, err := ShellCommand(id, true, payload...)
	if err != nil || unit != "" || !slices.Equal(shell, payload) {
		t.Fatalf("standalone shell = %q, %v", shell, err)
	}
	dir := filepath.Join(config, "systemd", "user")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, Slice), []byte("[Slice]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		automatic bool
		slice     string
	}{{false, Slice}, {true, AutomaticSlice}} {
		command, unit, err := ShellCommand(id, c.automatic, payload...)
		boundary := slices.Index(command, "--")
		if err != nil || unit != Shell.Unit(id) || boundary < 0 || !slices.Equal(command[boundary+1:], payload) ||
			!slices.Contains(command[:boundary], "--unit=skid-shell-"+id+".scope") ||
			!slices.Contains(command[:boundary], "--slice="+c.slice) || !slices.Contains(command[:boundary], "--expand-environment=no") {
			t.Errorf("automatic=%t: %q, %v", c.automatic, command, err)
		}
	}
}

func TestManagedSubmission(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("PATH", dir)
	policy := filepath.Join(dir, "systemd", "user")
	if err := os.MkdirAll(policy, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(policy, Slice), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/bin/false", filepath.Join(dir, "systemd-run")); err != nil {
		t.Fatal(err)
	}
	const id = "1bafd45e-2f02-4012-b3ee-18cd827ae2f4"
	const command = "printf '%s' '$HOME'"
	if err := StartManaged(t.Context(), dir, id, true, command); !errors.Is(err, ErrSubmissionUnknown) {
		t.Fatalf("failed submission reply = %v", err)
	}
	const private = "never-put-the-value-in-argv"
	args := managedServiceCommand(id, true, []string{"SKID_PRIVATE_EXAMPLE=" + private, "TMUX=", "TMUX_PANE="})
	for _, want := range []string{"--no-block", "--same-dir", "--setenv=SKID_PRIVATE_EXAMPLE", "--slice=" + AutomaticSlice, "--unit=skid-managed-" + id + ".service"} {
		if !slices.Contains(args, want) {
			t.Fatalf("missing %q in managed request", want)
		}
	}
	if args[len(args)-1] != "--" || strings.Contains(strings.Join(args, "\x00"), private) {
		t.Fatal("managed submission lost its argv boundary or copied an environment value into argv")
	}
}
