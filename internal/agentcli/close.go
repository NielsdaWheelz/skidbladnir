package agentcli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/muesli/cancelreader"
)

func writeClosePreview(writer io.Writer, targets []fleetclient.CloseTarget, terminalOnly bool) {
	question, effect, rows := fleetview.ClosePreview(targets, terminalOnly)
	fmt.Fprintln(writer, question)
	fmt.Fprintln(writer, effect)
	for _, row := range rows {
		fmt.Fprintf(writer, "  %s\n", row)
	}
}

func interactiveClose(ctx context.Context, client *fleetclient.Client, parsed command, stdin, stdout *os.File, stderr io.Writer) int {
	plan, failure := client.PreviewClose(ctx, parsed.request)
	if failure != nil {
		return render(parsed, fleetclient.Result{Error: failure}, stdout, stderr)
	}
	status, _ := closeReviewedPlan(ctx, client, parsed, plan, len(plan.Targets) > 1, stdin, stdout, stderr)
	return status
}

func closeReviewedPlan(ctx context.Context, client *fleetclient.Client, parsed command, plan fleetclient.ClosePlan, ask bool, stdin, stdout *os.File, stderr io.Writer) (status int, declined bool) {
	if ask {
		writeClosePreview(stdout, plan.Targets, plan.TerminalOnly)
		fmt.Fprint(stdout, "type yes to close this branch: ")
		reader, err := cancelreader.NewReader(stdin)
		if err != nil {
			return render(parsed, fleetclient.Failed("input_unavailable", "not_sent"), stdout, stderr), false
		}
		done := make(chan struct{})
		stop := context.AfterFunc(ctx, func() { reader.Cancel(); close(done) })
		answer, err := bufio.NewReader(io.LimitReader(reader, 32)).ReadString('\n')
		if !stop() {
			<-done
		}
		reader.Close()
		if ctx.Err() != nil || err != nil || strings.TrimSpace(answer) != "yes" {
			fmt.Fprintln(stdout, "cancelled")
			return 1, ctx.Err() == nil && err == nil
		}
	}
	result := fleetclient.Result{OK: true, Value: client.ConfirmClose(ctx, plan)}
	return render(parsed, result, stdout, stderr), false
}

func enterRawTerminal(ctx context.Context, client *fleetclient.Client, target fleetclient.RawTerminalTarget, input, output *os.File, stderr io.Writer) int {
	fmt.Fprintln(stderr, "ctrl+b then d detaches · ctrl+b then x reviews closing the session and its descendants")
	for {
		result := terminalclient.Run(ctx, client, target, input, output)
		if result.NotificationErr != nil {
			fmt.Fprintln(stderr, "notifications unavailable")
		}
		if result.RestoreErr != nil || !errors.Is(result.Err, terminalclient.ErrCloseRequested) {
			if err := errors.Join(result.Err, result.RestoreErr); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			return 0
		}
		closeCommand := command{request: fleetclient.Request{Operation: "close", Ref: target.Reference}, machines: client.Machines()}
		plan, failure := client.PreviewTerminalClose(ctx, target)
		if failure != nil {
			return render(closeCommand, fleetclient.Result{Error: failure}, output, stderr)
		}
		status, declined := closeReviewedPlan(ctx, client, closeCommand, plan, true, input, output, stderr)
		if !declined {
			return status
		}
	}
}
