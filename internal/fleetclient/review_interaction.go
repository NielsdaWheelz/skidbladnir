package fleetclient

import (
	"context"
	"net/http"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (client *Client) answerInteraction(ctx context.Context, ref Reference, request Request) Result {
	var answer struct {
		Answer string `json:"answer" required:"true"`
		Note   string `json:"note,omitempty"`
	}
	if err := strictjson.Decode([]byte(request.Text), &answer); err != nil {
		return Failed("invalid_input", "not_sent")
	}
	epoch := request.Epoch
	if request.Observe {
		// A restarted worker has a fresh view epoch and still owns the original receipt.
		epoch = ""
	}
	view, err := client.managedView(ctx, ref, request.Conversation, epoch)
	if err != nil {
		return reviewFailure(err)
	}
	if !slices.Contains(view.Capabilities, api.ManagedSessionProtocol) {
		return Failed("ManagedSessionProtocolMismatch", "not_sent")
	}
	path := "/v1/sessions/" + ref.TmuxID + "/managed/interactions/" + request.ID + "/answer"
	in := api.ReviewInteractionAnswer{
		ActionID: request.AnswerActionID, SessionProtocol: api.ManagedSessionProtocol,
		Target: *view.Target, Epoch: request.Epoch, Answer: answer.Answer, Note: answer.Note,
	}
	method, dispatch := http.MethodPost, "not_sent"
	if !request.Observe {
		if err := client.checkManagedSession(ctx, ref.Machine); err != nil {
			return reviewFailure(err)
		}
		method, dispatch = http.MethodPut, "unknown"
	}
	var receipt api.ReviewInteractionReceipt
	if err := client.Review(ctx, ref.Machine, method, path, in, &receipt); err != nil {
		return reviewFailure(err)
	}
	known := api.RecordedInteractionAnswer(receipt.State, receipt.NativeID) && receipt.Reason == ""
	if request.Observe {
		known = known || receipt.State == "unknown" && receipt.NativeID == "" && receipt.Reason == "" ||
			receipt.State == "refused" && receipt.Reason != ""
	}
	if !known || receipt.ActionID != in.ActionID || receipt.InteractionID != request.ID || receipt.Epoch != in.Epoch {
		return Failed("protocol_error", dispatch)
	}
	return success(receipt)
}
