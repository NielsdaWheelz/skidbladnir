package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/appdir"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionui"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func openFleet(config string) (string, *fleetclient.Client, error) {
	if config == "" {
		var err error
		config, err = appdir.State()
		if err != nil {
			return "", nil, err
		}
	}
	config, err := filepath.Abs(config)
	if err != nil {
		return "", nil, err
	}
	client, err := fleetclient.Open(config)
	return config, client, err
}

func launchBrowser(ctx context.Context, config string, input, output *os.File, stderr io.Writer) int {
	tmuxPath, err := exec.LookPath("tmux")
	if err != nil {
		fmt.Fprintf(stderr, "skid browser: needs tmux %s on PATH. skid list and enter work without it\n", tmux.PinnedVersion)
		return 1
	}
	command, err := exec.LookPath(os.Args[0])
	if err == nil {
		command, err = filepath.Abs(command)
	}
	if err != nil {
		fmt.Fprintf(stderr, "skid browser: command path unavailable: %v\n", err)
		return 1
	}
	var next compositor.BrowserTransfer
	for {
		status, err := compositor.Launch(ctx, tmuxPath, command, config, input, output, &next)
		if err != nil {
			if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				fmt.Fprintf(stderr, "skid browser: %v\n", err)
			}
			return 1
		}
		if status != 0 {
			fmt.Fprintln(stderr, "session browser ended with an error")
			return 1
		}
		if next.Executable == "" {
			return 0
		}
		command = next.Executable
	}
}

// RunPane dispatches the compositor's private commands before public parsing.
func RunPane(ctx context.Context, pane string, args []string, input *os.File, stdout io.Writer, release sessionui.BrowserRelease) int {
	output := terminalFile(stdout)
	if output == nil || terminalFile(input) == nil {
		return 2
	}
	if pane == "checkout-diff" {
		if len(args) != 0 || sessionui.RunCheckoutDiff(ctx, input, output) != nil {
			return 1
		}
		return 0
	}
	first, second := "--compositor", "--tmux"
	if pane == "stage" {
		first, second = "--outcome", "--ref"
	}
	if len(args)%2 != 0 {
		return 2
	}
	flags := make(map[string]string, 3)
	for i := 0; i < len(args); i += 2 {
		name, value := args[i], args[i+1]
		switch name {
		case "--config", first, second:
		case "--visit", "--ready", "--opening":
			if pane != "stage" {
				return 2
			}
		default:
			return 2
		}
		if value == "" || flags[name] != "" {
			return 2
		}
		flags[name] = value
	}
	if flags[first] == "" || flags[second] == "" {
		return 2
	}
	if pane == "stage" {
		var visit int
		if raw := flags["--visit"]; raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 || flags["--ready"] != "" {
				return 2
			}
			visit = n
		}
		opening := flags["--opening"]
		if opening != "" && (opening != "1" || visit == 0) {
			return 2
		}
		return runStage(ctx, flags["--config"], flags["--outcome"], flags["--ref"], flags["--ready"], visit, opening == "1", input, output)
	}

	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	config, client, err := openFleet(flags["--config"])
	if err != nil {
		return 1
	}
	comp, err := compositor.Open(flags["--compositor"], flags["--tmux"], os.Args[0], config)
	if err != nil {
		return 1
	}
	defer comp.Close()
	applyCtx, cancelApply := context.WithTimeout(ctx, 10*time.Second)
	applied := make(chan struct{})
	go func() {
		defer close(applied)
		_ = client.Apply(applyCtx) // cached direct access stays available; skid status reports pending configuration.
	}()
	defer func() { cancelApply(); <-applied }()
	if sessionui.Run(ctx, client, input, output, comp, release) != nil {
		return 1
	}
	return 0
}

func runStage(ctx context.Context, config, outcome, encodedRef, readyPath string, visit int, opening bool, input, output *os.File) int {
	var result terminalclient.Result
	target, err := fleetclient.DecodeRawTerminalTarget(encodedRef)
	if err != nil {
		result.Err = &fleetclient.Failure{Code: "invalid_input", Dispatch: "not_sent"}
	} else if _, client, err := openFleet(config); err != nil {
		result.Err = &fleetclient.Failure{Code: "configuration_invalid", Dispatch: "not_sent"}
	} else {
		if readyPath != "" {
			result = terminalclient.RunReaderStage(ctx, client, target, input, output,
				func() error { return compositor.WriteHandoff(readyPath, []byte("ready\n")) })
		} else {
			wire, err := compositor.ConnectNavigation(ctx, filepath.Dir(outcome), strconv.Itoa(visit))
			if err != nil {
				result.Err = errors.New("desktop keyboard connection unavailable")
			} else {
				defer wire.Close()
				result = terminalclient.RunStage(ctx, client, target, input, output, wire, opening,
					func() error { return compositor.PresentStage(outcome, visit) },
					func(rejected bool) error { return compositor.ReportStageSize(outcome, visit, rejected) })
			}
		}
	}
	data, err := json.Marshal(stageOutcome(result))
	if err != nil || compositor.WriteHandoff(outcome, append(data, '\n')) != nil {
		return 1
	}
	return 0
}

func stageOutcome(result terminalclient.Result) compositor.StageOutcome {
	out := compositor.StageOutcome{Kind: compositor.StageOther}
	var failure *fleetclient.Failure
	switch {
	case result.Err == nil:
		out.Kind = compositor.StageDetached
		out.Summary = "terminal detached"
	case errors.Is(result.Err, terminalclient.ErrDisconnected):
		out.Kind = compositor.PostReadyDisconnect
		out.Summary = result.Err.Error()
	case errors.Is(result.Err, terminalclient.ErrClientEnded):
		out.Kind = compositor.PostReadyDisconnect
		out.Summary = "the host ended the terminal connection; work may continue"
	case errors.As(result.Err, &failure):
		out.Summary = fleetview.ErrorMessage(*failure, fleetclient.Request{})
	default:
		out.Summary = result.Err.Error()
	}
	out.Summary = displaytext.SingleLine(out.Summary)
	if limit := 512; len(out.Summary) > limit {
		for !utf8.RuneStart(out.Summary[limit]) {
			limit--
		}
		out.Summary = out.Summary[:limit]
	}
	if result.RestoreErr != nil {
		out.Diagnostics = append(out.Diagnostics, result.RestoreErr.Error())
	}
	if result.NotificationErr != nil {
		out.Diagnostics = append(out.Diagnostics, "notifications unavailable")
	}
	return out
}
