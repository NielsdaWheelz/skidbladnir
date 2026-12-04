package agentcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (cmd command) worktreeRemovalOptions(operands []string, values optionValues) error {
	request := cmd.request
	invalid := errors.New("worktree-remove requires --machine-id, --id, and one of --stdin or --observe")
	if len(operands) != 0 || request.MachineID.String() == "" || !api.ValidUUID(request.ID) ||
		cmd.stdin == request.Observe || request.WaitTimeout != 0 && !request.Observe {
		return invalid
	}
	for name := range values {
		switch name {
		case "--config", "--json", "--machine-id", "--id", "--stdin", "--observe", "--timeout":
		default:
			return invalid
		}
	}
	return nil
}

func (cmd *command) worktreeRemoval(ctx context.Context, client *fleetclient.Client) fleetclient.Result {
	request := cmd.request
	host, action := request.MachineID.String(), request.ID
	var result fleetclient.Result
	if request.Observe {
		timeout := request.WaitTimeout
		if timeout == 0 {
			timeout = fleetclient.Timeout
		}
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		result = client.WorktreeRemoval(ctx, host, action)
		if request.WaitTimeout != 0 && pendingRemoval(result) {
			ticks := time.NewTicker(500 * time.Millisecond)
			defer ticks.Stop()
		wait:
			for pendingRemoval(result) {
				select {
				case <-ctx.Done():
					break wait
				case <-ticks.C:
					if next := client.WorktreeRemoval(ctx, host, action); next.OK {
						result = next
					}
				}
			}
		}
	} else {
		var selection api.AgentWorktreeRemoval
		if strictjson.Decode([]byte(request.Text), &selection) != nil || !selection.Confirm ||
			selection.Profile == "" || !api.ValidSHA256(selection.Account) || selection.CWD == "" ||
			selection.Root == "" || selection.Head == "" || selection.Registration == "" ||
			selection.ConfirmHoldersOf != "" && (!api.ValidUUID(selection.ConfirmHoldersOf) || selection.ConfirmHoldersOf == action) {
			return fleetclient.Failed("invalid_input", "not_sent")
		}
		cmd.worktreeRemovalRoot = selection.Root
		put, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
		result = client.RemoveWorktree(put, host, action, selection)
		cancel()
		if result.Error != nil && result.Error.Dispatch == "unknown" {
			read, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
			defer cancel()
			if observed := client.WorktreeRemoval(read, host, action); observed.OK {
				return observed
			}
		}
	}
	return result
}

func pendingRemoval(result fleetclient.Result) bool {
	if result.Error != nil {
		return result.Error.Code == "WorktreeRemovalNotFound"
	}
	receipt, ok := result.Value.(api.AgentWorktreeRemovalReceipt)
	return ok && receipt.State == "unknown"
}

func (cmd command) showRemovalReceipt(w io.Writer, receipt api.AgentWorktreeRemovalReceipt) {
	fmt.Fprintf(w, "%s · action %s\n", receipt.State, receipt.ActionID)
	if cmd.worktreeRemovalRoot != "" {
		fmt.Fprintln(w, "checkout:", displaytext.SingleLine(cmd.worktreeRemovalRoot))
	}
	if receipt.Reason != "" {
		fmt.Fprintln(w, displaytext.SingleLine(receipt.Reason))
	}
	for _, holder := range receipt.Holders {
		ref := fleetclient.Reference{
			Machine: cmd.request.MachineID.String(), TmuxID: holder.TmuxID,
			IdentityToken: holder.IdentityToken, PaneID: holder.PaneID,
		}
		fmt.Fprintf(w, "holder: session %s · pane %s\n", holder.TmuxID, holder.PaneID)
		fmt.Fprintf(w, "inspect holder with: skid info --ref %s\n", ref.Encode())
	}
	if len(receipt.Holders) > 0 {
		fmt.Fprintln(w, "removal may disrupt these sessions. their saved history is kept.")
		fmt.Fprintf(w, "to confirm, use a new action id and the original selection with confirmHoldersOf set to %s\n", receipt.ActionID)
	}
	if receipt.State == "unknown" {
		cmd.showRemovalObservation(w)
	}
}

func (cmd command) showRemovalObservation(w io.Writer) {
	fmt.Fprintf(w, "observe with: skid worktree-remove --machine-id %s --id %s --observe\n",
		cmd.request.MachineID.String(), cmd.request.ID)
}
