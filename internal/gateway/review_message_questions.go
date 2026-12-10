package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

// A stored question belongs to the app conversation. Only a group originally observed
// in that exact provider visit may cause the closed writer to be reopened.
func (g *Gateway) savedMessageQuestion(ctx context.Context, id string, target api.ReviewTarget) (api.MessageQuestion, automation.Scope, error) {
	var none api.MessageQuestion
	scope := scheduleScope(target)
	holder, err := g.sessions.CurrentConversation(ctx, target.Thread)
	if err != nil || target.Session.Machine != g.machine.String() || holder.Provider != "Codex" ||
		holder.Provider != target.Foreground.Provider || holder.Account != target.Account || holder.Profile != target.Profile {
		return none, scope, review.ErrStale
	}
	page, err := g.sessions.AppHistory(ctx, api.AppHistoryRequest{Thread: target.Thread, Item: id})
	if err != nil || len(page.Messages) != 1 {
		return none, scope, review.ErrStale
	}
	row := page.Messages[0]
	if row.Origin != "live" || row.ID != id || row.NativeThreadID != holder.Native || row.Account != holder.Account ||
		row.MessageQuestion == nil || row.MessageQuestion.ID != id || row.MessageQuestion.WorkID != row.NativeTurnID ||
		row.MessageQuestion.ResponseMode != "message" || row.MessageQuestion.Kind != "question" || row.MessageQuestion.Status != "" {
		return none, scope, review.ErrStale
	}
	scope.CWD = holder.CWD
	return legacyMessageQuestion(*row.MessageQuestion), scope, nil
}

func (g *Gateway) answerMessageQuestion(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.MessageQuestionAnswer](w, r)
	if !ok || !validMessageQuestionRoute(w, r, in.SessionProtocol, in.Target, in.Valid()) {
		return
	}
	out, err := g.submitMessageQuestion(r.Context(), r.PathValue("id"), in)
	reviewResult(w, out, err)
}

func (g *Gateway) observeMessageQuestion(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.MessageQuestionObserve](w, r)
	if !ok || !validMessageQuestionRoute(w, r, in.SessionProtocol, in.Target, in.Valid()) {
		return
	}
	out, err := g.readMessageQuestionReceipt(r.Context(), r.PathValue("id"), in)
	reviewResult(w, out, err)
}

func validMessageQuestionRoute(w http.ResponseWriter, r *http.Request, protocol string, target api.ReviewTarget, valid bool) bool {
	if !requireManagedReviewProtocol(w, protocol) {
		return false
	}
	session := r.PathValue("session")
	if !valid || !api.ValidUUID(r.PathValue("id")) || !api.ValidUUID(session) || target.Session.Address() != session {
		reviewError(w, review.ErrInvalid)
		return false
	}
	return true
}

func (g *Gateway) readMessageQuestionReceipt(ctx context.Context, id string, in api.MessageQuestionObserve) (api.MessageQuestionReceipt, error) {
	d, err := g.reviews.ObserveMessageQuestion(id, in)
	if err != nil {
		return api.MessageQuestionReceipt{}, err
	}
	return g.messageQuestionReceipt(ctx, id, in.ActionID, in.Epoch, d, false)
}

func (g *Gateway) submitMessageQuestion(ctx context.Context, group string, in api.MessageQuestionAnswer) (api.MessageQuestionReceipt, error) {
	d, err := g.reviews.FindMessageQuestionAnswer(group, in)
	if err == nil && d.ActionID == "" {
		d, err = g.reserveMessageQuestion(ctx, group, in)
	}
	if err != nil {
		return api.MessageQuestionReceipt{}, err
	}
	return g.messageQuestionReceipt(ctx, group, in.ActionID, in.Epoch, d, d.ActionID == in.ActionID)
}

