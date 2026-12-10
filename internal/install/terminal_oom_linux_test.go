package install

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTerminalOOMPolicyCanUpdateAnOccupiedService(t *testing.T) {
	var i installer
	i.dirs.Config = filepath.Join(t.TempDir(), "skidbladnir")
	terminal := i.terminalService("/usr/bin/tmux")
	// The installed predecessor has no OOMPolicy in its main fragment.
	previous := strings.ReplaceAll(terminal.text, "OOMPolicy=continue\n", "")
	if err := writeServiceFile(terminal.path, previous); err != nil {
		t.Fatal(err)
	}
	if err := writeTerminalOOMPolicy(terminal); err != nil {
		t.Fatal(err)
	}
	changed, err := i.runtimeChanged(context.Background(), "", terminal)
	if err != nil || changed {
		t.Fatalf("policy installation requested terminal replacement: changed=%v err=%v", changed, err)
	}
	policyPath := filepath.Join(terminal.path+".d", "10-skid-oom.conf")
	policy, err := os.ReadFile(policyPath)
	if err != nil || string(policy) != "[Service]\nOOMPolicy=continue\n" {
		t.Fatalf("installed policy %q, %v", policy, err)
	}
	if got := terminal.ownedFiles(); !slices.Equal(got, []string{terminal.path, policyPath}) {
		t.Fatalf("terminal uninstall owns %v", got)
	}
}
