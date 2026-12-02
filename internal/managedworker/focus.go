package managedworker

import (
	"context"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func ReportReviewFocus(ctx context.Context, socket string, in api.ReviewFocusReport) (string, error) {
	request := struct {
		Op              string `json:"op"`
		SessionProtocol string `json:"session_protocol"`
		Thread          string `json:"thread"`
		Epoch           string `json:"epoch"`
		Viewer          string `json:"viewer"`
		Sequence        int64  `json:"sequence"`
		Focus           string `json:"focus"`
	}{
		Op: "review-focus", SessionProtocol: in.SessionProtocol, Thread: in.Target.Thread,
		Epoch: in.Epoch, Viewer: in.Viewer, Sequence: in.Sequence, Focus: in.Focus,
	}
	var response struct {
		State string `json:"state"`
	}
	err := call(ctx, socket, request, &response, 1024)
	return response.State, err
}
