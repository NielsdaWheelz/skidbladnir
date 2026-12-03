package fleetclient

import (
	"context"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (c *Client) ReviewPullRequests(ctx context.Context, in api.ReviewPullRequestQuery) (api.ThreadPullRequests, error) {
	var out api.ThreadPullRequests
	err := c.Review(ctx, in.Target.Session.Machine, http.MethodPost, "/v1/review-pull-requests", in, &out)
	return out, err
}

func (c *Client) threadPullRequests(ctx context.Context, ref Reference, request Request) Result {
	view, err := c.managedView(ctx, ref, nil, "")
	if err != nil {
		return reviewFailure(err)
	}
	if view.Target == nil {
		return Failed("ReviewStale", "not_sent")
	}
	out, err := c.ReviewPullRequests(ctx, api.ReviewPullRequestQuery{Target: *view.Target, Epoch: view.Epoch, Query: request.Text, Operation: request.PullRequestOperation, Until: request.PullRequestUntil, Reference: request.PullRequestReference, ID: request.ID})
	if err != nil {
		return reviewFailure(err)
	}
	return success(out)
}
