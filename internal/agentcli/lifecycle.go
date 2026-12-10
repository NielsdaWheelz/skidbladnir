package agentcli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionui"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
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

func lifecycleCLIclose(ctx context.Context, client *fleetclient.Client, command command, stdout, stderr io.Writer) int {
	target := *command.live
	reply := func(receipt fleetclient.CloseReceipt, key api.OperationKey, err error) int {
		op := ""
		if key.Valid() {
			op = key.String()
		}
		return lifecycleCLIreply(command, stdout, stderr, err == nil && receipt.Complete(), receipt, op, err)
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
		caps, err := client.HostIdentity(request, target.Address.Host)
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
		if command.request.TerminalOnly {
			return reply(fleetclient.CloseReceipt{}, api.OperationKey{}, errors.New("select an actual terminal for --terminal-only"))
		}
		mode = "managed"
	}
	selection := fleetclient.CloseSelection{Target: target, Key: key, Group: command.closeGroup}
	r, err := client.LifecycleClose(request, selection, mode, runAs)
	if err == nil && !r.Result().Historical && r.Result().Phase == api.CloseNeedsConfirmation {
		err = errors.New("this conversation has descendants · use skid close group explicitly")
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
	if receipt, valid := value.(fleetclient.CloseReceipt); valid {
		close := receipt.Result()
		value = close
		if failure == nil {
			message = string(close.Phase)
			if close.Historical {
				message = "historical close · " + message
			}
			reason := close.Reason
			if close.Effect != nil {
				reason = cmp.Or(close.Effect.Reason, reason)
			}
			if slices.ContainsFunc(receipt.TerminalOnly(), func(t api.LiveTarget) bool { return t.Address == close.Root }) {
				message = "terminal closed · conversation exit unconfirmed"
			} else if reason != "" {
				message += " · " + strings.ReplaceAll(reason, "_", " ")
			}
			if close.ParentCleanup == "pending" {
				message += " · parent cleanup pending"
			}
			if omitted := close.Plan.OmittedCount(); omitted != 0 {
				message += fmt.Sprintf(" · %d unresolved family links left alone", omitted)
			}
		}
	} else if close, valid := value.(api.LifecycleCloseResult); valid && failure == nil {
		message = string(close.Phase)
		if close.Reason != "" {
			message += " · " + strings.ReplaceAll(close.Reason, "_", " ")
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

func enterView(ctx context.Context, client *fleetclient.Client, command command, input, output *os.File, stderr io.Writer) int {
	prior := new(terminalclient.ReviewInput)
	var origin api.LiveTarget
	for target := *command.live; ; {
		if raw, ok := fleetclient.RawTerminalForLive(target); ok {
			fmt.Fprintln(stderr, "connecting to terminal · ctrl+] d detach")
			var result terminalclient.Result
			if origin.Valid() {
				result = terminalclient.RunOpening(ctx, client, raw, input, output, prior)
			} else {
				result = terminalclient.Run(ctx, client, raw, input, output)
			}
			if result.NotificationErr != nil {
				fmt.Fprintln(stderr, "notifications unavailable")
			}
			if origin.Valid() && result.RestoreErr == nil && errors.Is(result.Err, terminalclient.ErrOpeningRevoked) {
				fmt.Fprintln(stderr, "session created · open it from sessions")
				target, origin = origin, api.LiveTarget{}
				continue
			}
			if err := errors.Join(result.Err, result.RestoreErr); err != nil {
				fmt.Fprintln(stderr, err)
				return 1
			}
			return 0
		}
		if _, ok := target.Binding.(api.ManagedBinding); !ok {
			fmt.Fprintln(stderr, "select the exact pane from the browser")
			return 1
		}
		row := fleetclient.ObservedLifecycleLaunch(target, "", "", "").Session
		next, err := sessionui.RunManaged(ctx, client, row, prior, origin.Valid(), input, output)
		switch {
		case err == nil:
			if !next.Valid() {
				return 0
			}
			target, origin = next, target
		case origin.Valid() && err == terminalclient.ErrOpeningRevoked:
			fmt.Fprintln(stderr, "session created · open it from sessions")
			target, origin = origin, api.LiveTarget{}
		default:
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
}
