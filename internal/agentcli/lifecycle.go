package agentcli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/muesli/cancelreader"
)

func lifecycleCLIshell(ctx context.Context, client *fleetclient.Client, command command, stdout, stderr io.Writer) int {
	if !command.json {
		fmt.Fprintln(stderr, "checking shell")
	}
	ctx, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
	defer cancel()
	prior, _ := api.ParseOperationKey(command.request.ID)
	key, receipt, err := client.ShellFrom(ctx, *command.live, prior)
	operation := ""
	if key.Valid() {
		operation = key.String()
	}
	return lifecycleCLIreply(command, stdout, stderr, receipt.Phase == api.LaunchOpened, receipt, operation, err)
}

func enterNative(ctx context.Context, client *fleetclient.Client, command command, raw fleetclient.RawTerminalTarget, input, output *os.File, stderr io.Writer) int {
	// Capture the host authority with the initial selection, before the close chord.
	observation, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
	selected := client.CurrentPeer(observation, command.live.Address.Host)
	cancel()
	name, host := raw.Reference.TmuxID, command.live.Address.Host
	if selected.OK {
		peer := selected.Value.(fleetclient.Peer)
		for _, row := range peer.Sessions {
			if slices.Contains(row.LiveTargets, *command.live) && peer.LifecycleAuthority != nil {
				name, host, command.closeIncarnation = row.Name, peer.Label, peer.LifecycleAuthority.StoreIncarnation
				break
			}
		}
	}
	for {
		result := terminalclient.Run(ctx, client, raw, input, output)
		if result.NotificationErr != nil {
			fmt.Fprintln(stderr, "notifications unavailable")
		}
		if result.RestoreErr == nil && errors.Is(result.Err, terminalclient.ErrCloseRequested) {
			fmt.Fprintf(stderr, "close %s on %s? stops current terminal work. unfinished work may be lost. on affected codex builds another program may stop. type y to close: ", displaytext.SingleLine(name), displaytext.SingleLine(host))
			answer, err := bufio.NewReader(io.LimitReader(input, 32)).ReadString('\n')
			if err != nil {
				return 0
			}
			if strings.TrimSpace(answer) == "y" {
				return lifecycleCLIclose(ctx, client, command, input, output, stderr)
			}
			continue
		}
		if err := errors.Join(result.Err, result.RestoreErr); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
}

func lifecycleCLIclose(ctx context.Context, client *fleetclient.Client, command command, stdin io.Reader, stdout, stderr io.Writer) int {
	target := *command.live
	reply := func(receipt fleetclient.CloseReceipt, key api.OperationKey, err error) int {
		op := ""
		if key.Valid() {
			op = key.String()
		}
		return lifecycleCLIreply(command, stdout, stderr, err == nil && receipt.Complete(), receipt.Result(), op, err)
	}
	if !command.json {
		fmt.Fprintln(stderr, "checking close")
	}
	request, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
	defer cancel()
	if key, ok := api.ParseOperationKey(command.request.ID); ok {
		r, err := client.ObserveLifecycleClose(request, fleetclient.CloseSelection{Target: target, Key: key, RecoverPlan: true})
		return reply(r, key, err)
	}
	incarnation := command.closeIncarnation
	if incarnation == "" {
		caps, err := client.LifecycleCapabilities(request, target.Address.Host)
		if err != nil {
			return reply(fleetclient.CloseReceipt{}, api.OperationKey{}, err)
		}
		if caps.Enrollment != target.Address.Enrollment {
			return reply(fleetclient.CloseReceipt{}, api.OperationKey{}, errors.New("host enrollment changed · select the session again"))
		}
		incarnation = caps.StoreIncarnation
	}
	key := api.OperationKey{Incarnation: incarnation, ID: api.NewUUID()}
	var runAs api.CloseAuthority
	if command.request.Interactive {
		runAs = api.CloseSelectedLogin
	}
	mode := "terminal"
	if _, managed := target.Binding.(api.ManagedBinding); managed {
		mode = "managed"
	} else if !command.request.TerminalOnly {
		mode = "interrupt"
	}
	selection := fleetclient.CloseSelection{Target: target, Key: key}
	r, err := client.LifecycleClose(request, selection, mode, runAs)
	cancel()
	plan := r.Result().Plan
	if err != nil || plan == nil || r.Result().Historical || command.json {
		return reply(r, key, err)
	}
	for _, member := range plan.Members {
		host := member.Target.Address.Host
		for _, machine := range command.machines {
			if machine.Handle == host {
				host = machine.Label
				break
			}
		}
		name := displaytext.SingleLine(member.Name)
		if name == "" {
			name = string(member.Target.Address.Instance)
		}
		fmt.Fprintf(stderr, "  %s on %s\n", name, displaytext.SingleLine(host))
	}
	if terminalFile(stdin) == nil || terminalFile(stdout) == nil {
		return reply(r, key, err)
	}
	reader, err := cancelreader.NewReader(stdin)
	if err != nil {
		return reply(r, key, err)
	}
	fmt.Fprintf(stderr, "close all %d sessions? unfinished work may be lost. affected codex builds can stop another program. type yes to confirm: ", len(plan.Members))
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { reader.Cancel(); close(done) })
	answer, err := bufio.NewReader(io.LimitReader(reader, 32)).ReadString('\n')
	if !stop() {
		<-done
	}
	_ = reader.Close()
	if ctx.Err() != nil || err != nil || strings.TrimSpace(answer) != "yes" {
		return reply(r, key, errors.New("cancelled"))
	}
	key.ID = api.NewUUID()
	fmt.Fprintf(stderr, "closing branch · check with --id %s --observe\n", key.String())
	confirmed, cancelConfirm := context.WithTimeout(ctx, fleetclient.Timeout)
	defer cancelConfirm()
	selection.Key, selection.Plan = key, plan
	r, err = client.LifecycleClose(confirmed, selection, mode, runAs)
	return reply(r, key, err)
}

