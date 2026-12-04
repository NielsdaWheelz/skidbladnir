package gateway

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"time"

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
	messageFile := false
	if req.InteractionID != "" {
		var offer api.ReviewInteraction
		if err == nil {
			var status managedworker.Response
			status, err = managedworker.Call(r.Context(), socket, managedworker.Request{Op: "review-controls"})
			if err == nil {
				if status.Thread != req.Target.Thread || status.Epoch != req.Epoch {
					err = errManagedDestinationChanged
				} else {
					_, pending := status.PublicInteractions()
					for _, q := range pending {
						if q.ID == req.InteractionID {
							offer = q
							break
						}
					}
				}
			}
		}
		if errors.Is(err, errManagedDestinationChanged) {
			// Staging is local. Only the later complete group answer may wake
			// this exact retired owner; a live callback cannot be reopened.
			offer, _, err = g.savedMessageQuestion(r.Context(), req.InteractionID, req.Target)
		}
		if err == nil {
			messageFile = offer.ResponseMode == "message"
			if offer.ID != req.InteractionID || offer.AnswerUnavailableReason != "" {
				err = review.ErrStale
			} else if messageFile {
				open, e := g.currentQuestionOffers(r.Context(), req.Target, []api.ReviewInteraction{offer})
				if e != nil {
					err = e
				} else if len(open) != 1 || !slices.ContainsFunc(offer.Fields, func(f api.ReviewQuestionField) bool { return f.AllowsAttachments }) {
					err = review.ErrStale
				} else if !req.Attachment.Valid(req.Target.Foreground.Provider) {
					err = review.ErrInvalid
				}
			} else if !offer.AllowsAttachments {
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
	if messageFile {
		out, err = g.reviews.StageMessageQuestionAttachment(r.Context(), id, index, offset, req)
	} else if req.Source == nil {
		out, err = g.reviews.StageAttachment(r.Context(), socket, id, index, offset, req)
	} else if offset != 0 || req.Page != "" || id == req.Source.Action {
		err = review.ErrInvalid
	} else {
		var part review.RetainedAttachment
		part, err = g.retainedAttachment(r.Context(), socket, req.Target, req.Epoch, *req.Source, req.Attachment)
		if err == nil {
			out, err = g.reviews.StageRetainedAttachment(r.Context(), socket, id, index, part)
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

func (g *Gateway) previewAttachment(w http.ResponseWriter, r *http.Request, in api.ReviewPageRequest) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	p := in.AttachmentPreview
	socket, err := g.managedActor(ctx, p.Target)
	if err != nil {
		reviewError(w, err)
		return
	}
	part, err := g.retainedAttachment(ctx, socket, p.Target, in.Epoch, p.Source, p.Attachment)
	if err != nil {
		reviewError(w, err)
		return
	}
	chunk, err := g.reviews.ReadRetainedAttachment(socket, part, p.Offset)
	reviewResult(w, api.ReviewPage{
		Session: p.Target.Session, Target: &p.Target, Epoch: in.Epoch, AttachmentPreview: &chunk,
		Capabilities: []string{}, Blocks: []api.ReviewBlock{},
	}, err)
}

// Select custody from the current worker. The caller supplies no filesystem location or upload override.
func (g *Gateway) retainedAttachment(ctx context.Context, socket string, t api.ReviewTarget, epoch string, src api.ReviewAttachmentSource, a api.ReviewAttachment) (review.RetainedAttachment, error) {
	part := review.RetainedAttachment{Manifest: api.ReviewAttachmentManifest{Target: t, Epoch: epoch, Attachment: a}, Source: src}
	if !src.Valid() || src.Edit != "" && !api.ValidUUID(t.Thread) {
		return part, review.ErrInvalid
	}
	status, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
	if err != nil {
		return part, err
	}
	if status.Thread != t.Thread || status.Epoch != epoch {
		return part, review.ErrStale
	}
	if src.Queue {
		page, err := managedworker.ReadView(ctx, socket, t.Foreground.Provider, t.Account, api.ReviewPageRequest{
			Latest: true, WorkID: src.Action, Conversation: &api.ReviewConversation{Thread: t.Thread},
		})
		if err != nil || page.Thread != t.Thread || page.Epoch != epoch || page.QueuedMessage == nil ||
			!page.QueuedMessage.RichEdit || src.Index >= len(page.QueuedMessage.Attachments) ||
			page.QueuedMessage.Attachments[src.Index] != a || !api.ValidUUID(page.QueueUpload) {
			return part, review.ErrStale
		}
		part.QueueUpload = page.QueueUpload
		return part, nil
	}
	if src.Edit != "" {
		part.Editor = status.Editor
		if src.Edit != src.Action {
			return part, nil
		}
		// A recovered queue uses its run ID for both the editor group and the source.
	}
	claim, _, err := g.reviews.Input(src.Action, false)
	if err != nil {
		return part, err
	}
	// A restored editor group already proves the current worker received this part.
	// A bare recalled action from another writer needs the recorded handoff.
	if src.Edit == "" && claim.Socket != socket && !g.sessions.TransferredDraft(ctx, claim.Receipt.Target, claim.Receipt.Epoch, claim.Socket, t) {
		return part, review.ErrStale
	}
	part.OriginalSocket = claim.Socket
	return part, nil
}
