package fleetclient

import (
	"context"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// DraftInputTarget pins the observed receiver before the first input. A cold
// observer can then read its delivery even after that worker has closed.
func (c *Client) DraftInputTarget(ctx context.Context, ref Reference, choice api.AgentLaunchRequest, thread string) (api.ReviewTarget, string, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	view, err := c.managedView(ctx, ref, nil, "")
	if err != nil {
		return api.ReviewTarget{}, "", err
	}
	if view.Target.Account != choice.ExpectedAccount || view.Target.Profile != choice.Profile || thread != "" && view.Target.Thread != thread {
		return api.ReviewTarget{}, "", Failed("ReviewStale", "not_sent").Error
	}
	return *view.Target, view.Epoch, nil
}

// SendDraftInput uses ordinary per-receiver uploads and home reservation.
func (c *Client) SendDraftInput(ctx context.Context, ref Reference, request Request) Result {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	return c.managedWrite(ctx, request, ref)
}
