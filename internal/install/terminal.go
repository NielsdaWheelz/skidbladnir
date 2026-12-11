package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalservice"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// ActionRequired is an expected refusal the owner must resolve before retrying.
type ActionRequired struct{ Err error }

func (e *ActionRequired) Error() string { return e.Err.Error() }
func (e *ActionRequired) Unwrap() error { return e.Err }

const drainInstructions = "finish work, close the tmux sessions and pause new session creation while rerunning this operation"
const conflictInstructions = "the default tmux server was started outside the terminal service. finish work, close its sessions and pause new session creation. stop the empty server, then rerun the installer."

func (i *installer) stopTerminal(ctx context.Context, s service, observed tmux.ServerObservation, present bool) error {
	owned, err := terminalservice.Inspect(ctx, observed, present)
	if err != nil {
		return err
	}
	if owned.Unstable != nil {
		return owned.Unstable
	}
	if owned.State != terminalservice.Managed && owned.State != terminalservice.Absent {
		return errors.New("the drained terminal runtime changed before shutdown; " + drainInstructions)
	}
	return i.stopObservedTerminal(ctx, s, owned)
}

func (i *installer) stopObservedTerminal(ctx context.Context, s service, observed terminalservice.Observation) error {
	if err := i.stopService(ctx, s); err != nil {
		return err
	}
	if observed.State == terminalservice.Managed {
		return waitStopped(ctx, observed.Job, observed.Server)
	}
	return nil
}

func terminalClient() (tmux.Client, error) {
	path, err := exec.LookPath("tmux")
	if err != nil {
		return tmux.Client{}, err
	}
	return tmux.New(path, "")
}

func (i *installer) inspectTerminal(ctx context.Context, drain bool) (tmux.ServerObservation, terminalservice.Source, error) {
	client, err := terminalClient()
	if err != nil {
		return tmux.ServerObservation{}, terminalservice.Source{}, err
	}
	observed, present, err := client.InspectServer(ctx)
	if err != nil {
		return observed, terminalservice.Source{}, fmt.Errorf("the terminal server cannot be inspected: %w", err)
	}
	state, err := terminalservice.Inspect(ctx, observed, present)
	if err != nil {
		return observed, terminalservice.Source{}, fmt.Errorf("the terminal service cannot be inspected: %w", err)
	}
	switch state.State {
	case terminalservice.Unmanaged:
		return observed, terminalservice.Source{}, &ActionRequired{errors.New(conflictInstructions)}
	case terminalservice.Unavailable:
		return observed, terminalservice.Source{}, &ActionRequired{errors.New("the terminal service is unavailable on this machine; repair terminal-service setup before rerunning this operation")}
	case terminalservice.Managed, terminalservice.Absent:
	}
	if drain && observed.SessionCount != 0 {
		return observed, terminalservice.Source{}, &ActionRequired{errors.New("tmux sessions are still running; " + drainInstructions)}
	}
	if drain {
		if err = i.checkCheckpoint(observed, present); err != nil {
			return observed, terminalservice.Source{}, err
		}
	}
	return observed, state.Source(observed), nil
}

func (i *installer) checkCheckpoint(observed tmux.ServerObservation, present bool) error {
	path := filepath.Join(i.dirs.State, "workspace.json")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	local, err := fleet.ReadLocal(i.dirs.State)
	if err != nil {
		return fmt.Errorf("the workspace checkpoint cannot be checked without readable installed state: %w", err)
	}
	handle, err := machine.Parse(local.Machine)
	if err != nil {
		return err
	}
	if err = sessions.CheckDrainedCheckpoint(path, handle, i.dirs.Home, observed, present); err != nil {
		return fmt.Errorf("the workspace checkpoint is not drained; repair it using the current installation: %w", err)
	}
	return nil
}

type retainedTerminal struct {
	source  terminalservice.Source
	version string
}

