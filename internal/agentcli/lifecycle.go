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

// A created direct visit may take the tty only until its first paint. Keep
// the exact preceding selection so a revoked opening can return to it.
type directVisit struct {
	target api.LiveTarget
	origin api.LiveTarget
}

func enterNative(ctx context.Context, client *fleetclient.Client, command command, raw fleetclient.RawTerminalTarget, origin api.LiveTarget, prior *terminalclient.ReviewInput, input, output *os.File, stderr io.Writer) (directVisit, int) {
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
	for {
		run := terminalclient.RunAfterReview
		if origin.Valid() {
			run = terminalclient.RunOpening
		}
		result := run(ctx, client, raw, input, output, prior)
		prior = result.ReviewInput
		if result.NotificationErr != nil {
			fmt.Fprintln(stderr, "notifications unavailable")
		}
		if origin.Valid() && result.RestoreErr == nil && errors.Is(result.Err, terminalclient.ErrOpeningRevoked) {
			fmt.Fprintln(stderr, "session created · open it from sessions")
			return directVisit{target: origin}, 0
		}
		origin = api.LiveTarget{}
		if draft, requested := errors.AsType[terminalclient.DraftRequested](result.Err); requested && result.RestoreErr == nil {
			var peer fleetclient.Peer
			if selected.OK {
				peer = selected.Value.(fleetclient.Peer)
			}
			next, err := sessionui.RunNativeLaunch(ctx, client, *command.live, draft.Clone, peer, prior, input, output)
			if err != nil {
				fmt.Fprintln(stderr, err)
				return directVisit{}, 1
			}
			if next.Valid() {
				return directVisit{target: next, origin: *command.live}, 0
			}
			continue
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
					return directVisit{}, 1
				}
				if review.Err != nil && ctx.Err() == nil {
					fmt.Fprintln(stderr, review.Err)
				}
				if ctx.Err() != nil {
					return directVisit{}, 1
				}
				continue
			}
			submissionFailure, refused := errors.AsType[*fleetclient.Failure](review.Err)
			if review.Err == nil && review.RestoreErr == nil && review.Receipt.Closing() {
				fmt.Fprintln(output, "waiting for close proof · ctrl-c stops watching")
				selection := fleetclient.CloseSelection{Target: *command.live, Key: review.Effect, Plan: review.Plan}
				poll := time.NewTicker(500 * time.Millisecond)
				for review.Err == nil && review.Receipt.Closing() {
					select {
					case <-ctx.Done():
						review.Err = ctx.Err()
					case <-poll.C:
						r, err := client.ObserveLifecycleClose(ctx, selection)
						if err == nil {
							review.Receipt = r
						} else if ctx.Err() != nil || !fleetclient.RetryCloseObservation(err) {
							review.Err = err
						}
					}
				}
				poll.Stop()
			}
			if review.Receipt.Result().Historical {
				fmt.Fprintln(output, "historical close · current session unchanged")
				return directVisit{}, 1
			}
			proved := review.Receipt.Closed()
			if proved {
				fmt.Fprintln(output, "closed "+displaytext.SingleLine(name))
				if review.Receipt.Result().ParentCleanup == "" {
					if review.RestoreErr != nil {
						return directVisit{}, 1
					}
					return directVisit{}, 0
				}
			}
			if review.Err != nil {
				fmt.Fprintln(stderr, review.Err)
			}
			for _, item := range sessionui.CloseReviewProgress(review, hosts) {
				fmt.Fprintln(output, item)
			}
			if refused && submissionFailure.Dispatch == "not_sent" && review.RestoreErr == nil {
				continue
			}
			if review.Err == nil && review.RestoreErr == nil && review.Receipt.NotSent() {
				if review.Receipt.Result().Reason != "" {
					fmt.Fprintln(stderr, "close refused · "+strings.ReplaceAll(review.Receipt.Result().Reason, "_", " "))
				}
				continue
			}
			reference, _ := api.EncodeLifecycleReference(*command.live)
			message := "close unconfirmed"
			if proved {
				message = "parent link cleanup pending"
			}
			fmt.Fprintf(output, "%s · skid close %s --id %s --observe\n", message, reference, review.Effect)
			return directVisit{}, 1
		}
		if err := errors.Join(result.Err, result.RestoreErr); err != nil {
			fmt.Fprintln(stderr, err)
			return directVisit{}, 1
		}
		return directVisit{}, 0
	}
}

func lifecycleCLIclose(ctx context.Context, client *fleetclient.Client, command command, stdin io.Reader, stdout, stderr io.Writer) int {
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
	origin := api.LiveTarget{}
	for {
		var next directVisit
		if raw, ok := fleetclient.RawTerminalForLive(*command.live); ok {
			fmt.Fprintln(stderr, "connecting to terminal · ctrl+] n new · ctrl+] c another like this · ctrl+] d leaves")
			var status int
			next, status = enterNative(ctx, client, command, raw, origin, prior, input, output, stderr)
			if status != 0 {
				return status
			}
		} else if _, ok := command.live.Binding.(api.ManagedBinding); ok {
			row := fleetclient.ObservedLifecycleLaunch(*command.live, "", "", "").Session
			target, err := sessionui.RunManaged(ctx, client, row, prior, origin.Valid(), input, output)
			switch {
			case err == nil:
				next = directVisit{target: target, origin: *command.live}
			case origin.Valid() && err == terminalclient.ErrOpeningRevoked:
				fmt.Fprintln(stderr, "session created · open it from sessions")
				next = directVisit{target: origin}
			default:
				fmt.Fprintln(stderr, err)
				return 1
			}
		} else {
			fmt.Fprintln(stderr, "select the exact pane from the browser")
			return 1
		}
		if !next.target.Valid() {
			return 0
		}
		command.live, origin = &next.target, next.origin
	}
}
