package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

var errManagedDestinationChanged = fmt.Errorf("managed destination changed: %w", review.ErrStale)

func (g *Gateway) managedActor(ctx context.Context, target api.ReviewTarget) (string, error) {
	socket, err := g.resolveManagedActor(ctx, target)
	if err != nil {
		return "", err
	}
	if err := managedworker.CheckSessionProtocol(ctx, socket); err != nil {
		return "", err
	}
	return socket, nil
}

func (g *Gateway) resolveManagedActor(ctx context.Context, target api.ReviewTarget) (string, error) {
	if target.Session.Machine != g.machine.String() || target.Thread == "" {
		return "", review.ErrInvalid
	}
	if target.Session.ConversationID != "" {
		session, actual, err := g.conversationActor(ctx, target.Session.ConversationID)
		if errors.Is(err, managedworker.ErrSessionProtocol) {
			return "", err
		}
		if err != nil {
			return "", review.ErrStale
		}
		if actual != target {
			return "", errManagedDestinationChanged
		}
		return session.Agent.WorkerSocket, nil
	}
	session, actual, err := g.reviewActor(ctx, sessions.TerminalTarget{
		TmuxID: target.Session.TmuxID, IdentityToken: target.Session.IdentityToken, PaneID: target.PaneID,
	})
	actual.Thread = target.Thread // the private socket checks the actual provider thread
	var sessionErr *sessions.Error
	if errors.Is(err, sessions.ErrTerminalTargetChanged) || errors.As(err, &sessionErr) &&
		(sessionErr.Code == sessions.ErrorSessionNotFound || sessionErr.Code == sessions.ErrorSessionIdentityMismatch) {
		return "", errManagedDestinationChanged
	}
	if err != nil {
		return "", review.ErrStale
	}
	if actual != target || session.Agent == nil || session.Agent.WorkerSocket == "" {
		return "", errManagedDestinationChanged
	}
	return session.Agent.WorkerSocket, nil
}

