package fleetclient

import (
	"context"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// DraftInputTarget pins the observed receiver before the first input. A cold
// observer can then read its delivery even after that worker has closed.
func (c *Client) DraftInputTarget(ctx context.Context, ref Reference, choice api.AgentLaunchRequest, live api.LiveTarget) (api.ReviewTarget, string, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	binding, managed := live.Binding.(api.ManagedBinding)
	if !managed || live.Address.Host != ref.Machine || binding.Conversation != ref.ConversationID {
		return api.ReviewTarget{}, "", Failed("ReviewStale", "not_sent").Error
	}
	var page api.ReviewPage
	err := c.ReviewLivePage(ctx, live, api.ReviewPageRequest{
		Target: api.Target{ConversationID: binding.Conversation},
		Kind:   "conversation",
		Latest: true,
		Epoch:  binding.Epoch,
	}, &page)
	if err != nil {
		return api.ReviewTarget{}, "", err
	}
	target := page.Target
	if target == nil || !managedTargetMatches(ref, *target) || target.Thread != binding.Conversation ||
		target.Account != binding.Account.Scope() || choice.Profile != "" && target.Profile != choice.Profile ||
		choice.ExpectedAccount != "" && target.Account != choice.ExpectedAccount &&
			(!choice.RunAs.UsesSelectedLogin() || target.Foreground.Provider != "Antigravity") {
		return api.ReviewTarget{}, "", Failed("ReviewStale", "not_sent").Error
	}
	return *target, binding.Epoch, nil
}

// SendDraftInput uses ordinary per-receiver uploads and home reservation.
func (c *Client) SendDraftInput(ctx context.Context, ref Reference, request Request) Result {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	return c.managedWrite(ctx, request, ref)
}
