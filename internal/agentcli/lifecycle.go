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
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionui"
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
	hosts := make(map[string]string)
	for _, machine := range client.Machines() {
		hosts[machine.Handle] = machine.Label
	}
	if selected.OK {
		peer := selected.Value.(fleetclient.Peer)
		for _, row := range peer.Sessions {
			if slices.Contains(row.LiveTargets, *command.live) && peer.LifecycleAuthority != nil {
				name, host, command.closeIncarnation = row.Name, peer.Label, peer.LifecycleAuthority.StoreIncarnation
				break
			}
		}
	}
	hosts[command.live.Address.Host] = host
	var prior *terminalclient.ReviewInput
	for {
		result := terminalclient.RunAfterReview(ctx, client, raw, input, output, prior)
		prior = result.ReviewInput
		if result.NotificationErr != nil {
			fmt.Fprintln(stderr, "notifications unavailable")
		}
		if result.RestoreErr == nil && errors.Is(result.Err, terminalclient.ErrCloseRequested) {
			key := api.OperationKey{Incarnation: command.closeIncarnation, ID: api.NewUUID()}
			if !key.Valid() {
				fmt.Fprintln(stderr, "close preview unavailable · session changed")
				continue
			}
			review := sessionui.ReviewTerminalClose(ctx, client, *command.live, key, name, hosts, input, output, result.ReviewInput)
			if review.RestoreErr != nil {
				fmt.Fprintln(stderr, "terminal restoration failed")
			}
			if !review.Effect.Valid() {
				if review.RestoreErr != nil {
					return 1
				}
				if review.Err != nil && ctx.Err() == nil {
					fmt.Fprintln(stderr, review.Err)
				}
				if ctx.Err() != nil {
					return 1
				}
				continue
			}
			if review.Err == nil && (review.Receipt.Phase == api.CloseClosing || review.Receipt.ParentCleanup == "pending") {
				watch, done := context.WithTimeout(ctx, fleetclient.Timeout)
				poll := time.NewTicker(500 * time.Millisecond)
				for review.Err == nil && (review.Receipt.Phase == api.CloseClosing || review.Receipt.ParentCleanup == "pending") {
					select {
					case <-watch.Done():
						review.Err = watch.Err()
					case <-poll.C:
						r, err := client.ObserveLifecycleClose(watch, command.live.Address, review.Effect)
						if err == nil {
							review.Receipt = r
						}
						review.Err = err
					}
				}
				poll.Stop()
				done()
			}
			proved := sessionui.ProvedCloseReview(review)
			if proved {
				fmt.Fprintln(stderr, "closed "+displaytext.SingleLine(name))
				if review.Receipt.ParentCleanup == "" {
					if review.RestoreErr != nil {
						return 1
					}
					return 0
				}
			}
			if review.Err != nil {
				fmt.Fprintln(stderr, review.Err)
			}
			for _, item := range sessionui.CloseReviewProgress(review, hosts) {
				fmt.Fprintln(stderr, item)
			}
			if failure, ok := errors.AsType[*fleetclient.Failure](review.Err); ok && failure.Dispatch == "not_sent" && review.RestoreErr == nil {
				continue
			}
			if review.Err == nil && review.RestoreErr == nil && (review.Receipt.Phase == api.CloseRefused || review.CloseNotSent()) {
				if review.Receipt.Reason != "" {
					fmt.Fprintln(stderr, "close refused · "+strings.ReplaceAll(review.Receipt.Reason, "_", " "))
				}
				continue
			}
			reference, _ := api.EncodeLifecycleReference(*command.live)
			message := "close unconfirmed"
			if proved {
				message = "parent link cleanup pending"
			}
			fmt.Fprintf(stderr, "%s · skid close %s --id %s --observe\n", message, reference, review.Effect)
			return 1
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
	reply := func(r api.LifecycleCloseResult, key api.OperationKey, err error) int {
		op := ""
		if key.Valid() {
			op = key.String()
		}
		_, managed := target.Binding.(api.ManagedBinding)
		proved := fleetclient.ProvedClose(r.Effect, managed)
		if a := r.Attempt; a != nil {
			proved = a.Root == target.Address && a.ID == key.ID && a.Plan.Incarnation == key.Incarnation &&
				len(r.Members) > 0 && slices.ContainsFunc(r.Members, func(m api.MemberReceipt) bool {
				return m.Participant.Instance == target.Address.Instance && m.Participant.Incarnation == key.Incarnation && fleetclient.ProvedClose(m.Effect, managed)
			}) && !slices.ContainsFunc(r.Members, func(m api.MemberReceipt) bool {
				return m.Historical || m.Participant.Attempt != *a || m.Phase != api.MemberClosed || !fleetclient.ProvedClose(m.Effect, false)
			})
		}
		if err == nil && r.Phase == api.CloseClosed && !r.Historical && !proved {
			err = errors.New("close unconfirmed · receipt lacks exact exit proof")
		}
		return lifecycleCLIreply(command, stdout, stderr, r.Phase == api.CloseClosed && proved && r.ParentCleanup == "" && !r.Historical, r, op, err)
	}
	if !command.json {
		fmt.Fprintln(stderr, "checking close")
	}
	request, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
	defer cancel()
	if key, ok := api.ParseOperationKey(command.request.ID); ok {
		r, err := client.ObserveLifecycleClose(request, target.Address, key)
		return reply(r, key, err)
	}
	incarnation := command.closeIncarnation
	if incarnation == "" {
		caps, err := client.LifecycleCapabilities(request, target.Address.Host)
		if err != nil {
			return reply(api.LifecycleCloseResult{}, api.OperationKey{}, err)
		}
		if caps.Enrollment != target.Address.Enrollment {
			return reply(api.LifecycleCloseResult{}, api.OperationKey{}, errors.New("host enrollment changed · select the session again"))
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
	r, err = client.LifecycleClose(confirmed, target.Address, key, api.CloseCommand{Kind: "confirm", Plan: plan.ID, Digest: plan.Digest, RunAs: runAs})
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
