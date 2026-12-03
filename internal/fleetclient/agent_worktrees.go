package fleetclient

import (
	"context"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (client *Client) RemoveWorktree(ctx context.Context, machine, id string, input api.AgentWorktreeRemoval) Result {
	return client.worktreeRemoval(ctx, machine, id, http.MethodPut, input)
}

func (client *Client) WorktreeRemoval(ctx context.Context, machine, id string) Result {
	return client.worktreeRemoval(ctx, machine, id, http.MethodGet, nil)
}

func (client *Client) worktreeRemoval(ctx context.Context, machine, id, method string, in any) Result {
	if !api.ValidUUID(id) {
		return Failed("invalid_request", "not_sent")
	}
	var receipt api.AgentWorktreeRemovalReceipt
	err := client.Review(ctx, machine, method, api.AgentWorktreeRemovalsPath+id, in, &receipt)
	if err == nil {
		valid := receipt.ActionID == id
		switch receipt.State {
		case "applied", "observed", "unknown":
			valid = valid && receipt.Reason == "" && len(receipt.Holders) == 0
		case "retained":
			valid = valid && receipt.Reason == "checkout_retained" && len(receipt.Holders) == 0
		case "refused":
			valid = valid && receipt.Reason != ""
			if receipt.Reason == "checkout_in_use" && len(receipt.Holders) == 0 {
				valid = false
			}
			seen := make(map[api.Target]bool)
			for _, holder := range receipt.Holders {
				ref := Reference{Machine: machine, TmuxID: holder.TmuxID, PaneID: holder.PaneID, IdentityToken: holder.IdentityToken}
				valid = valid && (receipt.Reason == "checkout_in_use" || receipt.Reason == "holders_changed") && ref.valid() && !seen[holder]
				seen[holder] = true
			}
		default:
			valid = false
		}
		if valid {
			return success(receipt)
		}
		err = Failed("invalid_response", "unknown").Error
	}
	failure := reviewFailure(err)
	failure.Error.ActionID = id
	return failure
}

// Worktrees reads the selected account's registered skid checkouts. Each response
// pins its account and physical source directory, including after pagination.
func (client *Client) Worktrees(ctx context.Context, machine string, input api.AgentWorktreesRequest) Result {
	var pool api.AgentWorktreePage
	for {
		var page api.AgentWorktreePage
		if err := client.Review(ctx, machine, http.MethodPost, api.AgentWorktreesPath, input, &page); err != nil {
			return reviewFailure(err)
		}
		if page.Account != input.Account || page.CWD == "" || page.Worktrees == nil ||
			input.InspectBaseRef != nil && (page.Project == nil || page.Project.Root != page.CWD || page.Next != "") ||
			pool.CWD != "" && page.CWD != pool.CWD {
			return Failed("invalid_response", "not_sent")
		}
		if pool.Worktrees == nil {
			pool = api.AgentWorktreePage{Account: page.Account, CWD: page.CWD, Project: page.Project, Worktrees: []api.AgentWorktree{}}
		}
		last := input.After
		for _, row := range page.Worktrees {
			if row.Root <= last || row.Owner != nil && (row.Owner.Conversation.Account != input.Account || row.Owner.Conversation.Provider != "Codex" && row.Owner.Conversation.Provider != "Claude") {
				return Failed("invalid_response", "not_sent")
			}
			last = row.Root
		}
		pool.Worktrees = append(pool.Worktrees, page.Worktrees...)
		if page.Next == "" {
			return success(pool)
		}
		if last <= input.After || page.Next != last {
			return Failed("invalid_response", "not_sent")
		}
		input.After = last
	}
}

// SessionWorktreePool reports the authority of the original browse request.
type SessionWorktreePool struct {
	api.AgentWorktreePage
	Machine string `json:"machine"`
	Profile string `json:"profile"`
}

func (client *Client) sessionWorktrees(ctx context.Context, selected resolved) Result {
	if selected.observed.Machine == "" {
		var failure *Failure
		selected, failure = client.resolve(ctx, Request{Operation: "info", Ref: selected.ref})
		if failure != nil {
			return Result{Error: failure}
		}
	}
	view, err := client.managedView(ctx, selected.ref, nil, "")
	if err != nil {
		return reviewFailure(err)
	}
	if view.Target.Foreground.Provider == "" || selected.observed.Session.CWD == "" {
		return Failed("AgentWorktreesUnavailable", "not_sent")
	}
	result := client.Worktrees(ctx, selected.ref.Machine, api.AgentWorktreesRequest{
		Profile: view.Target.Profile, Account: view.Target.Account, CWD: selected.observed.Session.CWD,
	})
	if !result.OK {
		return result
	}
	return success(SessionWorktreePool{
		AgentWorktreePage: result.Value.(api.AgentWorktreePage),
		Machine:           selected.ref.Machine, Profile: view.Target.Profile,
	})
}
