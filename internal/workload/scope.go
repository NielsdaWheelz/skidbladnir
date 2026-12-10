// Package workload places a newly launched Linux payload in its host's memory budget.
package workload

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type Kind string

const (
	Shell   Kind = "shell"
	Managed Kind = "managed"

	Slice          = "skid-work.slice"
	AutomaticSlice = "skid-work-auto.slice"
)

// Unit names the manager-owned job on a host with the workload policy.
func (kind Kind) Unit(generation string) string {
	if kind == Managed {
		return "skid-managed-" + generation + ".service"
	}
	return "skid-shell-" + generation + ".scope"
}

// Configured reports whether this host has installed the user slice policy.
func Configured() (bool, error) {
	if runtime.GOOS != "linux" {
		return false, nil
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return false, err
	}
	_, err = os.Stat(filepath.Join(config, "systemd", "user", Slice))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func budgetArgs(kind Kind, generation string, automatic bool) []string {
	slice := Slice
	if automatic {
		slice = AutomaticSlice
	}
	return []string{"--user", "--quiet", "--no-ask-password", "--collect", "--expand-environment=no",
		"--unit=" + kind.Unit(generation), "--description=skid " + string(kind), "--slice=" + slice}
}

// ShellCommand moves the pane process into its scope and execs in place,
// preserving its PID, process group, terminal and literal argv.
func ShellCommand(generation string, automatic bool, command ...string) ([]string, string, error) {
	configured, err := Configured()
	if err != nil || !configured {
		return command, "", err
	}
	if generation == "" { // an imported recovery pane has no native generation
		generation = api.NewUUID()
	}
	args := append([]string{"systemd-run"}, budgetArgs(Shell, generation, automatic)...)
	return append(append(args, "--scope", "--"), command...), Shell.Unit(generation), nil
}

// An unsuccessful reply after contacting the manager cannot prove that no
// worker was dispatched. Its durable birth and permit still own the outcome.
var ErrSubmissionUnknown = errors.New("could not confirm submission to the user service manager")

func StartManaged(ctx context.Context, cwd, generation string, automatic bool, shellCommand string) error {
	configured, err := Configured()
	if err != nil {
		return err
	}
	environment := append(os.Environ(), "TMUX=", "TMUX_PANE=")
	args := []string{"/bin/sh", "-c", shellCommand}
	if configured {
		// The user manager owns this job before it waits for capacity. A scope
		// would leave its waiting launcher in the gateway's cgroup until admitted.
		args = append(managedServiceCommand(generation, automatic, environment), args...)
	} else if runtime.GOOS == "linux" {
		// Preserve the original scope on Linux hosts without the desktop policy.
		args = append([]string{"systemd-run", "--user", "--scope", "--quiet", "--unit=skid-managed-" + generation + ".scope", "--"}, args...)
	}
	var child *exec.Cmd
	if configured {
		child = exec.CommandContext(ctx, args[0], args[1:]...)
	} else {
		child = exec.Command(args[0], args[1:]...)
	}
	child.Dir = cwd
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	child.Env = environment
	if err := child.Start(); err != nil {
		return err
	}
	if configured {
		if err := child.Wait(); err != nil {
			return errors.Join(ErrSubmissionUnknown, err)
		}
		return nil
	}
	go func() { _ = child.Wait() }()
	return nil
}

func managedServiceCommand(generation string, automatic bool, environment []string) []string {
	options := append([]string{"systemd-run"}, budgetArgs(Managed, generation, automatic)...)
	options = append(options, "--no-block", "--service-type=exec", "--same-dir", "--property=StandardOutput=null", "--property=StandardError=null")
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		options = append(options, "--setenv="+name) // values stay out of argv
	}
	return append(options, "--")
}
