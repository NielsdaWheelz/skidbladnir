package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/NielsdaWheelz/skidbladnir/internal/agentcli"
	"github.com/NielsdaWheelz/skidbladnir/internal/install"
	"io"
	"os"
	"slices"
	"strconv"
)

const (
	exitFailure = 1
	exitUsage   = 64
)

var (
	releaseVersion = "dev"
	releaseSHA     = "unknown"
)

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }
func run(arguments []string, stdin *os.File, stdout, stderr io.Writer) int {
	if len(arguments) == 0 {
		return agentcli.Run(context.Background(), arguments, stdin, stdout, stderr)
	}
	// internal/install parses the installation commands' flags and owns their help.
	if len(arguments) == 2 && arguments[0] == "help" && slices.Contains([]string{"install", "update", "uninstall"}, arguments[1]) {
		arguments = []string{arguments[1], "-h"}
	}
	switch arguments[0] {
	case "rail", "stage", "review-reader":
		return agentcli.RunPane(context.Background(), arguments[0], arguments[1:], stdin, stdout)
	case "claude-usage":
		if len(arguments) == 2 && (arguments[1] == "-h" || arguments[1] == "--help") {
			return commandHelp(stdout, "claude-usage")
		}
		if len(arguments) != 1 {
			commandHelp(stderr, "claude-usage")
			return exitUsage
		}
		if err := writeClaudeUsage(stdout, stderr); err != nil {
			fmt.Fprintln(stderr, "unable to write claude usage")
			return exitFailure
		}
		return 0
	case "terminal-context":
		if err := terminalContext(arguments[1:]); err != nil {
			fmt.Fprintln(stderr, "terminal context unavailable")
			return exitFailure
		}
		return 0
	case "peer-address":
		if len(arguments) != 3 {
			return exitUsage
		}
		pid, err := strconv.Atoi(arguments[2])
		if err != nil {
			return exitUsage
		}
		address, err := agentcli.StampPeer(context.Background(), arguments[1], pid)
		if err != nil {
			return exitFailure
		}
		if _, err := fmt.Fprintln(stdout, address); err != nil {
			return exitFailure
		}
		return 0
	case "agent-exec":
		if err := agentExec(arguments[1:]); err != nil {
			fmt.Fprintln(stderr, "agent startup failed")
			return exitFailure
		}
		return 0
	case "terminal-exec":
		if err := terminalExec(arguments[1:]); err != nil {
			fmt.Fprintln(stderr, "terminal startup failed")
			return exitFailure
		}
		return 0
	case "version", "--version":
		if len(arguments) == 2 && (arguments[1] == "-h" || arguments[1] == "--help") {
			return commandHelp(stdout, "version")
		}
		if len(arguments) != 1 {
			commandHelp(stderr, "version")
			return exitUsage
		}
		if _, err := fmt.Fprintf(stdout, "%s %s\n", releaseVersion, releaseSHA); err != nil {
			return exitFailure
		}
		return 0
	case "serve":
		if len(arguments) == 2 && (arguments[1] == "-h" || arguments[1] == "--help") {
			return commandHelp(stdout, "serve")
		}
		if len(arguments) != 1 {
			commandHelp(stderr, "serve")
			return exitUsage
		}
		if err := serveStandalone(stdout); err != nil {
			fmt.Fprintf(stderr, "skid service: %v\n", err)
			return exitFailure
		}
		return 0
	case "connect", "join", "remove", "recover", "status", "apply":
		return fleetCommand(arguments, stdin, stdout, stderr)
	case "install", "update", "uninstall":
		if err := install.Run(context.Background(), arguments, stdout, stderr); err != nil {
			fmt.Fprintf(stderr, "skid %s: %v\n", arguments[0], err)
			var action *install.ActionRequired
			if errors.As(err, &action) {
				return 2
			}
			return exitFailure
		}
		return 0
	default:
		return agentcli.Run(context.Background(), arguments, stdin, stdout, stderr)
	}
}

// commandHelp writes the help of a command parsed here; agentcli owns the text.
func commandHelp(w io.Writer, command string) int {
	text, _ := agentcli.Help(command)
	if _, err := io.WriteString(w, text); err != nil {
		return exitFailure
	}
	return 0
}
