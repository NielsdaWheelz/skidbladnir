package sessions

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestExactClaudeRestoreUsesOnePermissionFlag(t *testing.T) {
	dir := t.TempDir()
	const profile = "claude-work2"
	const flag = "--dangerously-skip-permissions"
	if err := os.WriteFile(filepath.Join(dir, profile), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	thread := api.NewUUID()
	for _, recovery := range []bool{false, true} {
		program := "alias " + profile + "='" + profile + " " + flag + "'\n" +
			claudeResumeCommand(profile, profile, thread, recovery) + "\n"
		cmd := exec.CommandContext(t.Context(), "/bin/bash", "-O", "expand_aliases", "-c", program)
		cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		if want := flag + "\n--resume\n" + thread + "\n"; err != nil || string(out) != want {
			t.Fatalf("recovery=%t: got %q, err=%v, want %q", recovery, out, err, want)
		}
	}
}
