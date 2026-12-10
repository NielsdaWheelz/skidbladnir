package sessions

import (
	"path/filepath"
	"testing"

	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

func TestClassifyForeground(t *testing.T) {
	const shell processinfo.PID = 42
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	for _, tc := range []struct {
		name       string
		fg         *processinfo.Observation
		shellName  string
		foreground string
		unknown    bool
	}{
		{"no sample", nil, "zsh", "", true},
		{"shell at prompt", &processinfo.Observation{PID: shell, Executable: "/bin/zsh"}, "zsh", "", false},
		{"unlinked shell image", &processinfo.Observation{PID: shell, Executable: "/bin/zsh (deleted)"}, "zsh", "", false},
		{"exec vim", &processinfo.Observation{PID: shell, Executable: "/usr/bin/vim"}, "zsh", "vim", false},
		{"child shell job", &processinfo.Observation{PID: shell + 1, Executable: "/bin/zsh"}, "zsh", "zsh", false},
		{"unresolved shell path", &processinfo.Observation{PID: shell, Executable: "/bin/zsh"}, "", "", true},
		{"direct root running codex", &processinfo.Observation{PID: shell, Executable: "/bin/codex"}, "codex", "codex", false},
		{"direct root running claude", &processinfo.Observation{PID: shell, Executable: filepath.Join(userHome, ".local/share/claude/versions/2.1.334")}, "2.1.334", "claude", false},
		{"agy foreground", &processinfo.Observation{PID: shell + 1, Executable: filepath.Join(userHome, ".local/bin/agy")}, "zsh", "agy", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			foreground, unknown := classifyForeground(tc.fg, shell, tc.shellName)
			if foreground != tc.foreground || unknown != tc.unknown {
				t.Fatalf("classifyForeground = (%q, %t), want (%q, %t)", foreground, unknown, tc.foreground, tc.unknown)
			}
		})
	}
}
