package main

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// terminalExec starts the host-configured login shell. A raw shell also supplies
// the names inherited from its own workspace, as its private tmux server is shared.
func terminalExec(arguments []string) error {
	if len(arguments) != 3 && len(arguments) != 4 {
		return errors.New("invalid terminal invocation")
	}
	cwd, err := base64.RawURLEncoding.DecodeString(arguments[0])
	if err != nil {
		return err
	}
	decoded, err := base64.RawURLEncoding.DecodeString(arguments[2])
	if err != nil {
		return err
	}
	shell := string(decoded)
	if err := os.Setenv("SHELL", shell); err != nil {
		return err
	}
	var allowed map[string]bool
	if len(arguments) == 4 {
		names, err := base64.RawURLEncoding.Strict().DecodeString(arguments[3])
		if err != nil {
			return err
		}
		allowed = make(map[string]bool)
		for name := range strings.SplitSeq(string(names), "\x00") {
			allowed[name] = true
		}
	}
	// Drop stale server globals and launch markers before setting new ones.
	environment := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return allowed != nil && !allowed[name] || name == "SKID_RAW_ANCHOR" || name == "SKID_RAW_PANE" || strings.HasPrefix(name, "SKIDBLADNIR_STARTUP_") || slices.Contains([]string{"SKIDBLADNIR_SHELL",
			"SKIDBLADNIR_AGENT", "SKIDBLADNIR_CLAUDE_COMMAND", "SKIDBLADNIR_CONNECTION", "SKIDBLADNIR_TERMINAL_CONTEXT",
			"SKID_REPLY_TO", "SKID_MANAGED_EXECUTION", "SKID_MANAGED_SOCKET", "SKID_MANAGED_RESULTS", "SKID_MANAGED_PROVIDER", "SKID_RESUME_THREAD", "SKID_RESTORE_ARCHIVE", "SKID_LAUNCH_ID", "SKID_REVIEW_THREAD", "SKID_REVIEW_CUTOFF", "SKID_REVIEW_EVIDENCE", "SKID_REVIEW_SETTINGS"}, name)
	})
	environment = append(environment,
		"SKIDBLADNIR_SHELL=1",
		"SKIDBLADNIR_STARTUP_PID="+strconv.Itoa(os.Getpid()),
		"SKIDBLADNIR_STARTUP_CWD="+string(cwd),
		"SKIDBLADNIR_STARTUP_HELPER="+os.Args[0],
		"SKIDBLADNIR_STARTUP_AGENT="+arguments[1])
	return syscall.Exec(shell, []string{"-" + filepath.Base(shell)}, environment)
}
