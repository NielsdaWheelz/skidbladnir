package fleetclient

import (
	"context"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (client *Client) ReportReviewFocus(ctx context.Context, in api.ReviewFocusReport) error {
	in.SessionProtocol = api.ManagedSessionProtocol
	return client.Review(ctx, in.Target.Session.Machine, http.MethodPost, api.ReviewFocusPath, in, nil)
}