func (i *installer) waitTerminal(ctx context.Context, retained *retainedTerminal, afterRetirement bool) (retainedTerminal, error) {
	ready, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	client, err := terminalClient()
	if err != nil {
		return retainedTerminal{}, err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var last error
	for {
		observed, present, inspectErr := client.InspectServer(ready)
		if inspectErr == nil {
			state, stateErr := terminalservice.Inspect(ready, observed, present)
			if stateErr == nil && state.State == terminalservice.Managed {
				source := state.Source(observed)
				options, optionErr := client.Output(ready, "terminal-service-readiness", "display-message", "-p", "#{version}|#{exit-empty}|#{exit-unattached}")
				if optionErr == nil {
					version, flags, valid := strings.Cut(options, "|")
					if !valid {
						return retainedTerminal{}, tmux.WorkspaceProtocolInvalid
					}
					if err := checkTerminalReadiness(version, source, retained); err != nil {
						return retainedTerminal{}, err
					}
					if flags != "0|0" {
						return retainedTerminal{}, errors.New("the terminal service requires exit-empty off and exit-unattached off; correct those settings in your tmux configuration, then rerun the installer")
					}
					after, ok, afterErr := client.InspectServer(ready)
					if afterErr == nil && ok && after.Identity == observed.Identity {
						if err := client.ProbePaneClient(ready, after.Identity); err != nil {
							return retainedTerminal{}, err
						}
						if err := i.reportCodexServers(ready, client, afterRetirement); err != nil {
							return retainedTerminal{}, err
						}
						return retainedTerminal{source: source, version: version}, nil
					}
				}
				last = optionErr
			} else if state.State == terminalservice.Unmanaged {
				return retainedTerminal{}, errors.New(conflictInstructions)
			} else {
				last = stateErr
			}
		} else {
			last = inspectErr
		}
		select {
		case <-ready.Done():
			return retainedTerminal{}, fmt.Errorf("the terminal service did not become ready within 5 s; check tmux configuration and set exit-empty off and exit-unattached off: %w", errors.Join(ready.Err(), last))
		case <-ticker.C:
		}
	}
}

func (i *installer) reportCodexServers(ctx context.Context, client tmux.Client, requirePinned bool) error {
	reports, err := client.CodexServers(ctx, requirePinned)
	for _, report := range reports {
		if report != "" {
			fmt.Fprintln(i.stdout, report)
		}
	}
	return err
}

func checkTerminalReadiness(version string, source terminalservice.Source, retained *retainedTerminal) error {
	if retained != nil && source != retained.source {
		return tmux.WorkspaceSourceChanged
	}
	// Only a verified conversion can keep its observed outgoing process.
	// New terminal services must always start the current pinned executable.
	if version != tmux.PinnedVersion && (retained == nil || version != retained.version) {
		return errors.New("the terminal service is running the outgoing tmux. finish the quiet-window activation")
	}
	return nil
}

func (i *installer) requireTerminalSource(ctx context.Context, expected terminalservice.Source) error {
	_, observed, err := i.inspectTerminal(ctx, false)
	if err == nil && observed != expected {
		return tmux.WorkspaceSourceChanged
	}
	return err
}

func requirePinnedTerminalClient(ctx context.Context, binary string) error {
	version, err := exec.CommandContext(ctx, binary, "-V").Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(version)) != "tmux "+tmux.PinnedVersion {
		return errors.New("activate the staged tmux at the terminal service launch path")
	}
	return nil
}

func (i *installer) runtimeChanged(ctx context.Context, payload string, s service) (bool, error) {
	sameRuntime := true
	if runtime.GOOS == "darwin" {
		installedApp := filepath.Join(i.dirs.Data, "terminal-runtime", "SkidTerminals.app")
		if _, err := os.Stat(installedApp); errors.Is(err, os.ErrNotExist) {
			sameRuntime = false
		} else if err != nil {
			return false, err
		} else {
			var err error
			sameRuntime, err = sameMacRuntime(ctx, installedApp, filepath.Join(payload, "terminal-runtime", "SkidTerminals.app"))
			if err != nil {
				return false, fmt.Errorf("the installed terminal runtime cannot be verified; drain and stop it, then repair its files from a verified release before rerunning: %w", err)
			}
		}
	}
	installed, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !sameRuntime || bytes.Equal(installed, []byte(s.text)) {
		return !sameRuntime, nil
	}
	// The installer itself prepends its bin directory to new login shells.
	// This alone does not replace the running tmux executable or service.
	path := i.servicePath(true)
	prior, added := strings.CutPrefix(path, i.dirs.Bin+string(os.PathListSeparator))
	if added {
		entry := func(value string) string {
			if runtime.GOOS == "linux" {
				return "Environment=" + systemdQuote("PATH="+value) + "\n"
			}
			return "<key>PATH</key><string>" + xmlText(value) + "</string>"
		}
		if strings.Replace(s.text, entry(path), entry(prior), 1) == string(installed) {
			return false, nil
		}
	}
	return true, nil
}

func (i *installer) retireEmptyTerminals(ctx context.Context, outgoing string) error {
	old, err := tmux.New(outgoing, "")
	if err != nil {
		return err
	}
	current, err := exec.LookPath("tmux")
	if err != nil {
		return err
	}
	if err := requirePinnedTerminalClient(ctx, current); err != nil {
		return err
	}
	oldFile, err := os.Stat(outgoing)
	if err != nil {
		return err
	}
	currentFile, err := os.Stat(current)
	if err != nil {
		return err
	}
	if os.SameFile(oldFile, currentFile) {
		return errors.New("publish pinned tmux and use a separate retained outgoing client")
	}
	observed, present, err := old.InspectServer(ctx)
	if err != nil {
		return err
	}
	if err = i.checkCheckpoint(observed, present); err != nil {
		return err
	}
	retirement, err := old.PrepareEmptyRetirement(ctx, tmux.PinnedVersion)
	if err != nil {
		return err
	}
	retiring, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err = retirement.Retire(retiring); err != nil {
		return err
	}

	// An exited LaunchAgent can remain loaded. Kickstart without -k also
	// handles retry after retirement has already finished.
	service := i.terminalService(current)
	if runtime.GOOS == "darwin" {
		target := "gui/" + strconv.Itoa(os.Getuid()) + "/" + service.name
		err = command(ctx, io.Discard, io.Discard, "launchctl", "print", target)
		var exit *exec.ExitError
		switch {
		case err == nil:
			err = command(ctx, i.stdout, i.stderr, "launchctl", "kickstart", target)
		case errors.As(err, &exit) && exit.ExitCode() == 113:
			err = i.startService(ctx, service)
		}
	} else {
		err = command(ctx, i.stdout, i.stderr, "systemctl", "--user", "start", service.name)
	}
	if err != nil {
		return err
	}
	_, err = i.waitTerminal(ctx, nil, true)
	return err
}
