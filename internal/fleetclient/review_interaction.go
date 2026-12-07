package fleetclient

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

// Local files follow field order. Explicit descriptors already have a position
// under the same action, including when observing after local copies are gone.
func interactionBody(request Request) (api.ReviewInteractionAnswer, []int, bool) {
	in := api.ReviewInteractionAnswer{ActionID: request.AnswerActionID, Epoch: request.Epoch, SessionProtocol: api.ManagedSessionProtocol, Interactive: request.Interactive}
	if request.Observe && request.Text == "" {
		in.ReceiptOnly = true
		return in, nil, len(request.Attachments) == 0
	}
	data := []byte(request.Text)
	var scalar struct {
		Answer      string                 `json:"answer" required:"true"`
		Note        string                 `json:"note,omitempty"`
		Attachments []api.ReviewAttachment `json:"attachments,omitempty"`
	}
	if strictjson.Decode(data, &scalar) == nil {
		if len(scalar.Attachments) != 0 && (!request.Observe || len(request.Attachments) != 0) ||
			scalar.Note != "" && (len(scalar.Attachments) != 0 || len(request.Attachments) != 0) {
			return in, nil, false
		}
		in.Answer, in.Note, in.Attachments = scalar.Answer, scalar.Note, scalar.Attachments
		var indices []int
		for index, file := range request.Attachments {
			indices = append(indices, index)
			in.Attachments = append(in.Attachments, file.Descriptor)
		}
		return in, indices, true
	}
	var group struct {
		ResponseMode string `json:"responseMode" required:"true"`
		Decision     string `json:"decision,omitempty"`
		Mode         string `json:"mode,omitempty"`
		Fields       []struct {
			Ordinal         int                    `json:"ordinal" required:"true"`
			Values          []string               `json:"values" required:"true"`
			Attachments     []api.ReviewAttachment `json:"attachments,omitempty"`
			AttachmentCount *int                   `json:"attachmentCount,omitempty"`
		} `json:"fields,omitempty"`
	}
	if strictjson.Decode(data, &group) != nil || group.ResponseMode != "message" {
		return in, nil, false
	}
	in.ResponseMode, in.Decision, in.Mode = group.ResponseMode, group.Decision, group.Mode
	if request.Observe && group.Decision == "" {
		in.ReceiptOnly = true
		return in, nil, group.Mode == "" && group.Fields == nil && len(request.Attachments) == 0
	}
	if group.Decision == "dismiss" {
		return in, nil, group.Mode == "" && group.Fields == nil && len(request.Attachments) == 0
	}
	if group.Decision != "answer" || (group.Mode != "direct" && group.Mode != "queue") || len(group.Fields) == 0 {
		return in, nil, false
	}
	var indices []int
	total := 0
	for ordinal, field := range group.Fields {
		parts := field.Attachments
		if n := field.AttachmentCount; n != nil {
			if parts != nil || *n < 0 || *n > len(request.Attachments)-len(indices) {
				return in, nil, false
			}
			for range *n {
				parts = append(parts, request.Attachments[len(indices)].Descriptor)
				indices = append(indices, total+len(parts)-1)
			}
		}
		total += len(parts)
		if field.Ordinal != ordinal || total > api.QuestionAttachmentCount || field.Values == nil || len(field.Values) > 1 ||
			len(field.Values) == 1 && strings.TrimSpace(field.Values[0]) == "" ||
			len(field.Values) == 0 && len(parts) == 0 {
			return in, nil, false
		}
		for _, part := range parts {
			if !part.Valid("Codex") {
				return in, nil, false
			}
		}
		in.Fields = append(in.Fields, api.ReviewQuestionAnswer{Ordinal: field.Ordinal, Values: field.Values, Attachments: parts})
	}
	return in, indices, len(indices) == len(request.Attachments)
}