func (g *Gateway) reserveMessageQuestion(ctx context.Context, group string, in api.MessageQuestionAnswer) (review.QuestionDecision, error) {
	// A cold answer may start a writer. Let a concurrent dismissal win before
	// that side effect, and release this lock before any provider submission.
	g.questionMu.Lock()
	defer g.questionMu.Unlock()
	if d, err := g.reviews.FindMessageQuestionAnswer(group, in); err != nil || d.ActionID != "" {
		return d, err
	}
	target := in.Target
	var offer api.MessageQuestion
	var controls managedworker.Response
	socket, err := g.managedActor(ctx, target)
	if err == nil {
		controls, err = managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
		if err == nil && (controls.Thread != target.Thread || controls.Epoch != in.Epoch) {
			err = errManagedDestinationChanged
		}
	}
	if errors.Is(err, errManagedDestinationChanged) {
		// The original pane and epoch no longer authorize a send.
		socket = ""
		var scope automation.Scope
		offer, scope, err = g.savedMessageQuestion(ctx, group, target)
		if err != nil {
			return review.QuestionDecision{}, err
		}
		_, files, err := review.MessageQuestionReply(offer, in)
		if err != nil {
			return review.QuestionDecision{}, err
		}
		if len(files) != 0 {
			// An explicitly queued reply must fit that route even before there is
			// a writer. An idle direct send can have a larger native frame.
			if in.Mode == api.MessageQuestionQueue && !api.ReviewAttachmentFitsFrame(target.Foreground.Provider, "queue", files) {
				return review.QuestionDecision{}, review.ErrOversize
			}
			if err = g.reviews.VerifyStagedMessageQuestion(in.ActionID, group, in.Target, in.Epoch, files); err != nil {
				return review.QuestionDecision{}, err
			}
		}
		if in.Decision == api.MessageQuestionAnswerDecision {
			key, keyErr := g.launches.BackgroundKey(ctx, api.WorkflowID("message question answer", group+"/"+in.ActionID))
			if keyErr != nil {
				return review.QuestionDecision{}, keyErr
			}
			target, controls, err = g.resumeConversation(ctx, key, scope, g.launches.RunBackground)
			if err == nil {
				socket, err = g.managedActor(ctx, target)
			}
		}
		if err != nil {
			return review.QuestionDecision{}, err
		}
	}
	if err != nil {
		return review.QuestionDecision{}, err
	}
	if socket != "" {
		if controls.Thread != target.Thread || controls.SessionProtocol != api.ManagedSessionProtocol ||
			g.sessions.CheckConversationWriter(ctx, target) != nil {
			return review.QuestionDecision{}, review.ErrStale
		}
		offer = pendingMessageQuestion(controls.Awaiting, group)
	}
	if offer.ID != group || offer.Status != "" {
		return review.QuestionDecision{}, review.ErrStale
	}
	if offer.Reason != "" {
		return review.QuestionDecision{}, errAnswerUnavailable
	}
	brief, files, err := review.MessageQuestionReply(offer, in)
	if err != nil {
		return review.QuestionDecision{}, err
	}
	var request *api.ReviewDeliveryRequest
	if in.Decision == api.MessageQuestionAnswerDecision {
		mode, root := string(in.Mode), ""
		if mode == "direct" && slices.Contains(controls.AvailableModes, "direct") {
			root = controls.CurrentRoot
		} else {
			mode = "queue"
		}
		if !slices.Contains(controls.AvailableModes, mode) {
			return review.QuestionDecision{}, errAnswerUnavailable
		}
		if len(files) > 0 {
			types, err := attachmentTypes(ctx, socket, target.Thread, controls.Epoch)
			if err != nil {
				return review.QuestionDecision{}, err
			}
			op := api.ReviewAttachmentOperation(mode, root, false)
			fits := func(op string) bool {
				return !slices.ContainsFunc(files, func(f api.ReviewAttachment) bool { return !slices.Contains(types[op], f.MediaType) })
			}
			if !fits(op) && mode == "direct" && root != "" && slices.Contains(controls.AvailableModes, "queue") {
				mode, op, root = "queue", "queue", ""
			}
			if !fits(op) {
				return review.QuestionDecision{}, managedworker.ErrAttachmentUnavailable
			}
			if !api.ReviewAttachmentFitsFrame(target.Foreground.Provider, op, files) {
				return review.QuestionDecision{}, review.ErrOversize
			}
			if err = g.reviews.BindMessageQuestionAttachments(socket, in.ActionID, group, in.Target, in.Epoch, target, controls.Epoch, files); err != nil {
				return review.QuestionDecision{}, err
			}
		}
		request = &api.ReviewDeliveryRequest{Author: composerActor(ctx, in.Composer), MessageQuestionID: group, SessionProtocol: api.ManagedSessionProtocol, Epoch: controls.Epoch, Target: target, Session: &target.Session, Mode: mode, ObservedRoot: root, Scope: "note", Segments: []api.ReviewSegment{{Text: &brief}}, Attachments: files}
	}
	return g.reviews.ReserveMessageQuestion(target.Session.Handle(), in.ActionID, in, offer, group, request)
}

