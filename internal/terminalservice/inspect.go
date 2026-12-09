// Package terminalservice admits only the native terminal service's tmux lifetime.
package terminalservice

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

const (
	DarwinLabel = "dev.niels.skidbladnir.terminals"
	LinuxUnit   = "skidbladnir-terminals.service"
)

type State string

const (
	Managed     State = "managed"
	Absent      State = "absent"
	Unavailable State = "unavailable"
	Unmanaged   State = "unmanaged"
)

// Observation binds a stable ownership decision to the processes it describes.
// A transient loss is unavailable to admission; shutdown can report its cause.
type Observation struct {
	State       State
	Job, Server process.Observation
	Unstable    error
}

// Source is the observed terminal lifetime, even with no panes. The zero
// value is an observed absence, not permission to select any source.
type Source struct {
	server tmux.ServerIdentity
	start  process.StartIdentity
}

func (s Source) Present() bool { return s != (Source{}) }

func (o Observation) Source(observed tmux.ServerObservation) Source {
	return Source{server: observed.Identity, start: o.Server.StartIdentity}
}

// Require compares the source of the actual census before it reads panes.
func (s Source) Require(observed tmux.ServerIdentity) error {
	if s.server != observed {
		return tmux.WorkspaceSourceChanged
	}
	if !s.Present() {
		return nil
	}
	pid, err := strconv.Atoi(observed.PID)
	if err != nil {
		return err
	}
	current, err := process.Observe(process.PID(pid))
	if err != nil || current.StartIdentity != s.start {
		return errors.Join(tmux.WorkspaceSourceChanged, err)
	}
	return nil
}

// Inspect brackets the native job sample with the observed tmux process. It
// neither starts a service nor proves a previously known server is gone.
func Inspect(ctx context.Context, observed tmux.ServerObservation, present bool) (Observation, error) {
	sample := Observation{State: Unavailable}
	var err error
	if present {
		pid, e := strconv.Atoi(observed.Identity.PID)
		if e != nil {
			return sample, fmt.Errorf("terminal server pid: %w", e)
		}
		sample.Server, err = observeProcess(process.PID(pid), terminalJob)
		if err != nil {
			return unavailable(err)
		}
	}
	sample.Job, _, err = jobProcess(ctx, terminalJob)
	if err != nil {
		return unavailable(err)
	}
	if !present {
		if sample.Job.PID == 0 {
			sample.State = Absent
		}
		return sample, nil
	}
	after, err := observeProcess(sample.Server.PID, terminalJob)
	if err != nil {
		return unavailable(err)
	}
	if after != sample.Server {
		return unavailable(errKernelChanged)
	}
	sample.State = Unmanaged
	if sample.Job.PID != 0 && ownsServer(sample.Job, sample.Server) {
		sample.State = Managed
	}
	return sample, nil
}

var (
	errJobChanged    = errors.New("native service process changed during observation")
	errKernelChanged = errors.New("native kernel identity changed during observation")
)

func unavailable(err error) (Observation, error) {
	sample := Observation{State: Unavailable}
	if errors.Is(err, process.ErrProcessAbsent) || err == errJobChanged || err == errKernelChanged {
		sample.Unstable = err
		return sample, nil
	}
	return sample, err
}

func observeProcess(pid process.PID, job string) (process.Observation, error) {
	value, err := process.Observe(pid)
	if job == terminalJob && err != nil && !errors.Is(err, process.ErrProcessAbsent) {
		return value, fmt.Errorf("observe terminal service process: %w", err)
	}
	return value, err
}

// GatewayProcess observes the fixed gateway job for installation readiness and
// shutdown. A changing job or kernel lifetime is an observation failure.
func GatewayProcess(ctx context.Context) (process.Observation, bool, error) {
	return jobProcess(ctx, gatewayJob)
}

func jobProcess(ctx context.Context, job string) (process.Observation, bool, error) {
	pid, err := nativePID(ctx, job)
	if err != nil {
		return process.Observation{}, false, err
	}
	var before process.Observation
	if pid != 0 {
		before, err = observeProcess(pid, job)
		if err != nil {
			return process.Observation{}, false, err
		}
	}
	afterPID, err := nativePID(ctx, job)
	if err != nil {
		return process.Observation{}, false, err
	}
	if afterPID != pid {
		return process.Observation{}, false, errJobChanged
	}
	if pid == 0 {
		return process.Observation{}, false, nil
	}
	after, err := observeProcess(pid, job)
	if err != nil {
		return process.Observation{}, false, err
	}
	if after != before {
		return process.Observation{}, false, errKernelChanged
	}
	return before, true, nil
}
