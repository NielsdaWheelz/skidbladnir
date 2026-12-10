package sessions

import (
	"path/filepath"
	"testing"

	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

func TestClassifyForeground(t *testing.T) {
	const root processinfo.PID = 42
	shells := map[string]struct{}{"zsh": {}, "bash": {}}
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	for _, tc := range []struct {
		name       string
		fg         *processinfo.Observation
		foreground string
		unknown    bool
	}{
		{"no sample", nil, "", true},
		{"bash root on zsh host", &processinfo.Observation{PID: root, Executable: "/bin/bash"}, "", false},
		{"unlinked shell image", &processinfo.Observation{PID: root, Executable: "/bin/zsh (deleted)"}, "", false},
		{"exec htop", &processinfo.Observation{PID: root, Executable: "/usr/bin/htop"}, "htop", false},
		{"child shell job", &processinfo.Observation{PID: root + 1, Executable: "/bin/zsh"}, "zsh", false},
		{"imported root running codex", &processinfo.Observation{PID: root, Executable: "/bin/codex"}, "codex", false},
		{"unlinked versioned claude", &processinfo.Observation{PID: root, Executable: filepath.Join(userHome, ".local/share/claude/versions/2.1.334 (deleted)")}, "claude", false},
		{"agy foreground", &processinfo.Observation{PID: root + 1, Executable: filepath.Join(userHome, ".local/bin/agy")}, "agy", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			foreground, unknown := classifyForeground(tc.fg, root, shells)
			if foreground != tc.foreground || unknown != tc.unknown {
				t.Fatalf("classifyForeground = (%q, %t), want (%q, %t)", foreground, unknown, tc.foreground, tc.unknown)
			}
		})
	}
}