func pendingMessageQuestion(awaiting api.Awaiting, group string) api.MessageQuestion {
	for _, q := range awaiting.MessageQuestions {
		if q.ID == group && q.Status == "" {
			return q
		}
	}
	return api.MessageQuestion{}
}

func (g *Gateway) messageQuestionReceipt(ctx context.Context, group, action, epoch string, d review.QuestionDecision, mayStart bool) (api.MessageQuestionReceipt, error) {
	out := api.MessageQuestionReceipt{QuestionID: group, ActionID: action, Epoch: epoch, State: api.MessageQuestionUnknown, WinnerActionID: d.ActionID}
	if d.ActionID == "" {
		return out, nil
	}
	if d.Decision == api.MessageQuestionDismissDecision {
		out.State = api.MessageQuestionDismissed
		return out, nil
	}
	receipt, err := g.currentReviewInput(ctx, d.ActionID, false)
	if errors.Is(err, review.ErrMissing) {
		if !mayStart {
			out.State = api.MessageQuestionClaimed
			return out, nil
		}
		frozen, e := g.reviews.UnstartedMessageQuestion(d.ActionID, d.Epoch)
		switch {
		case errors.Is(e, review.ErrMissing):
			// A concurrent submit may already own the ordinary claim.
			receipt, err = g.currentReviewInput(ctx, d.ActionID, false)
		case e != nil:
			return out, e
		default:
			// The durable reservation proves no worker contact; ClaimInput
			// arbitrates concurrent initial submissions and startup recovery.
			deliveryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
			defer cancel()
			receipt, err = g.submitReviewInput(deliveryCtx, d.ActionID, frozen.Input)
			if errors.Is(err, errManagedDestinationChanged) {
				receipt, err = g.reviews.DiscardInput(d.ActionID, frozen.Input)
			}
		}
	}
	if err != nil {
		return out, err
	}
	disposition := g.questionDelivery(d.GroupID, receipt)
	out.State, out.Reason = disposition.State, disposition.Reason
	out.ActualRoot, out.AcceptedItem = disposition.ActualRoot, disposition.AcceptedItem
	if out.State == api.MessageQuestionSent {
		for _, field := range d.Fields {
			out.Attachments = append(out.Attachments, field.Attachments...)
		}
	}
	return out, nil
}

// A queue edit keeps the ordinary action identity. The question refers only
// to the original answer, so its receiving item must also match that content.
func (g *Gateway) questionDelivery(group string, r api.ReviewReceipt) messageQuestionState {
	state := messageQuestionState{Reason: r.Reason, State: api.MessageQuestionUnknown}
	switch r.State {
	case "accepted", "steered":
		if r.ActualRoot != "" && r.AcceptedItem != "" {
			if r.Reason == "question_answer_edited" {
				state.State = api.MessageQuestionSuperseded
			} else {
				state.State, state.ActualRoot, state.AcceptedItem = api.MessageQuestionSent, r.ActualRoot, r.AcceptedItem
			}
		}
	case "queued", "claimed":
		state.State = api.MessageQuestionState(r.State)
		claim, _, err := g.reviews.Input(r.ActionID, false)
		if err != nil {
			state.State, state.Reason = api.MessageQuestionUnknown, "queue_contents_unconfirmed"
		} else if claim.QueueEditAttempted {
			edited, err := managedworker.QuestionQueueEdited(g.stateDir, claim.Socket, r, group)
			if err != nil {
				state.State, state.Reason = api.MessageQuestionUnknown, "queue_contents_unconfirmed"
			} else if edited {
				state.State, state.Reason = api.MessageQuestionSuperseded, "question_answer_edited"
			}
		}
	case "invalid", "failed", "refused", "interrupted", "conflict":
		state.State = api.MessageQuestionRefused
		if r.State == "interrupted" && (r.Reason == "queue_removed" || r.Reason == "queue_recalled") {
			state.State = api.MessageQuestionRemoved
		}
	}
	return state
}

