package agentcli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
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

func lifecycleCLIclose(ctx context.Context, client *fleetclient.Client, command command, stdin io.Reader, stdout, stderr io.Writer) int {
	target := *command.live
	reply := func(r api.LifecycleCloseResult, key api.OperationKey, err error) int {
		op := ""
		if key.Valid() {
			op = key.String()
		}
		return lifecycleCLIreply(command, stdout, stderr, r.Phase == "closed" && r.ParentCleanup == "", r, op, err)
	}
	if !command.json {
		fmt.Fprintln(stderr, "checking close")
	}
	request, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
	defer cancel()
	if key, ok := api.ParseOperationKey(command.request.ID); ok {
		r, err := client.ObserveLifecycleClose(request, target.Address, key)
		if err != nil || command.request.Observe {
			return reply(r, key, err)
		}
		a := r.Attempt
		if a == nil || a.ID != key.ID || a.Plan.Incarnation != key.Incarnation {
			return reply(r, key, errors.New("no confirmed branch for this operation"))
		}
		if a.Root != target.Address {
			return reply(r, key, errors.New("this operation belongs to another session"))
		}
		if r.Phase == "closing" || r.Phase == "unresolved" || r.ParentCleanup == "pending" {
			r, err = client.RunLifecyclePlan(request, *a)
		}
		return reply(r, key, err)
	}
	caps, err := client.LifecycleCapabilities(request, target.Address.Host)
	if err != nil {
		return reply(api.LifecycleCloseResult{}, api.OperationKey{}, err)
	}
	if caps.Enrollment != target.Address.Enrollment {
		return reply(api.LifecycleCloseResult{}, api.OperationKey{}, errors.New("host enrollment changed · select the session again"))
	}
	key := api.OperationKey{Incarnation: caps.StoreIncarnation, ID: api.NewUUID()}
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
	r, err := client.LifecycleClose(request, target.Address, key, api.CloseCommand{Kind: "leaf", Target: &target, Mode: mode, RunAs: runAs})
	cancel()
	if err != nil || r.Plan == nil || command.json {
		return reply(r, key, err)
	}
	plan := *r.Plan
	if len(plan.Members) < 2 || plan.ID != key.ID || plan.Members[0].Target != target || plan.RunAs != runAs {
		return reply(r, key, errors.New("close plan changed · review again"))
	}
	for _, member := range plan.Members {
		host := member.Target.Address.Host
		for _, machine := range command.machines {
			if machine.Handle == host {
				host = machine.Label
				break
			}
		}
		action := "close terminal"
		switch member.Mode {
		case "interrupt":
			action = "interrupt and close terminal"
		case "managed":
			action = "retire writer"
		}
		name := displaytext.SingleLine(member.Name)
		if name == "" {
			name = string(member.Target.Address.Instance)
		}
		fmt.Fprintf(stderr, "  %s on %s · %s\n", name, displaytext.SingleLine(host), action)
	}
	if terminalFile(stdin) == nil || terminalFile(stdout) == nil {
		return reply(r, key, err)
	}
	reader, err := cancelreader.NewReader(stdin)
	if err != nil {
		return reply(r, key, err)
	}
	fmt.Fprintf(stderr, "close all %d sessions? type yes to confirm: ", len(plan.Members))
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
	fmt.Fprintf(stderr, "closing branch · continue with --id %s\n", key.String())
	confirmed, cancelConfirm := context.WithTimeout(ctx, fleetclient.Timeout)
	defer cancelConfirm()
	r, err = client.LifecycleClose(confirmed, target.Address, key, api.CloseCommand{Kind: "confirm", Plan: plan.ID, Digest: plan.Digest, RunAs: runAs})
	if err == nil {
		a := r.Attempt
		if a == nil || a.Root != target.Address || a.Plan != (api.OperationKey{Incarnation: key.Incarnation, ID: plan.ID}) || a.ID != key.ID || a.Digest != plan.Digest {
			return reply(r, key, errors.New("close plan changed · review again"))
		}
		r, err = client.RunLifecyclePlan(confirmed, *a)
	}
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
		message = close.Phase
		if close.Reason != "" {
			message += " · " + strings.ReplaceAll(close.Reason, "_", " ")
		}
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
