package fleetclient

import (
	"context"
	"net/http"
	"strings"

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
	out, err := c.ReviewPullRequests(ctx, api.ReviewPullRequestQuery{Target: *view.Target, Epoch: view.Epoch, Query: request.Text, Operation: request.PullRequestOperation, Until: request.PullRequestUntil, Event: request.PullRequestEvent, Reference: request.PullRequestReference, ID: request.ID})
	if err != nil {
		return reviewFailure(err)
	}
	if id := request.PullRequestRemark; id != "" {
		selected := []api.PullRequestContext{}
		linked := out.Linked
		if request.PullRequestEvent != "" {
			linked = nil
			for _, s := range out.Sources {
				linked = append(linked, api.ThreadPullRequestLink{URL: s.URL, Number: s.Number, Snapshot: s.Snapshot, LastEvent: &s.Event})
			}
		}
		for _, link := range linked {
			if link.Snapshot == nil || link.LastEvent == nil {
				continue
			}
			if request.Text != "" && !strings.EqualFold(request.Text, link.URL) {
				continue
			}
			for _, remark := range link.LastEvent.Remarks {
				if remark.ID != id {
					continue
				}
				pr := *link.Snapshot
				pr.Remark = &remark
				if pr.Valid() {
					selected = append(selected, pr)
				}
			}
		}
		if len(selected) != 1 {
			return Failed("PullRequestRemarkUnavailable", "not_sent")
		}
		out.Matches = selected
	}
	return success(out)
}