// Finish only reservations for which the ordinary input store proves that
// dispatch never started. Once an execution claim exists, it is observation-only.
func (g *Gateway) recoverMessageQuestions(ctx context.Context) {
	decisions, err := g.reviews.UnstartedMessageQuestions()
	if err != nil {
		g.logger.Warn("Review.QuestionRecoveryFailed", "error", err)
		return
	}
	for _, decision := range decisions {
		if ctx.Err() != nil {
			return
		}
		if _, err = g.messageQuestionReceipt(ctx, decision.GroupID, decision.ActionID, decision.Epoch, decision, true); err != nil {
			g.logger.Warn("Review.QuestionRecoveryFailed", "action", decision.ActionID, "error", err)
		}
	}
}

// A question's native source and the gateway's answer can change independently.
type messageQuestionState struct {
	Action       string
	Turn         string
	State        api.MessageQuestionState
	ActualRoot   string
	AcceptedItem string
	Reason       string
	Answers      []api.ReviewQuestionAnswer
}
type messageQuestions map[string]messageQuestionState

func (g *Gateway) questionStates(ctx context.Context, target api.ReviewTarget, ids []string) (messageQuestions, error) {
	if target.Foreground.Provider != "Codex" {
		return nil, nil
	}
	decisions, err := g.reviews.MessageQuestionDecisions(target, ids)
	if err != nil {
		return nil, err
	}
	out := make(messageQuestions, len(decisions))
	for id, d := range decisions {
		m := messageQuestionState{State: api.MessageQuestionDismissed}
		if d.Decision == api.MessageQuestionAnswerDecision {
			m.State = api.MessageQuestionClaimed
			if r := d.Receipt; r != nil {
				if r.State == "queued" || r.State == "claimed" || r.State == "unknown" {
					// Only the original receiving operation can advance this receipt.
					proof, err := g.currentReviewInput(ctx, d.ActionID, false)
					if err == nil {
						r = &proof
					}
				}
				m = g.questionDelivery(id, *r)
			}
		}
		m.Action, m.Turn, m.Answers = d.ActionID, d.Offer.WorkID, d.Fields
		out[id] = m
	}
	return out, nil
}

func (m messageQuestions) project(q *api.ReviewInteraction) {
	if q != nil {
		if d, ok := m[q.ID]; ok {
			q.Status, q.Answers, q.AnswerRoot = string(d.State), d.Answers, d.ActualRoot
			if d.State == api.MessageQuestionRefused {
				q.AnswerUnavailableReason = strings.ReplaceAll(d.Reason, "_", " ")
			}
		}
	}
}

func (m messageQuestions) pending(offers []api.ReviewInteraction) []api.ReviewInteraction {
	return slices.DeleteFunc(offers, func(q api.ReviewInteraction) bool {
		_, closed := m[q.ID]
		return q.ResponseMode == "message" && closed
	})
}

func (m messageQuestions) folded(turn, item, action string) bool {
	for _, d := range m {
		if d.State == api.MessageQuestionSent && d.Turn == d.ActualRoot && d.ActualRoot == turn &&
			(action != "" && action == d.Action || item != "" && !strings.HasPrefix(d.AcceptedItem, "client:") && item == d.AcceptedItem) {
			return true
		}
	}
	return false
}

