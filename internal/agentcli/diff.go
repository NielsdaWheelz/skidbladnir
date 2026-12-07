package agentcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func runDiff(ctx context.Context, client *fleetclient.Client, command command, stdout, stderr io.Writer, report func(fleetclient.Result) int) int {
	ref, failure := client.ResolveTerminal(ctx, command.request)
	if failure != nil {
		return report(fleetclient.Result{Error: failure})
	}
	fail := func(err error) int {
		var failure *fleetclient.Failure
		if errors.As(err, &failure) {
			return report(fleetclient.Result{Error: failure})
		}
		return report(fleetclient.Failed("protocol_error", "not_sent"))
	}
	pane := api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID}
	req := api.ReviewPageRequest{
		Kind: "conversation", Target: pane, Latest: true,
		Conversation: command.request.Conversation, Epoch: command.request.Epoch,
	}
	var head api.ReviewPage
	if err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/review-pages", req, &head); err != nil {
		return fail(err)
	}
	if head.Session != ref.SessionRef() || head.Conversation == nil || !api.ValidUUID(head.Epoch) ||
		req.Epoch != "" && head.Epoch != req.Epoch || req.Conversation != nil && *head.Conversation != *req.Conversation {
		return report(fleetclient.Failed("ReviewStale", "not_sent"))
	}
	req.Conversation, req.Epoch, req.Cursor = head.Conversation, head.Epoch, command.diffCursor
	if command.diffEdits {
		req.Kind, req.WorkID, req.Turn = "edits", command.request.WorkID, command.diffTurn
		req.Latest = req.Cursor == ""
	} else {
		req.Kind, req.WorkspaceCWD, req.Latest = "workspace-diff", head.WorkspaceCWD, false
	}
	if !slices.Contains(head.Capabilities, req.Kind) {
		return report(fleetclient.Failed("ReviewDiffUnavailable", "not_sent"))
	}
	seen := map[string]bool{}
	gaps := map[string]bool{}
	printed, partial := false, false
	for {
		if seen[req.Cursor] {
			return report(fleetclient.Failed("protocol_error", "not_sent"))
		}
		seen[req.Cursor] = true
		page, err := client.ReviewDiff(ctx, ref, req)
		if err != nil {
			return fail(err)
		}
		if command.json {
			return report(fleetclient.Result{OK: true, Value: page})
		}
		for _, block := range page.Blocks {
			for i, line := range strings.Split(block.VisibleText, "\n") {
				if i > 0 {
					if _, err := io.WriteString(stdout, "\n"); err != nil {
						return 1
					}
				}
				if _, err := io.WriteString(stdout, displaytext.SingleLine(line)); err != nil {
					return 1
				}
			}
			// Checkout pages can split a single patch mid-line.
			if command.diffEdits || page.NewerCursor == "" {
				if _, err := io.WriteString(stdout, "\n"); err != nil {
					return 1
				}
			}
			printed = true
		}
		for _, gap := range page.Gaps {
			if !gaps[gap] {
				fmt.Fprintf(stderr, "omitted · %s\n", displaytext.SingleLine(gap))
				gaps[gap] = true
			}
		}
		partial = partial || page.OmittedBefore
		next := page.NewerCursor
		if command.diffEdits {
			next = page.OlderCursor
		} else {
			partial = partial || page.ClippedAfter
		}
		if next == "" {
			break
		}
		req.Cursor, req.Latest = next, false
	}
	if partial {
		fmt.Fprintln(stderr, "diff output incomplete")
	} else if !printed {
		if command.diffEdits {
			fmt.Fprintln(stderr, "no retained edits in this scope")
		} else {
			fmt.Fprintln(stderr, "no checkout changes")
		}
	}
	return 0
}
