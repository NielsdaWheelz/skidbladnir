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
		Answer      string                 `json:"answer" required:"true"`
		Note        string                 `json:"note,omitempty"`
		Attachments []api.ReviewAttachment `json:"attachments,omitempty"`
	}
	receiptOnly := request.Observe && request.Text == ""
	if !receiptOnly && strictjson.Decode([]byte(request.Text), &answer) != nil ||
		len(answer.Attachments) != 0 && (!request.Observe || len(request.Attachments) != 0) ||
		answer.Note != "" && (len(answer.Attachments) != 0 || len(request.Attachments) != 0) {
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
		ActionID: request.AnswerActionID, SessionProtocol: api.ManagedSessionProtocol, ReceiptOnly: receiptOnly,
		Target: *view.Target, Epoch: request.Epoch, Answer: answer.Answer, Note: answer.Note, Attachments: answer.Attachments,
	}
	for _, file := range request.Attachments {
		in.Attachments = append(in.Attachments, file.Descriptor)
	}
	method, dispatch := http.MethodPost, "not_sent"
	if !request.Observe {
		if err := client.checkManagedSession(ctx, ref.Machine); err != nil {
			return reviewFailure(err)
		}
		if len(request.Attachments) != 0 {
			var existing api.ReviewInteractionReceipt
			if err := client.Review(ctx, ref.Machine, http.MethodPost, path, in, &existing); err != nil {
				return reviewFailure(err)
			}
			if existing.ActionID != in.ActionID || existing.InteractionID != request.ID || existing.Epoch != in.Epoch {
				return Failed("protocol_error", "not_sent")
			}
			if api.RecordedInteractionAnswer(existing.State, existing.NativeID) && existing.Reason == "" {
				return success(existing)
			}
			if existing.State != "unknown" {
				return Failed("answer_unavailable", "not_sent")
			}
		}
		for i, file := range request.Attachments {
			if err := client.UploadQuestionAttachment(ctx, *view.Target, request.Epoch, request.AnswerActionID, request.ID, i, file); err != nil {
				return reviewFailure(err)
			}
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
