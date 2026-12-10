package sessions

import (
	"testing"

	processinfo "github.com/NielsdaWheelz/skidbladnir/internal/process"
)

func TestClassifyForeground(t *testing.T) {
	const shell processinfo.PID = 42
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			foreground, unknown := classifyForeground(tc.fg, shell, tc.shellName)
			if foreground != tc.foreground || unknown != tc.unknown {
				t.Fatalf("classifyForeground = (%q, %t), want (%q, %t)", foreground, unknown, tc.foreground, tc.unknown)
			}
		})
	}
}