func lifecycleCLIreply(command command, stdout, stderr io.Writer, ok bool, value any, op string, failure error) int {
	status := 1
	if ok {
		status = 0
	}
	message, reference := "", ""
	if failure != nil {
		message = failure.Error()
	}
	if launch, valid := value.(api.LifecycleLaunchReceipt); valid {
		if failure == nil {
			message = launch.Reason
		}
		if launch.Target != nil {
			reference, _ = api.EncodeLifecycleReference(*launch.Target)
		}
	}
	if close, valid := value.(api.LifecycleCloseResult); valid && failure == nil {
		message = string(close.Phase)
		if close.Historical {
			message = "historical close · " + message
		}
		reason := close.Reason
		if close.Effect != nil {
			reason = cmp.Or(close.Effect.Reason, reason)
		}
		if close.Effect != nil && close.Effect.Terminal == "outer_closed" {
			message = "terminal closed · conversation exit unconfirmed"
		} else if reason != "" {
			message += " · " + strings.ReplaceAll(reason, "_", " ")
		}
		if close.ParentCleanup == "pending" {
			message += " · parent cleanup pending"
		}
	}
	if command.json {
		body, err := api.EncodeJSON(struct {
			OK        bool   `json:"ok"`
			Operation string `json:"operation,omitempty"`
			Ref       string `json:"ref,omitempty"`
			Result    any    `json:"result,omitempty"`
			Message   string `json:"message,omitempty"`
		}{ok, op, reference, value, message})
		if err != nil {
			return 1
		}
		if _, err := fmt.Fprintln(stdout, string(body)); err != nil {
			return 1
		}
	} else if ok && reference != "" {
		fmt.Fprintln(stdout, reference)
	} else if ok {
		fmt.Fprintln(stdout, message)
	} else {
		fmt.Fprintln(stderr, message, op)
	}
	return status
}
