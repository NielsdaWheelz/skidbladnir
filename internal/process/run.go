package process

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// RunGroup starts a CommandContext in its own process group. Cancellation
// kills the group, as does a normal exit with descendants still running.
func RunGroup(command *exec.Cmd) (startErr, waitErr error) {
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	command.WaitDelay = 100 * time.Millisecond
	if err := command.Start(); err != nil {
		return err, nil
	}
	err := command.Wait()
	_ = command.Cancel() // The group may already be gone.
	return nil, err
}