func interactionReceiptMatches(receipt api.ReviewInteractionReceipt, in api.ReviewInteractionAnswer, id string, observe bool) bool {
	if receipt.ActionID != in.ActionID || receipt.InteractionID != id || receipt.Epoch != in.Epoch ||
		(!in.ReceiptOnly || in.ResponseMode != "") && receipt.ResponseMode != in.ResponseMode {
		return false
	}
	switch receipt.ResponseMode {
	case "message":
		if receipt.NativeID != "" || receipt.WinnerActionID != "" && !api.ValidUUID(receipt.WinnerActionID) {
			return false
		}
		if len(receipt.Attachments) != 0 && (receipt.State != "sent" || receipt.WinnerActionID == "" ||
			len(receipt.Attachments) > api.QuestionAttachmentCount ||
			slices.ContainsFunc(receipt.Attachments, func(part api.ReviewAttachment) bool { return !part.Valid("Codex") })) {
			return false
		}
		switch receipt.State {
		case "sent":
			return receipt.ActualRoot != "" && receipt.AcceptedItem != ""
		case "superseded", "removed":
			return receipt.ActualRoot == "" && receipt.AcceptedItem == "" &&
				(in.Decision != "dismiss" || receipt.WinnerActionID != in.ActionID)
		case "claimed", "queued", "dismissed", "refused", "unknown":
			return true
		}
	case "":
		return api.RecordedInteractionAnswer(receipt.State, receipt.NativeID) && receipt.Reason == "" ||
			observe && (receipt.State == "unknown" && receipt.NativeID == "" && receipt.Reason == "" ||
				receipt.State == "refused" && receipt.Reason != "")
	}
	return false
}

func (client *Client) answerInteraction(ctx context.Context, ref Reference, request Request) Result {
	in, indices, ok := interactionBody(request)
	if !ok {
		return Failed("invalid_input", "not_sent")
	}
	var view ManagedView
	exact := request.ReviewTarget
	if exact != nil && (in.ResponseMode != "message" && !in.ReceiptOnly || !managedTargetMatches(ref, *exact) || !sameConversation(*exact, request.Conversation)) {
		return Failed("ReviewStale", "not_sent")
	}
	if exact == nil || len(indices) > 0 {
		epoch := request.Epoch
		if request.Observe {
			epoch = ""
		}
		var err error
		view, err = client.managedView(ctx, ref, request.Conversation, epoch)
		if err == nil {
			if !slices.Contains(view.Capabilities, api.ManagedSessionProtocol) {
				return Failed("ManagedSessionProtocolMismatch", "not_sent")
			}
			if exact != nil && *exact != *view.Target {
				return Failed("ReviewStale", "not_sent")
			}
			exact = view.Target
		} else if exact == nil || in.ResponseMode != "message" || exact.Foreground.Provider != "Codex" {
			return reviewFailure(err)
		} else {
			// The original binding stays on every upload and on the final claim.
			// The gateway verifies the saved offer before reopening its writer.
			view = ManagedView{}
		}
	}
	in.Target = *exact
	parts, err := prepareQuestionFiles(ctx, view, &in, request, indices)
	if err != nil {
		return selectionFailure(err)
	}
	path := "/v1/sessions/" + ref.SessionRef().Address() + "/managed/interactions/" + request.ID + "/answer"
	method, dispatch := http.MethodPost, "not_sent"
	if !request.Observe {
		if err := client.checkManagedSession(ctx, ref.Machine); err != nil {
			return reviewFailure(err)
		}
		if len(indices) != 0 {
			var existing api.ReviewInteractionReceipt
			if err := client.Review(ctx, ref.Machine, http.MethodPost, path, in, &existing); err != nil {
				return reviewFailure(err)
			}
			if !interactionReceiptMatches(existing, in, request.ID, true) {
				return Failed("protocol_error", "not_sent")
			}
			if in.ResponseMode == "message" {
				if existing.State != "unknown" || existing.WinnerActionID != "" || existing.Reason != "" {
					return success(existing)
				}
				if view.Target != nil {
					offer := slices.IndexFunc(view.PendingInteractions, func(p api.ReviewInteraction) bool { return p.ID == request.ID })
					if offer < 0 {
						return Failed("answer_unavailable", "not_sent")
					}
					group := view.PendingInteractions[offer]
					if group.ResponseMode != "message" || group.Status != "" || group.AnswerUnavailableReason != "" {
						return Failed("answer_unavailable", "not_sent")
					}
					if _, _, err := review.MessageQuestionReply(group, in); err != nil {
						return Failed("invalid_input", "not_sent")
					}
				}
			} else if existing.State != "unknown" {
				if api.RecordedInteractionAnswer(existing.State, existing.NativeID) {
					return success(existing)
				}
				return Failed("answer_unavailable", "not_sent")
			}
		}
		for i, file := range request.Attachments {
			if err := client.UploadQuestionAttachment(ctx, in.Target, in.Epoch, in.ActionID, request.ID, in.ResponseMode, indices[i], file); err != nil {
				if in.ResponseMode == "message" {
					// The group can settle while files are in flight. Recover
					// the winning receipt without uploading or claiming again.
					var winner api.ReviewInteractionReceipt
					if client.Review(ctx, ref.Machine, http.MethodPost, path, in, &winner) == nil &&
						interactionReceiptMatches(winner, in, request.ID, true) && winner.WinnerActionID != "" {
						return success(winner)
					}
				}
				return reviewFailure(err)
			}
		}
		method, dispatch = http.MethodPut, "unknown"
	}
	var receipt api.ReviewInteractionReceipt
	if err := client.Review(ctx, ref.Machine, method, path, in, &receipt); err != nil {
		return reviewFailure(err)
	}
	if !interactionReceiptMatches(receipt, in, request.ID, request.Observe) {
		return Failed("protocol_error", dispatch)
	}
	if receipt.ResponseMode == "message" {
		// The gateway identifies the winning files, including on a competing action.
		return success(receipt)
	}
	return attachmentReceipt(receipt, parts)
}