func (g *Gateway) reviewEditor(w http.ResponseWriter, r *http.Request) {
	editID := r.PathValue("editId")
	in, ok := decodeJSON[api.ReviewEditorEdit](w, r)
	if !ok || !requireManagedReviewProtocol(w, in.SessionProtocol) {
		return
	}
	if !api.ValidUUID(editID) || !api.ValidUUID(in.Epoch) || !api.ValidUUID(in.Editor) ||
		in.ExpectedRevision < 1 || in.Start < 0 || in.End < in.Start || in.Caret < 0 ||
		in.Target.Session.Address() != r.PathValue("session") || in.Segments == nil {
		reviewError(w, review.ErrInvalid)
		return
	}
	if err := review.ValidateSegments(in.Segments); err != nil {
		reviewError(w, err)
		return
	}
	if len(in.ThreadReferences) != 0 {
		text, err := review.RenderSegments(in.Segments)
		if err != nil || !api.ValidReviewThreadReferences(text, in.ThreadReferences) {
			reviewError(w, review.ErrInvalid)
			return
		}
	}
	socket, err := g.managedActor(r.Context(), in.Target)
	if err != nil {
		reviewError(w, err)
		return
	}
	observe := r.Method == http.MethodPost
	var uploadErr error
	if in.ClearAttachments && (!in.RequireIdle || in.Attach != nil || in.RemoveAttachment != nil) {
		reviewError(w, review.ErrInvalid)
		return
	}
	if in.Attach != nil || in.RemoveAttachment != nil {
		if (in.Attach != nil && in.RemoveAttachment != nil) || !api.ValidUUID(in.Target.Thread) {
			reviewError(w, review.ErrInvalid)
			return
		}
		if part := in.RemoveAttachment; part != nil && (!part.Valid() || part.Queue || part.Edit == "") {
			reviewError(w, review.ErrInvalid)
			return
		}
		if upload := in.Attach; upload != nil {
			if !api.ValidUUID(upload.Upload) || upload.Upload == editID || len(upload.Files) == 0 {
				reviewError(w, review.ErrInvalid)
				return
			}
			if !observe {
				uploadErr = g.reviews.VerifyAttachments(socket, upload.Upload, in.Target, in.Epoch, upload.Files)
			}
		}
	}
	if !observe && slices.ContainsFunc(in.Segments, func(s api.ReviewSegment) bool { return s.ReviewComment != nil }) {
		version, err := managedworker.ReviewCompositionTarget(r.Context(), socket, in.Target.Thread, in.Epoch)
		if err != nil || version.ComposerCodeQuotes != api.ReviewCodeQuoteCapability {
			reviewError(w, managedworker.ErrSessionProtocol)
			return
		}
	}
	op := "managed-editor"
	if in.ClearAttachments && !observe {
		if err := managedworker.CheckEditorFileClear(r.Context(), socket); err != nil {
			reviewError(w, err)
			return
		}
	}
	if observe || uploadErr != nil {
		op = "managed-editor-receipt"
	}
	out, err := managedworker.Call(r.Context(), socket, managedworker.Request{
		Op: op, Thread: in.Target.Thread, Epoch: in.Epoch, EditID: editID,
		SessionProtocol: in.SessionProtocol,
		Edit: &managedworker.EditorEdit{
			ClearAttachments: in.ClearAttachments, Attach: in.Attach, RemoveAttachment: in.RemoveAttachment, Editor: in.Editor, ExpectedRevision: in.ExpectedRevision, RequireIdle: in.RequireIdle,
			Start: in.Start, End: in.End, Caret: in.Caret, Segments: in.Segments, ThreadReferences: in.ThreadReferences,
		},
	})
	if err != nil {
		if observe {
			reviewError(w, review.ErrStale)
		} else {
			reviewError(w, review.ErrDeliveryUnknown)
		}
		return
	}
	if observe && out.State == "applied" && out.AppliedRevision < 1 {
		reviewError(w, review.ErrStale)
		return
	}
	if uploadErr != nil && out.State == "absent" {
		reviewError(w, uploadErr)
		return
	}
	switch {
	case out.State == "oversize":
		reviewError(w, review.ErrOversize)
	case out.State == "invalid":
		reviewError(w, review.ErrInvalid)
	case out.State == "applied", out.State == "conflict", observe && out.State == "absent", !observe && out.State == "pending":
		if out.Editor == nil {
			reviewError(w, review.ErrStale)
			return
		}
		if out.Editor.RecalledInput != nil {
			proofs, _ := managedworker.RecalledInputs(g.stateDir, socket)
			g.projectRecalledInput(out.Editor, socket, in.Target, proofs)
		}
		result := api.ReviewEditorResult{State: out.State, Editor: *out.Editor, Caret: out.Caret, AppliedRevision: out.AppliedRevision}
		if out.State == "applied" || observe {
			reviewResult(w, result, nil)
		} else {
			w.(*trackedResponseWriter).errorCode = "ReviewEditorConflict"
			writeJSONWithin(w, http.StatusConflict, struct {
				api.Error
				api.ReviewEditorResult
			}{api.Error{Code: "ReviewEditorConflict", Message: "draft changed", Dispatch: "not_sent"}, result}, api.PromptResponseLimit, nil)
		}
	default:
		reviewError(w, review.ErrStale)
	}
}

func (g *Gateway) projectRecalledInput(editor *api.ReviewEditor, socket string, target api.ReviewTarget, proofs map[string]managedworker.Response) {
	if editor == nil || editor.RecalledInput == nil {
		return
	}
	action := editor.RecalledInput.ActionID
	editor.RecalledInput = g.reviews.RecalledMainInput(socket, target, action, proofs[action])
}