func (g *Gateway) currentQuestionOffers(ctx context.Context, t api.ReviewTarget, offers []api.ReviewInteraction) ([]api.ReviewInteraction, error) {
	var ids []string
	for _, q := range offers {
		if q.ResponseMode == "message" {
			ids = append(ids, q.ID)
		}
	}
	if len(ids) == 0 {
		return offers, nil
	}
	m, err := g.questionStates(ctx, t, ids)
	if err != nil {
		return nil, err
	}
	return m.pending(offers), nil
}

func (g *Gateway) currentAwaiting(ctx context.Context, target api.ReviewTarget, awaiting api.Awaiting) (api.Awaiting, error) {
	if len(awaiting.MessageQuestions) == 0 || target.Foreground.Provider != "Codex" {
		return awaiting, nil
	}
	if err := ctx.Err(); err != nil {
		return api.Awaiting{}, err
	}
	ids := make([]string, 0, len(awaiting.MessageQuestions))
	for _, q := range awaiting.MessageQuestions {
		ids = append(ids, q.ID)
	}
	decisions, err := g.reviews.MessageQuestionDecisions(target, ids)
	if err != nil {
		return api.Awaiting{}, err
	}
	awaiting.MessageQuestions = openMessageQuestions(awaiting.MessageQuestions, decisions)
	return awaiting, nil
}

func openMessageQuestions[V any](offers []api.MessageQuestion, decided map[string]V) []api.MessageQuestion {
	return slices.DeleteFunc(offers, func(q api.MessageQuestion) bool {
		_, closed := decided[q.ID]
		return closed
	})
}

func (g *Gateway) conversationQuestionPage(ctx context.Context, socket string, target api.ReviewTarget, in api.ReviewPageRequest) (managedworker.View, []api.ReviewWork, messageQuestions, error) {
	native := in
	before, old, _ := strings.Cut(in.Since, "~questions-")
	old, foldedBefore := strings.CutSuffix(old, ".folded")
	native.Since = before
	view, work, err := g.managedViewWithAutomation(ctx, socket, target, native)
	if err != nil || in.Kind != "conversation" || in.WorkID != "" || target.Foreground.Provider != "Codex" || view.SessionProtocol != api.ManagedSessionProtocol {
		return view, work, nil, err
	}
	target.Thread = view.Thread
	states, err := g.questionStates(ctx, target, nil)
	if err != nil {
		return view, nil, nil, err
	}
	revision := ""
	if len(states) > 0 {
		value, err := json.Marshal(states)
		if err != nil {
			return view, nil, nil, err
		}
		digest := sha256.Sum256(value)
		revision = hex.EncodeToString(digest[:])
	}
	// A retained native prefix counts even a folded echo. A host-only answer
	// can also change an old card while the provider is reporting no change.
	if in.Since != "" && ((old != revision && (view.Unchanged || view.BaseRevision != "")) || foldedBefore && view.RetainBlocks != nil && *view.RetainBlocks > 0) {
		native.Since, native.Delta = "", false
		view, work, err = g.managedViewWithAutomation(ctx, socket, target, native)
		if err != nil {
			return view, nil, nil, err
		}
		view.Reset = true
	}
	if view.BaseRevision != "" {
		view.BaseRevision = in.Since
	}
	for i := range view.Blocks {
		states.project(view.Blocks[i].MessageQuestion)
	}
	view.Awaiting.MessageQuestions = openMessageQuestions(view.Awaiting.MessageQuestions, states)
	// A direct lookup still returns the exact selected row even if the timeline
	// folds that answer back into its original question.
	folded := view.Unchanged && foldedBefore
	if in.Detail == nil && in.Seek == nil {
		beforeCount := len(view.Blocks)
		view.Blocks = slices.DeleteFunc(view.Blocks, func(b api.ReviewBlock) bool {
			return b.Source.ItemKind == "userMessage" && states.folded(b.Source.Turn, b.Source.Item, b.AuthoredAction)
		})
		folded = folded || len(view.Blocks) != beforeCount
	}
	if in.Latest && revision != "" && view.Revision != "" {
		view.Revision += "~questions-" + revision
		if folded {
			view.Revision += ".folded"
		}
	}
	return view, work, states, nil
}