// Each earlier descriptor consumes route capacity, including an already staged
// descriptor between two locally selected files.
func prepareQuestionFiles(ctx context.Context, view ManagedView, in *api.ReviewInteractionAnswer, request Request, indices []int) ([]api.ReviewAttachment, error) {
	if len(indices) == 0 {
		return nil, nil
	}
	if in.ResponseMode != "message" {
		parts, err := request.selectedAttachments(ctx, []AttachmentRoute{QuestionAttachmentRoute()})
		in.Attachments = parts
		return parts, err
	}
	var routes []AttachmentRoute
	if view.Target == nil {
		route := InitialAttachmentRoute(in.Target.Foreground.Provider)
		route.Operation = api.ReviewAttachmentOperation(in.Mode, "", false)
		routes = []AttachmentRoute{route}
	} else {
		op := api.ReviewAttachmentOperation(in.Mode, view.CurrentRoot, false)
		if in.Mode == "direct" && !slices.Contains(view.Modes, "direct") {
			op = "queue"
		}
		routes = []AttachmentRoute{{Provider: in.Target.Foreground.Provider, Operation: op, Types: view.AttachmentTypes[op]}}
		if op == "steer" && slices.Contains(view.Modes, "queue") {
			routes = append(routes, AttachmentRoute{Provider: in.Target.Foreground.Provider, Operation: "queue", Types: view.AttachmentTypes["queue"]})
		}
	}
	var parts []api.ReviewAttachment
	next := 0
	for _, field := range in.Fields {
		for i, part := range field.Attachments {
			if next < len(indices) && indices[next] == len(parts) {
				file := request.Attachments[next]
				if err := file.resolve(ctx, routes, parts); err != nil {
					return nil, err
				}
				part = file.Descriptor
				field.Attachments[i] = part
				next++
			}
			parts = append(parts, part)
		}
	}
	return parts, nil
}
