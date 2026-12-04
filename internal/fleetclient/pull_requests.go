package fleetclient

import (
	"context"
	"net/http"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (c *Client) ReviewPullRequests(ctx context.Context, in api.ReviewPullRequestQuery) (api.ThreadPullRequests, error) {
	var out api.ThreadPullRequests
	err := c.Review(ctx, in.Target.Session.Machine, http.MethodPost, "/v1/review-pull-requests", in, &out)
	if key := in.Selection; err == nil && key != nil {
		pr := out.Selected
		if pr == nil || !pr.Valid() || pr.Remark == nil || pr.URL != key.URL || pr.Remark.ID != key.ID || pr.Remark.Kind != key.Kind || pr.Remark.Version != key.Version {
			return api.ThreadPullRequests{}, Failed("PullRemarkUnavailable", "not_sent").Error
		}
	}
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
	if (request.PullRequestHistory || request.PullRequestSelection != nil) && !slices.Contains(view.Capabilities, api.ReviewPullRequestsCapability) {
		return Failed("ReviewPullRequestsUnavailable", "not_sent")
	}
	out, err := c.ReviewPullRequests(ctx, api.ReviewPullRequestQuery{Target: *view.Target, Epoch: view.Epoch, Query: request.Text, Operation: request.PullRequestOperation, Until: request.PullRequestUntil, Event: request.PullRequestEvent, History: request.PullRequestHistory, Cursor: request.PullRequestCursor, Selection: request.PullRequestSelection, Reference: request.PullRequestReference, ID: request.ID})
	if err != nil {
		return reviewFailure(err)
	}
	return success(out)
}
