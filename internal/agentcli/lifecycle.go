package agentcli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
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

func lifecycleCLIclose(ctx context.Context, client *fleetclient.Client, command command, stdin io.Reader, stdout, stderr io.Writer) int {
	target := *command.live
	if !command.json {
		fmt.Fprintln(stderr, "checking close")
	}
	ctx, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
	defer cancel()
	if command.request.Observe {
		key, _ := api.ParseOperationKey(command.request.ID)
		receipt, err := client.ObserveLifecycleClose(ctx, target.Address, key)
		return lifecycleCLIreply(command, stdout, stderr, receipt.Phase == "closed" && receipt.ParentCleanup == "", receipt, key.String(), err)
	}
	caps, err := client.LifecycleCapabilities(ctx, target.Address.Host)
	if err != nil {
		return lifecycleCLIreply(command, stdout, stderr, false, nil, "", err)
	}
	if caps.Enrollment != target.Address.Enrollment {
		return lifecycleCLIreply(command, stdout, stderr, false, nil, "", fmt.Errorf("host enrollment changed · select the session again"))
	}
	key := api.OperationKey{Incarnation: caps.StoreIncarnation, ID: api.NewUUID()}
	mode := "terminal"
	if _, managed := target.Binding.(api.ManagedBinding); managed {
		mode = "managed"
	} else if !command.request.TerminalOnly {
		mode = "interrupt"
	}
	receipt, err := client.LifecycleClose(ctx, target.Address, key, api.CloseCommand{Kind: "leaf", Target: &target, Mode: mode})
	if err == nil && receipt.Plan != nil && !command.json && terminalFile(stdin) != nil {
		fmt.Fprintf(stderr, "close all %d sessions? type yes to confirm: ", len(receipt.Plan.Members))
		answer, readErr := bufio.NewReader(io.LimitReader(stdin, 32)).ReadString('\n')
		if readErr != nil || strings.TrimSpace(answer) != "yes" {
			fmt.Fprintln(stderr, "cancelled")
			return 1
		}
		plan := *receipt.Plan
		key.ID = api.NewUUID()
		receipt, err = client.LifecycleClose(ctx, target.Address, key, api.CloseCommand{Kind: "confirm", Plan: plan.ID, Digest: plan.Digest})
		if err == nil && receipt.Attempt != nil {
			receipt, err = client.RunLifecyclePlan(ctx, *receipt.Attempt, plan)
		}
	}
	return lifecycleCLIreply(command, stdout, stderr, receipt.Phase == "closed" && receipt.ParentCleanup == "", receipt, key.String(), err)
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
		message = close.Phase
		if close.Effect != nil && close.Effect.Reason == "native_drain_unverified" {
			message = "provider retirement unverified"
		} else if close.Effect != nil && close.Effect.Reason != "" {
			message += " · " + strings.ReplaceAll(close.Effect.Reason, "_", " ")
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
