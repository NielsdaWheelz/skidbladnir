package hostconfig

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
)

// EditorCommand prepares the configured host command with the selected path in $1.
func EditorCommand(editor, workspace, path string) *exec.Cmd {
	command := exec.Command("/bin/sh", "-c", editor, "sh", path)
	command.Dir = workspace
	command.Env = slices.DeleteFunc(os.Environ(), func(value string) bool {
		return strings.HasPrefix(value, "TMUX=") || strings.HasPrefix(value, "TMUX_PANE=") ||
			strings.HasPrefix(value, "ELECTRON_RUN_AS_NODE=")
	})
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return command
}
