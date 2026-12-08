package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentcli"
	"github.com/NielsdaWheelz/skidbladnir/internal/agynative"
	"github.com/NielsdaWheelz/skidbladnir/internal/install"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionui"
	tmuxclient "github.com/NielsdaWheelz/skidbladnir/internal/tmux"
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
	if len(arguments) == 2 && arguments[0] == "help" && slices.Contains([]string{"install", "update", "uninstall", "lifecycle-store"}, arguments[1]) {
		arguments = []string{arguments[1], "-h"}
	}
	switch arguments[0] {
	case "config":
		return renderConfig(arguments[1:], stdout, stderr)
	case "agy-observe":
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var err error
		switch {
		case len(arguments) == 2 && arguments[1] == "statusline":
			err = agynative.Observe(ctx, stdin, "")
		case len(arguments) == 3 && arguments[1] == "statusline":
			err = agynative.Observe(ctx, stdin, arguments[2])
		case len(arguments) == 3 && arguments[1] == "assignment":
			err = agynative.RecordAssignment(ctx, arguments[2], stdin, stdout)
		default:
			return exitUsage
		}
		if err != nil {
			return exitFailure
		}
		return 0
	case "rail", "stage", "checkout-diff":
		return agentcli.RunPane(context.Background(), arguments[0], arguments[1:], stdin, stdout, sessionui.BrowserRelease{
			Running: releaseVersion, Newer: func() (string, string) { return install.NewerBrowser(releaseVersion) },
		})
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
	case "terminal-own":
		if err := tmuxclient.OwnRawTerminal(arguments[1:]); err != nil {
			fmt.Fprintln(stderr, "terminal startup failed:", err)
			return exitFailure
		}
		return 0
	case "terminal-exec":
		if err := terminalExec(arguments[1:]); err != nil {
			fmt.Fprintln(stderr, "terminal startup failed")
			return exitFailure
		}
		return 0
	case "version", "--version", "claude-usage", "serve":
		command := arguments[0]
		if command == "--version" {
			command = "version"
		}
		if len(arguments) > 1 {
			help := agentcli.Help(command)
			if len(arguments) == 2 && (arguments[1] == "-h" || arguments[1] == "--help") {
				return help.Print(stdout)
			}
			help.Print(stderr)
			return exitUsage
		}
		switch command {
		case "version":
			if _, err := fmt.Fprintf(stdout, "%s %s\n", releaseVersion, releaseSHA); err != nil {
				return exitFailure
			}
		case "claude-usage":
			if err := writeClaudeUsage(stdout, stderr); err != nil {
				fmt.Fprintln(stderr, "unable to write claude usage")
				return exitFailure
			}
		case "serve":
			if err := serveStandalone(stdout); err != nil {
				fmt.Fprintf(stderr, "skid service: %v\n", err)
				return exitFailure
			}
		}
		return 0
	case "connect", "join", "remove", "recover", "status", "apply":
		return fleetCommand(arguments, stdin, stdout, stderr)
	case "lifecycle-store":
		if err := install.LifecycleStore(context.Background(), arguments[1:], stdout); err != nil {
			fmt.Fprintln(stderr, "skid lifecycle-store:", err)
			return exitFailure
		}
		return 0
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
