package process

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
)

// ErrProcessAbsent and ErrProcessNotPermitted are the closed set of stable
// per-process observation failures. Every other observation error is a
// transient or malformed kernel read.
var (
	ErrProcessAbsent       = errors.New("process is absent")
	ErrProcessNotPermitted = errors.New("process is outside the caller's observation boundary")
	ErrForegroundMismatch  = errors.New("foreground process changed")
)

type PID int
type StartIdentity string
type TerminalDevice uint64

// Observation is one kernel sample of a process. Its identity is PID and
// StartIdentity, which exec keeps, so Executable is the only witness of an exec.
// It is comparable: == is sample equality.
type Observation struct {
	PID                    PID
	ParentPID              PID
	ProcessGroup           PID
	SessionID              PID
	TerminalDevice         TerminalDevice
	ForegroundProcessGroup PID
	Executable             string
	StartIdentity          StartIdentity
}

func (observation Observation) ExecutableBase() string { return filepath.Base(observation.Executable) }

// Observe is one kernel sample of pid, never retried: a transient read error
// fails it. Exec keeps PID and StartIdentity, so one sample proves identity
// (recovery's server check); it can mix two images' other fields, so a
// foreground decision that must not read stale requires a bracket that closes
// with an equal sample. A display that tolerates one stale tick needs none.
func Observe(pid PID) (Observation, error) {
	if pid <= 0 {
		return Observation{}, errors.New("invalid process id")
	}
	return observeOnce(pid)
}

func ObserveForeground(panePID PID) (Observation, error) {
	foreground, err := foregroundProcessGroup(panePID)
	if err != nil {
		return Observation{}, err
	}
	return Observe(foreground)
}

// InteractiveRootShell distinguishes the configured login shell from a shell
// running a script, including a script which is itself the pane root. The
// installer separately requires the operator to finish work at the prompt.
func InteractiveRootShell(panePID PID, fg Observation, configured string) bool {
	if panePID != fg.PID || !InteractiveShellProcess(fg, configured) {
		return false
	}
	after, err := ObserveForeground(panePID)
	return err == nil && after == fg
}

// InteractiveShellProcess recognizes the shell which owns a pane even while a child command has the tty.
func InteractiveShellProcess(root Observation, configured string) bool {
	if root.ProcessGroup != root.PID || root.SessionID != root.PID {
		return false
	}
	shell, err := filepath.EvalSymlinks(configured)
	if err != nil || shell != root.Executable {
		return false
	}
	raw, err := observeArguments(root.PID)
	if err != nil || len(raw) == 0 || raw[len(raw)-1] != 0 {
		return false
	}
	args := bytes.Split(raw[:len(raw)-1], []byte{0})
	if strings.TrimPrefix(filepath.Base(string(args[0])), "-") != filepath.Base(shell) {
		return false
	}
	for _, b := range args[1:] {
		flag := string(b)
		if flag == "--login" || flag == "--norc" || flag == "--noprofile" {
			continue
		}
		if len(flag) < 2 || flag[0] != '-' || strings.Trim(flag[1:], "ilf") != "" {
			return false
		}
	}
	after, err := Observe(root.PID)
	return err == nil && after == root
}

// ObserveForegroundEnvironment reads expected.PID's allowlisted environment,
// then requires terminalPID's foreground to still equal expected. expected must
// be a sample the caller has just taken: it opens the bracket this closes.
func ObserveForegroundEnvironment(terminalPID PID, expected Observation) (map[string]string, error) {
	environment, readErr := observeEnvironment(expected.PID)
	if after, err := ObserveForeground(terminalPID); err != nil || after != expected {
		return nil, ErrForegroundMismatch
	}
	return environment, readErr
}

// ObserveEnvironment reads only the allowlisted fields and rechecks the actor.
func ObserveEnvironment(expected Observation) (map[string]string, error) {
	environment, readErr := observeEnvironment(expected.PID)
	if after, err := Observe(expected.PID); err != nil || after != expected {
		return nil, ErrForegroundMismatch
	}
	return environment, readErr
}

func ObserveForegroundArguments(terminalPID PID, expected Observation) ([]string, error) {
	arguments, err := observeArguments(expected.PID)
	if after, err := ObserveForeground(terminalPID); err != nil || after != expected {
		return nil, ErrForegroundMismatch
	}
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(arguments), "\x00"), "\x00"), nil
}

// ObserveCurrentDirectory reads pid's cwd, then requires pid to still equal
// expected, the caller's fresh sample. A stable missing cwd is the read error.
func ObserveCurrentDirectory(pid PID, expected Observation) (string, error) {
	cwd, readErr := observeCurrentDirectory(pid)
	if after, err := Observe(pid); err != nil || after != expected {
		return "", ErrForegroundMismatch
	}
	return cwd, readErr
}

func allowedEnvironment(contents []byte) (map[string]string, error) {
	if len(contents) > 1<<20 || len(contents) > 0 && contents[len(contents)-1] != 0 {
		return nil, errors.New("process environment is incomplete or too large")
	}
	result := make(map[string]string, 3)
	if len(contents) == 0 {
		return result, nil
	}
	for _, entry := range bytes.Split(contents[:len(contents)-1], []byte{0}) {
		name, value, found := bytes.Cut(entry, []byte{'='})
		if !found {
			return nil, errors.New("process environment has an incomplete record")
		}
		key := string(name)
		switch key {
		case "CODEX_HOME", "PWD", "SKID_REPLY_TO",
			"SKID_NATIVE_WAIT_NONCE", "SKID_NATIVE_WAIT_PARENT", "SKID_NATIVE_RECEIVER_PID", "SKID_NATIVE_ARGV_SHA256", "SKID_NATIVE_PROFILE", "SKID_NATIVE_CWD", "SKID_NATIVE_ACCESS", "CLAUDE_CONFIG_DIR", "HOME", "SKIDBLADNIR_CONNECTION", "SKID_MANAGED_SOCKET", "SKID_MANAGED_PROVIDER", "SKID_LAUNCH_ID", "SKID_RESUME_THREAD":
		default:
			continue
		}
		if _, exists := result[key]; exists {
			return nil, errors.New("process environment has a duplicate requested key")
		}
		result[key] = string(value)
	}
	return result, nil
}