func (g *Gateway) cancelManagedPending(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	in, ok := decodeJSON[api.ReviewPendingCancel](w, r)
	if !ok || !requireManagedReviewProtocol(w, in.SessionProtocol) {
		return
	}
	if !api.ValidUUID(id) || !api.ValidUUID(in.Epoch) || in.EditorRevision < 1 ||
		in.Target.Session.Address() != r.PathValue("session") {
		reviewError(w, review.ErrInvalid)
		return
	}
	socket, err := g.managedActor(r.Context(), in.Target)
	if err != nil {
		reviewError(w, err)
		return
	}
	out, err := managedworker.Call(r.Context(), socket, managedworker.Request{
		Op: "managed-pending-cancel", Thread: in.Target.Thread, Epoch: in.Epoch,
		ActionID: id, EditorRevision: in.EditorRevision, SessionProtocol: in.SessionProtocol,
	})
	if err != nil {
		reviewError(w, review.ErrDeliveryUnknown)
		return
	}
	if out.State != "cancelled" {
		reviewError(w, review.ErrStale)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (g *Gateway) reviewInteraction(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	encoded, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	var in api.ReviewInteractionAnswer
	if strictjson.Decode(encoded, &in) != nil {
		writeError(w, errorInvalidRequest)
		return
	}
	if in.Target.Session.Address() != r.PathValue("session") {
		reviewError(w, review.ErrInvalid)
		return
	}
	// A missing scalar must never be interpreted as the explicit "skip" answer.
	if in.ResponseMode == "" {
		var envelope struct {
			Answer *string `json:"answer"`
		}
		if json.Unmarshal(encoded, &envelope) != nil || envelope.Answer == nil || in.Decision != "" || in.Mode != "" || in.Fields != nil {
			writeError(w, errorInvalidRequest)
			return
		}
	}

	if in.ResponseMode != "" {
		g.legacyMessageQuestionAnswer(w, r, id, in)
		return
	}

	if r.Method == http.MethodPost {
		receipt, err := g.reviewInteractionReceipt(r.Context(), id, in)
		reviewResult(w, receipt, err)
		return
	}
	receipt, err := g.answerReviewInteraction(r.Context(), id, in)
	reviewResult(w, receipt, err)
}

func (g *Gateway) legacyMessageQuestionAnswer(w http.ResponseWriter, r *http.Request, id string, in api.ReviewInteractionAnswer) {
	if !requireManagedReviewProtocol(w, in.SessionProtocol) {
		return
	}
	submit := r.Method == http.MethodPut
	if in.ResponseMode != "message" || in.Answer != "" || in.Note != "" || len(in.Attachments) != 0 || in.ReceiptOnly == submit {
		reviewError(w, review.ErrInvalid)
		return
	}
	if submit {
		out, err := g.submitMessageQuestion(r.Context(), id, api.MessageQuestionAnswer{
			ActionID: in.ActionID, SessionProtocol: in.SessionProtocol, Target: in.Target, Epoch: in.Epoch,
			Decision: api.MessageQuestionDecision(in.Decision), Mode: api.MessageQuestionMode(in.Mode), Fields: in.Fields, Composer: in.Composer,
		})
		reviewResult(w, legacyMessageQuestionReceipt(out), err)
		return
	}
	if in.Decision != "" || in.Mode != "" || len(in.Fields) != 0 {
		reviewError(w, review.ErrInvalid)
		return
	}
	out, err := g.readMessageQuestionReceipt(r.Context(), id, api.MessageQuestionObserve{
		ActionID: in.ActionID, SessionProtocol: in.SessionProtocol, Target: in.Target, Epoch: in.Epoch,
	})
	reviewResult(w, legacyMessageQuestionReceipt(out), err)
}

func legacyMessageQuestionReceipt(out api.MessageQuestionReceipt) api.ReviewInteractionReceipt {
	return api.ReviewInteractionReceipt{
		ActionID: out.ActionID, InteractionID: out.QuestionID, Epoch: out.Epoch, State: string(out.State), ResponseMode: "message",
		Reason: out.Reason, WinnerActionID: out.WinnerActionID, ActualRoot: out.ActualRoot, AcceptedItem: out.AcceptedItem, Attachments: out.Attachments,
	}
}

func legacyMessageQuestion(q api.ReviewInteraction) api.MessageQuestion {
	return api.MessageQuestion{
		ID: q.ID, WorkID: q.WorkID, Message: q.Message, Fields: q.Fields, AllowsAttachments: q.AllowsAttachments,
		Status: api.MessageQuestionState(q.Status), Answers: q.Answers, AnswerRoot: q.AnswerRoot, Reason: q.AnswerUnavailableReason,
	}
}

func validInteractionAnswer(id string, in api.ReviewInteractionAnswer) error {
	if in.SessionProtocol != api.ManagedSessionProtocol {
		return managedworker.ErrSessionProtocol
	}
	if in.ReceiptOnly && (in.Answer != "" || in.Note != "" || len(in.Attachments) != 0) {
		return review.ErrInvalid
	}
	if len(in.Attachments) > api.QuestionAttachmentCount {
		return review.ErrOversize
	}
	imageBytes := 0
	for _, a := range in.Attachments {
		if !a.ValidQuestionFile() {
			return review.ErrInvalid
		}
		if a.Kind == "image" {
			imageBytes += a.Length
			if imageBytes > api.QuestionImagesTotalLimit {
				return review.ErrOversize
			}
		}
	}
	if !api.ValidUUID(id) || !api.ValidUUID(in.ActionID) || !api.ValidUUID(in.Epoch) || strings.ContainsRune(in.Answer, 0) ||
		strings.ContainsRune(in.Note, 0) || len(in.Answer)+len(in.Note) > api.ReviewTextLimit ||
		in.Note != "" && (in.Answer == "" || len(in.Attachments) != 0) {
		return review.ErrInvalid
	}
	return nil
}

func interactionRefusal(state string) error {
	switch state {
	case "invalid":
		return review.ErrInvalid
	case "unavailable":
		return errAnswerUnavailable
	case "changed":
		return review.ErrStale
	default:
		return nil
	}
}

func (g *Gateway) reviewInteractionReceipt(ctx context.Context, id string, in api.ReviewInteractionAnswer) (api.ReviewInteractionReceipt, error) {
	receipt := api.ReviewInteractionReceipt{ActionID: in.ActionID, InteractionID: id, Epoch: in.Epoch, State: "unknown"}
	if err := validInteractionAnswer(id, in); err != nil {
		return receipt, err
	}
	socket, err := g.managedActor(ctx, in.Target)
	if err != nil {
		return receipt, err
	}
	out, err := managedworker.Call(ctx, socket, managedworker.InteractionAnswer("interaction-answer-observe", id, in))
	if err != nil {
		return receipt, nil
	}
	if err := interactionRefusal(out.State); err != nil {
		return receipt, err
	}
	if managedworker.MatchesInteractionAnswer(id, in, out) &&
		(api.RecordedInteractionAnswer(out.State, out.NativeID) || out.State == "refused" && interactionRefusal(out.Reason) != nil) {
		receipt.State, receipt.NativeID, receipt.Reason = out.State, out.NativeID, out.Reason
	}
	return receipt, nil
}

func (g *Gateway) answerReviewInteraction(ctx context.Context, id string, in api.ReviewInteractionAnswer) (api.ReviewInteractionReceipt, error) {
	var receipt api.ReviewInteractionReceipt
	if in.ReceiptOnly {
		return receipt, review.ErrInvalid
	}
	if err := validInteractionAnswer(id, in); err != nil {
		return receipt, err
	}
	if !in.Interactive && g.activeAntigravityTarget(in.Target) {
		return receipt, errAntigravityAccountUnverified
	}
	socket, err := g.managedActor(ctx, in.Target)
	if err != nil {
		return receipt, err
	}
	if err := g.sessions.CheckConversationWriter(ctx, in.Target); err != nil {
		return receipt, review.ErrStale
	}
	out, err := managedworker.Call(ctx, socket, managedworker.InteractionAnswer("interaction-answer", id, in))
	if err != nil {
		return receipt, review.ErrDeliveryUnknown
	}
	if err := interactionRefusal(out.State); err != nil {
		return receipt, err
	}
	if !api.RecordedInteractionAnswer(out.State, out.NativeID) || !managedworker.MatchesInteractionAnswer(id, in, out) {
		return receipt, review.ErrDeliveryUnknown
	}
	return api.ReviewInteractionReceipt{
		ActionID: in.ActionID, InteractionID: id, Epoch: in.Epoch, State: out.State, NativeID: out.NativeID,
	}, nil
}

// submitManagedDelivery reserves at the owning gateway before reaching the only execution claim.
func (g *Gateway) submitManagedDelivery(ctx context.Context, handle, id, device string, req api.ReviewDeliveryRequest) (api.ReviewReceipt, error) {
	if !api.ValidUUID(id) || req.Session == nil || *req.Session != req.Target.Session ||
		req.Session.Handle() != handle ||
		!api.ValidUUID(req.Epoch) || (req.Mode != "direct" && req.Mode != "queue") ||
		(req.Scope != "main" && req.Scope != "note") || (req.Scope == "main" && len(req.Segments) != 0) {
		return api.ReviewReceipt{}, review.ErrInvalid
	}
	if req.SessionProtocol != api.ManagedSessionProtocol {
		return api.ReviewReceipt{}, managedworker.ErrSessionProtocol
	}
	if (!req.Interactive || req.Automatic != "" || req.MCPAppSource != "" || req.MessageQuestionID != "") &&
		g.activeAntigravityTarget(req.Target) {
		return api.ReviewReceipt{}, errAntigravityAccountUnverified
	}
	delivery, err := g.existingManagedDelivery(handle, id, req, device == "")
	if errors.Is(err, review.ErrMissing) {
		provider := req.Target.Foreground.Provider
		if err := review.ValidateAttachments(provider, req.Attachments); err != nil {
			return api.ReviewReceipt{}, err
		}
		operation := api.ReviewAttachmentOperation(req.Mode, req.ObservedRoot, req.FreshContext)
		if !api.ReviewAttachmentFitsFrame(provider, operation, req.Attachments) {
			return api.ReviewReceipt{}, review.ErrOversize
		}
		delivery, err = g.reserveManagedDelivery(ctx, handle, id, device, req)
		if err != nil {
			// Another caller may have frozen and consumed the editor during this read.
			if prior, priorErr := g.existingManagedDelivery(handle, id, req, device == ""); !errors.Is(priorErr, review.ErrMissing) {
				delivery, err = prior, priorErr
			}
		}
	}
	if err != nil {
		return api.ReviewReceipt{}, err
	}
	if delivery.Task == nil {
		task, err := g.classifyOrchestrationFollowup(ctx, delivery)
		if err != nil {
			return api.ReviewReceipt{}, err
		}
		if task != nil {
			if err := g.reviews.RecordOrchestrationTask(handle, id, delivery.Digest, *task); err != nil {
				return api.ReviewReceipt{}, err
			}
		}
	}
	receipt, err := g.currentReviewInput(ctx, id, false)
	if errors.Is(err, review.ErrMissing) {
		var source []api.ReviewSegment
		if len(delivery.Input.ReviewComments) != 0 || delivery.Input.Scope == "note" && delivery.Input.Automatic == "" && (len(delivery.Citations) != 0 || len(delivery.Input.PullRequests) != 0) {
			segments := review.OriginalSegments(delivery)
			if segments == nil {
				return receipt, review.ErrStale
			}
			source = *segments
		}
		receipt, err = g.submitReviewInput(ctx, id, delivery.Input, source...)
		if errors.Is(err, errManagedDestinationChanged) {
			// The reservation survived before its first execution claim. The same
			// durable fence must win against any concurrent submission of this id.
			receipt, err = g.reviews.DiscardInput(id, delivery.Input)
		}
	}
	if err != nil {
		return receipt, err
	}
	if err := g.reviews.Receipt(handle, id, receipt); err != nil {
		return receipt, errors.Join(review.ErrDeliveryUnknown, err)
	}
	return receipt, reviewInputWriteError(receipt)
}

// Only direct user submissions can use a managed thread bound to the stock
// login home. Agent and automation callers need an exact enrolled subscriber.
func (g *Gateway) activeAntigravityTarget(target api.ReviewTarget) bool {
	if target.Foreground.Provider != agentruntime.ProviderAntigravity.String() {
		return false
	}
	profile, ok := g.sessions.Profile(agentruntime.ProfileKey(target.Profile))
	if !ok {
		return true
	}
	account, err := agentruntime.ActiveAntigravityScope(profile)
	return err != nil || target.Account == account
}

func (g *Gateway) existingManagedDelivery(handle, id string, req api.ReviewDeliveryRequest, tty bool) (api.ReviewDelivery, error) {
	delivery, err := g.reviews.DeliveryForWrite(handle, id)
	if err != nil {
		return api.ReviewDelivery{}, err
	}
	in := delivery.Input
	if req.ExpectedWorkspace != in.ExpectedWorkspace || req.MCPAppSource != in.MCPAppSource || req.Target != in.Target || req.Scope != in.Scope || req.Mode != in.Mode || req.Epoch != in.Epoch ||
		req.EditorRevision != in.EditorRevision || req.ObservedRoot != in.ObservedRoot ||
		req.WantResult != in.WantResult || req.FreshContext != in.FreshContext || req.CompactCommand != in.CompactCommand || req.GoalCommand != in.GoalCommand || req.CompactBeforeSend != in.CompactBeforeSend || req.SessionProtocol != in.SessionProtocol ||
		!slices.Equal(req.Attachments, in.Attachments) || !tty && (req.Scope == "note" || req.ThreadReferences != nil) && !slices.Equal(req.ThreadReferences, in.ThreadReferences) {
		return api.ReviewDelivery{}, review.ErrStale
	}
	if req.Scope == "note" {
		// Reserve verifies the original segment manifest, including citations.
		return g.reviews.Reserve(handle, id, req)
	}
	return delivery, nil
}

func (g *Gateway) reserveManagedDelivery(ctx context.Context, handle, id, device string, req api.ReviewDeliveryRequest) (api.ReviewDelivery, error) {
	socket, err := g.managedActor(ctx, req.Target)
	if err != nil {
		return api.ReviewDelivery{}, err
	}
	if req.Orchestration != nil {
		if err := managedworker.CheckSessionProtocol(ctx, socket); err != nil {
			return api.ReviewDelivery{}, err
		}
	}
	out, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
	if err != nil {
		return api.ReviewDelivery{}, err
	}
	hasPull := slices.ContainsFunc(req.Segments, func(s api.ReviewSegment) bool { return s.PullRequest != nil })
	if req.FreshContext || req.CompactCommand || req.GoalCommand || hasPull {
		version, err := managedworker.ReviewCompositionTarget(ctx, socket, req.Target.Thread, req.Epoch)
		if err != nil || hasPull && version.ComposerPullRequests != api.ReviewPullRequestsCapability || req.FreshContext && version.FreshContext != api.ReviewFreshContextCapability ||
			req.CompactCommand && version.ComposerCompaction != api.ReviewComposerCompactionCapability ||
			req.GoalCommand && version.ComposerGoal != api.ReviewComposerGoalCapability {
			return api.ReviewDelivery{}, managedworker.ErrSessionProtocol
		}
	}
	if out.Epoch != req.Epoch || out.Thread != req.Target.Thread || req.ExpectedWorkspace != "" && out.Workspace != req.ExpectedWorkspace {
		return api.ReviewDelivery{}, review.ErrStale
	}
	if req.Orchestration != nil && (!slices.Contains(out.OrchestrationModes, req.Orchestration.Mode) ||
		req.Orchestration.Mode == api.OrchestrationSteer && req.ObservedRoot != out.CurrentRoot) {
		return api.ReviewDelivery{}, review.ErrStale
	}
	if err := g.verifyReviewAttachments(ctx, socket, id, req.Target, req.Epoch, api.ReviewAttachmentOperation(req.Mode, req.ObservedRoot, req.FreshContext), req.Attachments); err != nil {
		return api.ReviewDelivery{}, err
	}
	if req.Scope == "main" {
		if out.Editor == nil ||
			out.Editor.Revision != req.EditorRevision || out.Editor.UnknownAction != "" ||
			out.Editor.Pending != "" && out.Editor.Pending != id {
			return api.ReviewDelivery{}, review.ErrStale
		}
		if out.Editor.Pending == id {
			pending, err := managedworker.Call(ctx, socket, managedworker.Request{
				Op: "managed-pending", Thread: req.Target.Thread, ActionID: id,
			})
			if err != nil {
				return api.ReviewDelivery{}, err
			}
			if pending.State != "pending" || pending.Epoch != req.Epoch ||
				pending.Mode != req.Mode || pending.ObservedRoot != req.ObservedRoot ||
				pending.EditorRevision != req.EditorRevision {
				return api.ReviewDelivery{}, review.ErrStale
			}
		} else if device == "" {
			return api.ReviewDelivery{}, review.ErrStale
		}
		if out.Editor.RecalledInput != nil {
			proofs, _ := managedworker.RecalledInputs(g.stateDir, socket)
			g.projectRecalledInput(out.Editor, socket, req.Target, proofs)
			if out.Editor.RecalledInput == nil {
				return api.ReviewDelivery{}, review.ErrStale
			}
		}
		if req.ThreadReferences != nil && !slices.Equal(req.ThreadReferences, out.Editor.ThreadReferences) {
			return api.ReviewDelivery{}, review.ErrStale
		}
		req.ThreadReferences = out.Editor.ThreadReferences
		req.Segments = out.Editor.Segments
	}
	if len(req.ThreadReferences) != 0 && !threadReferenceScope(out, req.Target.Thread, req.Epoch) {
		return api.ReviewDelivery{}, review.ErrStale
	}
	if slices.ContainsFunc(req.Segments, func(s api.ReviewSegment) bool { return s.ReviewComment != nil }) {
		version, err := managedworker.ReviewCompositionTarget(ctx, socket, req.Target.Thread, req.Epoch)
		if err != nil || version.ComposerCodeQuotes != api.ReviewCodeQuoteCapability {
			return api.ReviewDelivery{}, managedworker.ErrSessionProtocol
		}
	}
	if req.Author == nil {
		req.Author = composerActor(ctx, req.Composer)
	}
	if req.PeerOrigin != nil {
		actor, err := g.peerActor(ctx, *req.PeerOrigin)
		if err != nil {
			return api.ReviewDelivery{}, err
		}
		req.Author = actor
	}
	return g.reviews.Reserve(handle, id, req)
}

func (g *Gateway) reviewBindings(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewBindingQuery](w, r)
	if !ok {
		return
	}
	out, pending, err := g.reviews.Bindings(in)
	if err != nil {
		reviewError(w, err)
		return
	}
	if len(pending) == 0 {
		reviewResult(w, out, nil)
		return
	}

	// Read the exact conversation's worker snapshots once. An explicitly named
	// action or matching root can also request one bounded live observation.
	ctx, cancel := context.WithTimeout(r.Context(), 650*time.Millisecond)
	defer cancel()
	snapshots := make(map[string]map[string]managedworker.Response)
	observedLive := false
	changed := false
	for _, entry := range pending {
		if ctx.Err() != nil {
			break
		}
		claim := entry.Claim
		receipt := claim.Receipt
		if receipt.AcceptedItem == "" {
			snapshot, exists := snapshots[claim.Socket]
			if !exists {
				snapshot, _ = managedworker.BindingObservations(g.stateDir, claim.Socket)
				snapshots[claim.Socket] = snapshot
			}
			if native, ok := snapshot[receipt.ActionID]; ok && native.Thread == receipt.Target.Thread &&
				native.AcceptedItem != "" && workerReceiptMatches(receipt, native) {
				item := api.ReviewBindingItem{Turn: native.ActualRoot, Item: native.AcceptedItem}
				if !slices.Contains(in.Items, item) && !slices.Contains(in.Actions, receipt.ActionID) {
					continue
				}
				setWorkerReceipt(&receipt, native)
				var err error
				receipt, err = g.reviews.FinishInput(receipt)
				if err != nil {
					continue
				}
			} else if entry.ObserveLive && !observedLive {
				observedLive = true
				var err error
				receipt, err = g.currentReviewInput(ctx, receipt.ActionID, false)
				if err != nil {
					continue
				}
			} else {
				continue
			}
		}
		if claim.Home != "" {
			_ = g.reviews.Receipt(claim.Home, receipt.ActionID, receipt)
		}
		changed = true
	}
	if changed {
		next, _, err := g.reviews.Bindings(in)
		if err == nil {
			out = next
		}
	}
	reviewResult(w, out, nil)
}
