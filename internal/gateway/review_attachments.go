package gateway

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func (g *Gateway) reviewAttachment(w http.ResponseWriter, r *http.Request) {
	id, token := r.PathValue("a"), r.PathValue("index")
	index, indexErr := strconv.Atoi(token)
	offset, offsetOK := pageOffset(r.URL.RawQuery)
	if !api.ValidUUID(id) || indexErr != nil || index < 0 || index >= api.ReviewAttachmentCount ||
		strconv.Itoa(index) != token || !offsetOK {
		reviewError(w, review.ErrInvalid)
		return
	}
	req, ok := decodeJSON[api.ReviewAttachmentStage](w, r)
	if !ok {
		return
	}
	if req.SessionProtocol != api.ManagedSessionProtocol {
		reviewError(w, managedworker.ErrSessionProtocol)
		return
	}
	if !api.ValidUUID(req.Epoch) || !(api.ReviewAttachmentManifest{Target: req.Target, Attachment: req.Attachment, InteractionID: req.InteractionID}).ValidPart() || req.InteractionID != "" && (req.Source != nil || index >= api.QuestionAttachmentCount) {
		reviewError(w, review.ErrInvalid)
		return
	}
	socket, err := g.managedActor(r.Context(), req.Target)
	if err == nil && req.InteractionID != "" {
		var status managedworker.Response
		status, err = managedworker.Call(r.Context(), socket, managedworker.Request{Op: "review-controls"})
		if err == nil {
			_, pending := status.PublicInteractions()
			accepts := slices.ContainsFunc(pending, func(q api.ReviewInteraction) bool {
				return q.ID == req.InteractionID && q.AllowsAttachments && q.AnswerUnavailableReason == ""
			})
			if status.Thread != req.Target.Thread || status.Epoch != req.Epoch || !accepts {
				err = review.ErrStale
			} else if req.Attachment.Window != (api.CapturedWindow{}) {
				_, err = attachmentTypes(r.Context(), socket, req.Target.Thread, req.Epoch)
			}
		}
	} else if err == nil {
		var types map[string][]string
		types, err = attachmentTypes(r.Context(), socket, req.Target.Thread, req.Epoch)
		if err == nil &&
			!slices.Contains(types["send"], req.Attachment.MediaType) &&
			!slices.Contains(types["steer"], req.Attachment.MediaType) &&
			!slices.Contains(types["queue"], req.Attachment.MediaType) {
			err = managedworker.ErrAttachmentUnavailable
		}
	}
	if err != nil {
		reviewError(w, err)
		return
	}
	var out api.ReviewContextProgress
	if req.Source == nil {
		out, err = g.reviews.StageAttachment(r.Context(), socket, id, index, offset, req)
	} else if offset != 0 || req.Page != "" {
		err = review.ErrInvalid
	} else if req.Source.Queue {
		src := req.Source
		if src.Edit != "" || !api.ValidUUID(src.Action) || src.Action == id || src.Index < 0 {
			err = review.ErrInvalid
		} else {
			t := req.Target
			page, e := managedworker.ReadView(r.Context(), socket, t.Foreground.Provider, t.Account, api.ReviewPageRequest{
				Latest: true, WorkID: src.Action, Conversation: &api.ReviewConversation{Thread: t.Thread},
			})
			if e != nil || page.Thread != t.Thread || page.Epoch != req.Epoch || page.QueuedMessage == nil ||
				!page.QueuedMessage.RichEdit || src.Index >= len(page.QueuedMessage.Attachments) ||
				page.QueuedMessage.Attachments[src.Index] != req.Attachment || !api.ValidUUID(page.QueueUpload) {
				err = review.ErrStale
			} else {
				out, err = g.reviews.StageQueuedAttachment(socket, page.QueueUpload, id, index, req)
			}
		}
	} else if req.Source.Edit != "" {
		var status managedworker.Response
		status, err = managedworker.Call(r.Context(), socket, managedworker.Request{Op: "review-controls"})
		if err == nil {
			if status.Thread != req.Target.Thread || status.Epoch != req.Epoch {
				err = review.ErrStale
			} else {
				out, err = g.reviews.StageEditedAttachment(socket, id, index, req, status.Editor)
			}
		}
	} else {
		original, _, readErr := g.reviews.Input(req.Source.Action, false)
		if readErr != nil {
			err = readErr
		} else if original.Socket != socket && !g.sessions.TransferredDraft(r.Context(), original.Receipt.Target, original.Receipt.Epoch, original.Socket, req.Target) {
			err = review.ErrStale
		} else {
			out, err = g.reviews.StageRecalledAttachment(socket, original.Socket, id, index, req)
		}
	}
	if errors.Is(err, review.ErrContextChecksum) {
		writeError(w, apiError{api.Error{Code: "ReviewAttachmentChecksum", Message: "attachment bytes changed. restart upload at offset zero."}, http.StatusConflict})
		return
	}
	reviewResult(w, out, err)
}

func attachmentTypes(ctx context.Context, socket, thread, epoch string) (map[string][]string, error) {
	types, err := managedworker.ReviewAttachmentTarget(ctx, socket, thread, epoch)
	if errors.Is(err, managedworker.ErrReviewThreadChanged) {
		return nil, review.ErrStale
	}
	return types, err
}
