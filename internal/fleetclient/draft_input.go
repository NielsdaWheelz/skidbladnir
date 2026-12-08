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
	view, err := c.managedView(ctx, ref, nil, binding.Epoch)
	if err != nil {
		return api.ReviewTarget{}, "", err
	}
	// A new conversation's public thread is its birth UUID. With an
	// implicit profile, the host checks the chosen defaults revision at birth.
	// This verified page then names the actual profile on that exact handle.
	if view.Target.Thread != binding.Conversation || view.Target.Account != binding.Account || view.Epoch != binding.Epoch ||
		choice.Profile != "" && view.Target.Profile != choice.Profile ||
		choice.Profile == "" && !api.ValidSHA256(choice.DefaultsRevision) {
		return api.ReviewTarget{}, "", Failed("ReviewStale", "not_sent").Error
	}
	if view.Target.Account != choice.ExpectedAccount {
		if !choice.RunAs.UsesSelectedLogin() || view.Target.Foreground.Provider != "Antigravity" {
			return api.ReviewTarget{}, "", Failed("ReviewStale", "not_sent").Error
		}
		profile, failure := c.CheckAgentLaunch(ctx, ref.Machine, view.Target.Profile, api.LaunchManaged)
		if failure != nil || profile.AccountScope != choice.ExpectedAccount || profile.ManagedAccountScope != view.Target.Account {
			return api.ReviewTarget{}, "", Failed("ReviewStale", "not_sent").Error
		}
	}
	return *view.Target, view.Epoch, nil
}

// SendDraftInput uses ordinary per-receiver uploads and home reservation.
func (c *Client) SendDraftInput(ctx context.Context, ref Reference, request Request) Result {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	return c.managedWrite(ctx, request, ref)
}
