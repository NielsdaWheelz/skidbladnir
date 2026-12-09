package review

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

var (
	ErrDeliveryUnknown = errors.New("delivery unknown. inspect the destination.")
	ErrSessionUsage    = errors.New("read allowance through the selected account usage panel")
	ErrFeedbackConsent = errors.New("open the feedback control and review what will be shared")
	ErrGoalResult      = errors.New("goal commands return a control receipt. observe the original action id")
)

func validTarget(t api.ReviewTarget) bool {
	paneBound := t.Session.ConversationID == "" && tmux.ValidID(t.PaneID, '%')
	conversationBound := t.Session.ConversationID != "" && t.Thread == t.Session.ConversationID && t.PaneID == ""
	return sessions.ValidSessionRef(t.Session) && (paneBound || conversationBound) &&
		api.ValidPeerForeground(t.Foreground) && t.Profile != "" && t.Account != "" &&
		len(t.Profile) <= 32 && len(t.Account) <= 256 && len(t.Thread) <= 256
}

func validateInput(input api.ReviewInput) error {
	if cwd := input.ExpectedWorkspace; cwd != "" && (!filepath.IsAbs(cwd) || filepath.Clean(cwd) != cwd ||
		len(cwd) > 4096 || strings.ContainsRune(cwd, 0) || input.Mode != "direct" || input.Scope != "note" ||
		input.Action != nil || input.SealedInput != nil || input.Orchestration != nil || input.Automatic != "" ||
		input.CompactCommand || input.GoalCommand || input.CompactBeforeSend != "" || input.FreshContext) {
		return ErrInvalid
	}
	if input.OrchestrationStop != "" && (input.Action == nil ||
		input.Action.Operation != "queue.remove" && input.Action.Operation != "work.stop" && input.Action.Operation != "session.interrupt") {
		return ErrInvalid
	}
	if exact := input.Orchestration; exact != nil {
		if !exact.Key.Valid() || input.Scope != "note" || input.WantResult != (exact.Notice == nil || exact.Notice.TaskContinuation()) || input.Target.Session.ConversationID == "" ||
			input.Automatic != "" || input.Action != nil || input.MessageQuestionID != "" || input.Interactive ||
			exact.Return && exact.Origin == nil || exact.Origin != nil && !exact.Origin.Valid() {
			return ErrInvalid
		}
		if exact.Origin != nil && exact.Notice == nil {
			if !api.ValidUUID(string(exact.OriginIncarnation)) {
				return ErrInvalid
			}
		} else if exact.OriginIncarnation != "" {
			return ErrInvalid
		}
		if exact.Notice != nil {
			_, dest := exact.Notice.Route()
			if exact.Notice.Kind() == "" || exact.Return || exact.Mode != api.OrchestrationIndependent || dest.Host != input.Target.Session.Machine || dest.Conversation.Thread != input.Target.Thread || dest.Conversation.Account != input.Target.Account || dest.Conversation.Provider != input.Target.Foreground.Provider || input.Payload != exact.Notice.Text() {
				return ErrInvalid
			}
		}
		switch exact.Mode {
		case api.OrchestrationIndependent:
			if input.Mode != "queue" || input.ObservedRoot != "" {
				return ErrInvalid
			}
		case api.OrchestrationSteer:
			if input.Mode != "direct" || !api.ValidReviewWorkID(input.ObservedRoot) || input.FreshContext ||
				input.CompactBeforeSend != "" || input.CompactCommand || input.GoalCommand {
				return ErrInvalid
			}
		default:
			return ErrInvalid
		}
	}
	if len(input.ReviewComments) > 0 {
		if input.MCPAppSource != "" || input.Action != nil || input.Automatic != "" || input.CompactCommand || input.GoalCommand {
			return ErrInvalid
		}
		end := 0
		for _, quote := range input.ReviewComments {
			if !quote.ReviewComment.Valid() || quote.Offset < end || quote.End <= quote.Offset || quote.End > len(input.Payload) ||
				input.Payload[quote.Offset:quote.End] != quote.ReviewComment.Prompt() {
				return ErrInvalid
			}
			end = quote.End
		}
	}
	if input.MCPAppSource != "" && (!api.ValidSHA256(input.MCPAppSource) || input.Scope != "note" || input.Mode != "queue" || input.Action != nil || input.GoalCommand || input.CompactCommand || input.Automatic != "" || input.SealedInput != nil || len(input.Attachments) != 0 || len(input.ThreadReferences) != 0 || len(input.PullRequests) != 0 || input.FreshContext || input.CompactBeforeSend != "") {
		return ErrInvalid
	}

	if input.GoalCommand && (!api.IsGoalCommand(input.Payload) || input.FreshContext || input.CompactBeforeSend != "" || input.Action != nil || input.SealedInput != nil || input.Automatic != "" || len(input.OutputSchema) != 0 || len(input.Attachments) != 0 || len(input.ThreadReferences) != 0) {
		return ErrInvalid
	}
	if len(input.PullRequests) > 0 {
		if input.Action != nil || input.Automatic != "" || input.CompactCommand || input.GoalCommand {
			return ErrInvalid
		}
		priorEnd := 0
		for _, item := range input.PullRequests {
			if !item.PullRequest.Valid() || item.Offset < priorEnd || item.End <= item.Offset || item.End > len(input.Payload) || input.Payload[item.Offset:item.End] != item.PullRequest.Prompt() {
				return ErrInvalid
			}
			priorEnd = item.End
		}
	}

	if input.CompactCommand {
		if !api.IsCompactCommand(input.Payload) || input.FreshContext || input.Action != nil || input.SealedInput != nil || input.Automatic != "" ||
			len(input.OutputSchema) != 0 || len(input.Attachments) != 0 || len(input.ThreadReferences) != 0 || input.CompactBeforeSend != "" {
			return ErrInvalid
		}
	}
	if input.CompactBeforeSend != "" && (!api.ValidUUID(input.CompactBeforeSend) ||
		input.Target.Foreground.Provider != "Claude" || input.Action != nil || input.SealedInput != nil ||
		input.FreshContext || input.Automatic != "" || input.ObservedRoot != "" ||
		input.Scope != "main" && input.Scope != "note") {
		return ErrInvalid
	}
	if len(input.OutputSchema) != 0 && (input.Automatic != "workflow" || input.Mode != "queue" || input.Scope != "note" || !input.WantResult || !json.Valid(input.OutputSchema) || input.OutputSchema[0] != '{') {
		return ErrInvalid
	}
	if input.FreshContext && (input.Action != nil || input.SealedInput != nil || input.Scope != "main" && input.Scope != "note") {
		return ErrInvalid
	}
	if len(input.ThreadReferences) != 0 && (input.Action != nil || input.SealedInput != nil ||
		input.Scope != "main" && input.Scope != "note" || !api.ValidReviewThreadReferences(input.Payload, input.ThreadReferences)) {
		return ErrInvalid
	}
	if !validTarget(input.Target) || len(input.ObservedRoot) > 256 {
		return ErrInvalid
	}
	if input.SessionProtocol != api.ManagedSessionProtocol || !api.ValidUUID(input.Epoch) || input.Target.Thread == "" {
		return ErrInvalid
	}
	if len(input.Attachments) != 0 {
		if input.Action != nil || input.SealedInput != nil || input.Scope != "main" && input.Scope != "note" {
			return ErrInvalid
		}
		if err := ValidateAttachments(input.Target.Foreground.Provider, input.Attachments); err != nil {
			return err
		}
		op := api.ReviewAttachmentOperation(input.Mode, input.ObservedRoot, input.FreshContext)
		if !api.ReviewAttachmentFitsFrame(input.Target.Foreground.Provider, op, input.Attachments) {
			return ErrOversize
		}
	}
	if action := input.Action; action != nil {
		if input.Scope != "" || input.Mode != "" || input.Home != "" || input.Payload != "" ||
			input.ObservedRoot != "" || input.EditorRevision != 0 || input.SealedInput != nil || input.WantResult ||
			len(action.Operation) == 0 || len(action.Operation) > 64 ||
			strings.Trim(action.Operation, "abcdefghijklmnopqrstuvwxyz0123456789-_.") != "" ||
			len(action.TargetID) > 256 || strings.ContainsRune(action.TargetID, 0) {
			return ErrInvalid
		}
		encoded, err := api.EncodeJSON(input)
		if err != nil {
			return ErrInvalid
		}
		limit := api.RequestBodyLimit
		switch action.Operation {
		case "queue.edit":
			edit, err := action.QueueEdit()
			if err != nil {
				return ErrInvalid
			}
			if err := ValidateAttachments(input.Target.Foreground.Provider, edit.Attachments); err != nil {
				return err
			}
			if !api.ValidPromptText(edit.Text) {
				return ErrOversize
			}
			limit = api.PromptWireLimit
		}
		if len(encoded) > limit {
			return ErrOversize
		}
		return nil
	}
	if input.SealedInput != nil {
		if input.Scope != "child" || !ValidSealedInput(input) {
			return ErrInvalid
		}
	} else if input.Scope == "child" || input.Payload == "" && len(input.Attachments) == 0 || strings.ContainsRune(input.Payload, 0) {
		return ErrInvalid
	}
	switch input.Scope {
	case "main":
		if input.EditorRevision <= 0 ||
			!api.ValidSessionHandle(input.Home) || input.Home != input.Target.Session.Handle() {
			return ErrInvalid
		}
	case "note":
		if input.EditorRevision != 0 ||
			!api.ValidSessionHandle(input.Home) || input.Home != input.Target.Session.Handle() {
			return ErrInvalid
		}
	case "child":
		if input.Home != "" {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	switch input.Mode {
	case "direct", "queue":
		if input.Scope != "main" && input.EditorRevision != 0 {
			return ErrInvalid
		}
	default:
		return ErrInvalid
	}
	if input.Automatic == api.WorktreeContinuation {
		if input.Scope != "note" || input.Mode != "queue" || input.WantResult || input.FreshContext || input.ObservedRoot != "" || len(input.Attachments) != 0 || len(input.ThreadReferences) != 0 || !api.ValidWorktreeContinuation(input.Payload) {
			return ErrInvalid
		}
		return nil
	}
	limit := api.RequestBodyLimit
	if input.Automatic == "" && (input.Scope == "main" || input.Scope == "note") {
		if api.TrimPromptText(input.Payload) == "" && len(input.Attachments) == 0 {
			return ErrInvalid
		}
		if !api.ValidPromptText(input.Payload) {
			return ErrOversize
		}
		limit = api.PromptWireLimit
	} else if len(input.Payload) > api.ReviewTextLimit {
		return ErrOversize
	}
	b, _ := api.EncodeJSON(input)
	if len(b) > limit {
		return ErrOversize
	}
	return nil
}

func (c *collection) reservation(id string) *reservation {
	for i := range c.Deliveries {
		if c.Deliveries[i].Delivery.ID == id {
			return &c.Deliveries[i]
		}
	}
	return nil
}

// One action UUID can name one home reservation, including after review deletion.
func (d *document) reserved(id string) bool {
	if d.frozen(id) {
		return true
	}
	if _, ok := d.Questions[id]; ok {
		return true
	}
	if _, ok := d.Inputs[id]; ok {
		return true
	}
	if _, ok := d.Retired[id]; ok {
		return true
	}
	for _, c := range d.Reviews {
		if c.reservation(id) != nil || c.Asides[id] != nil {
			return true
		}
		for _, a := range c.Asides {
			if a.turn(id) != nil {
				return true
			}
		}
	}
	return false
}

// BindWorkflowStart freezes the authenticated step before opening a destination.
// The native input receipt binds later, after the worker and its epoch are known.
func (s *Store) BindWorkflowStart(id string, source api.ReviewWorkflowSource) error {
	return s.read(func(d *document) error {
		if d.frozen(id) {
			return ErrStale
		}
		if _, ok := d.Questions[id]; ok {
			return ErrStale
		}
		if stored, exists := d.WorkflowStarts[id]; exists {
			if stored != source {
				return ErrStale
			}
			return nil
		}
		if d.WorkflowStarts == nil {
			d.WorkflowStarts = make(map[string]api.ReviewWorkflowSource)
		}
		d.WorkflowStarts[id] = source
		return s.write(d)
	})
}

// Reserve freezes the editor segments and exact destination before any effect.
func (s *Store) Reserve(handle, id string, req api.ReviewDeliveryRequest) (out api.ReviewDelivery, err error) {
	if req.MessageQuestionID != "" {
		return out, ErrInvalid
	}
	pending, err := prepareDelivery(handle, id, req)
	if err != nil {
		return out, err
	}
	err = s.editCollection(handle, req.Session, func(d *document, c *collection) error {
		out, err = d.reserveDelivery(c, pending)
		return err
	})
	return
}

func prepareDelivery(handle, id string, req api.ReviewDeliveryRequest) (out reservation, err error) {
	if !api.ValidUUID(id) || (req.Scope != "main" && req.Scope != "note") ||
		req.Session == nil || *req.Session != req.Target.Session ||
		req.Orchestration != nil && (req.Orchestration.Key.ID != id || req.OrchestrationClaimant == "") ||
		req.LaunchFirst != (api.OperationKey{}) && (!req.LaunchFirst.Valid() || req.Orchestration == nil || api.ManagedLaunchInputKey(req.LaunchFirst) != req.Orchestration.Key) {
		return out, ErrInvalid
	}
	var rendered renderedPrompt
	if req.Automatic == api.WorktreeContinuation {
		if len(req.Segments) != 1 || req.Segments[0].Text == nil || req.Segments[0].Citation != nil || req.Segments[0].PullRequest != nil || req.Segments[0].ReviewComment != nil {
			return out, ErrInvalid
		}
		rendered.text = *req.Segments[0].Text
	} else if rendered, err = renderSegments(req.Segments); err != nil {
		return out, err
	}
	text, markers, pulls, comments := rendered.text, rendered.markers, rendered.pulls, rendered.comments
	if req.Automatic == "" && len(markers) == 0 && len(pulls) == 0 && len(comments) == 0 {
		text = api.FitPromptText(text)
	}
	author := req.Author
	switch req.Automatic {
	case "schedule":
		author = &api.ReviewActor{Kind: "author", Name: "scheduler"}
	case "workflow":
		author = &api.ReviewActor{Kind: "author", Name: "workflow"}
	case api.WorktreeContinuation:
		author = &api.ReviewActor{Kind: "author", Name: "worktree handoff"}
	case "pull-request-watch":
		author = &api.ReviewActor{Kind: "author", Name: "pull request watch"}
	}
	input := api.ReviewInput{
		ExpectedWorkspace: req.ExpectedWorkspace,
		Orchestration:     req.Orchestration,
		Author:            author,
		ReviewComments:    comments,
		MCPAppSource:      req.MCPAppSource,
		MessageQuestionID: req.MessageQuestionID,
		PullRequests:      pulls,
		CompactBeforeSend: req.CompactBeforeSend,
		CompactCommand:    req.CompactCommand,
		GoalCommand:       req.GoalCommand,
		Interactive:       req.Interactive,
		OutputSchema:      req.OutputSchema,
		Automatic:         req.Automatic,
		ThreadReferences:  req.ThreadReferences,
		SessionProtocol:   req.SessionProtocol, WantResult: req.WantResult, FreshContext: req.FreshContext, Attachments: req.Attachments,
		Target: req.Target, Mode: req.Mode, ObservedRoot: req.ObservedRoot, EditorRevision: req.EditorRevision,
		Payload: text, Scope: req.Scope, Epoch: req.Epoch, Home: handle,
	}
	plain := len(pulls) == 0 && len(comments) == 0 && len(markers) == 0 && len(req.Attachments) == 0 && len(req.ThreadReferences) == 0 &&
		len(req.OutputSchema) == 0 && req.Automatic == "" && req.MCPAppSource == "" && req.MessageQuestionID == ""
	if plain {
		if strings.EqualFold(api.TrimPromptText(text), "/usage-limits") {
			return out, ErrSessionUsage
		}
		if _, feedback := api.ComposerFeedbackReason(text); feedback && req.Target.Foreground.Provider == "Codex" {
			return out, ErrFeedbackConsent
		}
		if req.GoalCommand && req.WantResult {
			return out, ErrGoalResult
		}
	}
	if req.CompactCommand != (plain && api.IsCompactCommand(text)) || req.GoalCommand != (plain && api.IsGoalCommand(text)) {
		return out, ErrInvalid
	}
	var citations []api.ReviewCitation
	for _, segment := range req.Segments {
		if citation := segment.Citation; citation != nil {
			citations = append(citations, *citation)
		}
	}
	delivery := api.ReviewDelivery{LaunchFirst: req.LaunchFirst, OrchestrationClaimant: req.OrchestrationClaimant, WorkflowSource: req.WorkflowSource, ID: id, Input: input, Digest: digest(input), Citations: citations, Markers: markers}
	// A retry proves the original words, not its own account of their source.
	req.Composer, req.PeerOrigin = false, nil
	return reservation{RequestDigest: digest(req), Delivery: delivery}, nil
}

// reserveDelivery runs inside the home edit, so a question winner and its input
// become visible in the same document replacement.
func (d *document) reserveDelivery(c *collection, pending reservation) (api.ReviewDelivery, error) {
	delivery := pending.Delivery
	if d.frozen(delivery.ID) {
		return api.ReviewDelivery{}, ErrStale
	}
	if existing := c.reservation(delivery.ID); existing != nil {
		if existing.Delivery.LaunchFirst != delivery.LaunchFirst || existing.RequestDigest != pending.RequestDigest || existing.Delivery.OrchestrationClaimant != delivery.OrchestrationClaimant ||
			existing.Delivery.Input.MCPAppSource != delivery.Input.MCPAppSource ||
			existing.Delivery.Input.MessageQuestionID != delivery.Input.MessageQuestionID || existing.Delivery.WorkflowSource != delivery.WorkflowSource {
			return api.ReviewDelivery{}, ErrStale
		}
		return existing.Delivery, nil
	}
	if err := validateInput(delivery.Input); err != nil {
		return api.ReviewDelivery{}, err
	}
	if d.reserved(delivery.ID) {
		return api.ReviewDelivery{}, ErrStale
	}
	c.Deliveries = append(c.Deliveries, pending)
	d.changed(c)
	return delivery, nil
}

// DeliveryForWrite requires the frozen digest to match the current input schema.
func (s *Store) DeliveryForWrite(handle, id string) (api.ReviewDelivery, error) {
	out, err := s.delivery(handle, id, true)
	if err == nil && out.Digest != digest(out.Input) {
		return api.ReviewDelivery{}, ErrStale
	}
	return out, err
}

func (s *Store) Delivery(handle, id string) (api.ReviewDelivery, error) {
	return s.delivery(handle, id, false)
}

func (s *Store) delivery(handle, id string, writing bool) (out api.ReviewDelivery, err error) {
	err = s.read(func(d *document) error {
		if writing && d.frozen(id) {
			return ErrStale
		}
		c, err := d.collection(handle)
		if err != nil {
			return err
		}
		r := c.reservation(id)
		if r == nil {
			return ErrMissing
		}
		out = r.Delivery
		return nil
	})
	return
}

// The worker may enqueue a direct question answer if its steer target moves
// before provider contact. Ordinary direct sends retain their direct contract.
const directQuestion = "question-direct"

func canQueue(mode string) bool { return mode == "queue" || mode == directQuestion }

func receiptMode(input api.ReviewInput) string {
	if input.MessageQuestionID != "" && input.Mode == "direct" {
		return directQuestion
	}
	if input.Action != nil || input.GoalCommand {
		return "action"
	}
	if input.FreshContext || input.CompactBeforeSend != "" || input.CompactCommand {
		return "queue" // These start a distinct turn, including submissions made with enter.
	}
	return input.Mode
}

func planSavePath(input api.ReviewInput) string {
	var path string
	if input.Action != nil && input.Action.Operation == "plan.save" {
		_ = json.Unmarshal(input.Action.Arguments["path"], &path)
	}
	return path
}

func validReceipt(mode string, r api.ReviewReceipt, planPath string) bool {
	if planPath != "" && r.State == "applied" && r.NativeID != planPath {
		return false
	}
	if len(r.Reason) > 256 || len(r.ActualRoot) > 256 || len(r.AcceptedItem) > 256 ||
		len(r.NativeID) > 256 && (r.NativeID != planPath || len(r.NativeID) > 4096) ||
		(r.AcceptedItem != "" && r.State != "accepted" && r.State != "steered") {
		return false
	}
	if r.NativeID != "" && mode != "action" && !canQueue(mode) {
		return false
	}
	switch r.State {
	case "accepted":
		return (mode == "direct" || canQueue(mode)) && api.ValidUUID(r.Epoch) && r.ActualRoot != "" && r.AcceptedItem != ""
	case "steered":
		return (mode == "direct" || mode == directQuestion) && api.ValidUUID(r.Epoch) && r.ActualRoot != "" && r.AcceptedItem != ""
	case "queued":
		return (canQueue(mode) || mode == "action") && r.ActualRoot == ""
	case "claimed", "refused", "unknown":
		return r.ActualRoot == ""
	case "invalid", "conflict", "failed", "interrupted":
		return r.Epoch != "" && r.ActualRoot == ""
	case "applied":
		return mode == "action" && r.ActualRoot == "" && r.NativeID != ""
	default:
		return false
	}
}

func advance(previous *api.ReviewReceipt, next api.ReviewReceipt) bool {
	if previous == nil || *previous == next {
		return true
	}
	if previous.NativeID != "" && next.NativeID != previous.NativeID {
		return false
	}
	if previous.DispatchEpoch != "" && (next.DispatchEpoch != previous.DispatchEpoch || next.State == "queued") {
		return false
	}
	if previous.State == next.State {
		// A later read can identify the native request before its effect is known.
		return (next.State == "claimed" || next.State == "unknown") &&
			previous.Epoch != "" && previous.NativeID == "" && next.NativeID != ""
	}
	switch previous.State {
	case "claimed":
		return true
	case "queued":
		return next.State == "claimed" && api.ValidUUID(next.DispatchEpoch) ||
			next.State == "accepted" || next.State == "applied" || next.State == "refused" || next.State == "unknown" ||
			next.State == "failed" || next.State == "interrupted" || next.State == "conflict"
	case "unknown":
		return previous.Epoch != "" && next.State != "claimed"
	}
	return false
}

func (s *Store) Receipt(handle, id string, next api.ReviewReceipt) error {
	return s.editCollection(handle, nil, func(d *document, c *collection) error {
		r := c.reservation(id)
		if r == nil {
			return ErrMissing
		}
		a := &r.Delivery
		if next.ActionID != id || next.Target != a.Input.Target || next.Digest != a.Digest || next.Epoch != a.Input.Epoch {
			return ErrStale
		}
		if !validReceipt(receiptMode(a.Input), next, planSavePath(a.Input)) {
			return ErrInvalid
		}
		if !advance(a.Receipt, next) {
			// A slow observer can hold an older receipt for this same input.
			if next.State == "claimed" || next.State == "queued" {
				return nil
			}
			return ErrStale
		}
		if a.Receipt != nil && *a.Receipt == next {
			return nil
		}
		a.Receipt = &next
		d.changed(c)
		return nil
	})
}

// ClaimInput persists the digest before the sole admitted caller can contact the actor.
func (s *Store) ClaimInput(id string, input api.ReviewInput) (api.ReviewReceipt, bool, error) {
	return s.claimInput(id, input, false)
}

// ReplayInput observes an existing claim only if the caller supplied the same request.
func (s *Store) ReplayInput(id string, input api.ReviewInput) error {
	if !api.ValidUUID(id) || input.Target.Session.Machine != s.machine {
		return ErrInvalid
	}
	claim, _, err := s.Input(id, false)
	if errors.Is(err, ErrMissing) {
		if invalid := validateInput(input); invalid != nil {
			return invalid
		}
	}
	if err == nil && claim.Receipt.Digest != digest(input) {
		return ErrStale
	}
	return err
}

// DiscardInput fences an unclaimed send at the only machine that can dispatch it.
func (s *Store) DiscardInput(id string, input api.ReviewInput) (api.ReviewReceipt, error) {
	receipt, _, err := s.claimInput(id, input, true)
	return receipt, err
}

func (s *Store) claimInput(id string, input api.ReviewInput, discard bool) (out api.ReviewReceipt, owned bool, err error) {
	if !api.ValidUUID(id) || input.Target.Session.Machine != s.machine {
		return out, false, ErrInvalid
	}
	expected := digest(input)
	if input.Orchestration != nil && input.Orchestration.Key.ID != id {
		return out, false, ErrInvalid
	}
	owned, err = s.claim(id, s.dispatching, func(d *document) (bool, error) {
		if r, exists := d.Inputs[id]; exists {
			if r.Receipt.Digest != expected {
				return false, ErrStale
			}
			out = r.Receipt
			return false, nil
		}
		if err := validateInput(input); err != nil {
			return false, err
		}
		if question, exists := d.Questions[id]; exists {
			if question.Decision != "answer" || question.GroupID != input.MessageQuestionID || question.Handle != input.Home {
				return false, ErrStale
			}
		} else if input.MessageQuestionID != "" {
			return false, ErrStale
		}
		if input.Home != "" {
			c, err := d.collection(input.Home)
			if err != nil {
				return false, err
			}
			if reservation := c.reservation(id); reservation == nil || reservation.Delivery.Digest != expected {
				return false, ErrStale
			}
		} else if input.Scope != "child" && d.reserved(id) {
			return false, ErrStale
		}
		out = api.ReviewReceipt{ActionID: id, Target: input.Target, Digest: expected, Epoch: input.Epoch, State: "claimed"}
		if discard {
			out.State, out.Reason = "refused", "discarded before dispatch"
		}
		claim := InputClaim{ThreadReferences: input.ThreadReferences, Home: input.Home, Mode: receiptMode(input), Receipt: out, WantResult: input.WantResult,
			OrchestrationStop: input.OrchestrationStop, Orchestrated: input.Orchestration != nil}
		if a := input.Action; a != nil && a.Operation == "queue.edit" {
			edit, _ := a.QueueEdit()
			claim.QueueEditUpload = len(edit.Attachments) > 0
			// Mark the original claim before dispatch. The writer atomically selects
			// the effective references with the edit, including after a lost answer.
			if original, ok := d.Inputs[a.TargetID]; !discard && ok && canQueue(original.Mode) && original.Receipt.Target == input.Target {
				original.QueueEditAttempted = true
				d.Inputs[a.TargetID] = original
			}
		}
		claim.GoalClear = input.Action != nil && input.Action.Operation == "goal.clear"
		claim.PlanPath = planSavePath(input)
		if input.SealedInput != nil {
			claim.ContextAside = input.SealedInput.AsideID
			if context := input.SealedInput.Manifest; context.CitationSHA256 != "" {
				claim.ContextHome = &context.Destination.Supervisor
			}
		}
		d.Inputs[id] = claim
		return !discard, nil
	})
	return
}

// BindWorker records where to observe the worker before it can receive input.
// A changed tmux selection cannot retarget an observation of that action.
func (s *Store) BindWorker(id, socket string) error {
	return s.update(func(d *document) error {
		claim, ok := d.Inputs[id]
		if !ok || !s.dispatching[id] {
			return ErrStale
		}
		claim.Socket = socket
		d.Inputs[id] = claim
		return nil
	})
}

// Input returns the original claim and whether its dispatcher still owns the call.
func (s *Store) Input(id string, requireResult bool) (out InputClaim, active bool, err error) {
	err = s.read(func(d *document) error {
		claim, ok := d.Inputs[id]
		if !ok || requireResult && !claim.WantResult {
			return ErrMissing
		}
		if requireResult {
			s.resultRetirements = d.Retired
		}
		out, active = claim, s.dispatching[id]
		return nil
	})
	return
}

func (s *Store) FinishInput(next api.ReviewReceipt) (out api.ReviewReceipt, err error) {
	defer func() {
		s.mu.Lock()
		delete(s.dispatching, next.ActionID)
		s.mu.Unlock()
	}()
	var contextAside string
	err = s.update(func(d *document) error {
		claim, ok := d.Inputs[next.ActionID]
		contextAside = claim.ContextAside
		prev := claim.Receipt
		if !ok {
			return ErrMissing
		}
		if prev.Target != next.Target || prev.Digest != next.Digest || prev.Epoch != next.Epoch {
			return ErrStale
		}
		if next.State == "queued" && claim.GoalClear {
			next.Reason = api.ReviewGoalClearQueued
		}
		if !validReceipt(claim.Mode, next, claim.PlanPath) || next.Reason == api.ReviewGoalClearQueued && !claim.GoalClear {
			// The provider adapter could not prove the outcome it reported.
			next.State, next.ActualRoot, next.AcceptedItem, next.Reason = "unknown", "", "", "delivery unknown. inspect the destination."
			next.NativeID = ""
		}
		out = prev
		if advance(&prev, next) {
			claim.Receipt = next
			d.Inputs[next.ActionID] = claim
			out = next
		}
		return nil
	})
	if err == nil && contextAside != "" && (out.State == "accepted" || out.State == "refused") {
		s.cleanupStagedContext(next.ActionID, contextAside)
	}
	return
}

type BindingPending struct {
	Claim       InputClaim
	ObserveLive bool
}

// Bindings joins exact provider items with the home-owned citation manifest.
// An ambiguous item is omitted without hiding any of the other requested items.
func (s *Store) Bindings(query api.ReviewBindingQuery) (out api.ReviewBindingResponse, pending []BindingPending, err error) {
	if len(query.Account) == 0 || len(query.Account) > 256 || len(query.Thread) == 0 || len(query.Thread) > 256 ||
		(!strings.EqualFold(query.Provider, "codex") && !strings.EqualFold(query.Provider, "claude")) ||
		len(query.Items) > api.ReviewPageEntries || len(query.Actions) > api.ReviewPageEntries {
		return out, nil, ErrInvalid
	}
	items := make(map[api.ReviewBindingItem]bool, len(query.Items))
	turns := make(map[string]bool, len(query.Items))
	actions := make(map[string]bool, len(query.Actions))
	for _, item := range query.Items {
		if item.Turn == "" || len(item.Turn) > 256 || item.Item == "" || len(item.Item) > 256 || items[item] {
			return out, nil, ErrInvalid
		}
		// Older Codex histories retain the client input identity independently
		// of their positional transcript items. Only transcript items belong here.
		if strings.EqualFold(query.Provider, "codex") && strings.HasPrefix(item.Item, "client:") {
			return out, nil, ErrInvalid
		}
		items[item], turns[item.Turn] = true, true
	}
	for _, action := range query.Actions {
		if !api.ValidUUID(action) || actions[action] {
			return out, nil, ErrInvalid
		}
		actions[action] = true
	}
	out.Bindings = []api.ReviewBinding{}
	sameConversation := func(target api.ReviewTarget) bool {
		return target.Thread == query.Thread && target.Account == query.Account &&
			strings.EqualFold(target.Foreground.Provider, query.Provider)
	}
	err = s.read(func(d *document) error {
		bound := make(map[api.ReviewBindingItem]api.ReviewBinding, len(items))
		asides := make(map[api.ReviewBindingItem]api.ReviewBindingAside, len(items))
		owners := make(map[api.ReviewBindingItem]string, len(items))
		ambiguous := make(map[api.ReviewBindingItem]bool)
		claimItem := func(item api.ReviewBindingItem, action string) {
			if previous, ok := owners[item]; ok && previous != action {
				ambiguous[item] = true
			}
			owners[item] = action
		}
		bind := func(r *api.ReviewReceipt, citations []api.ReviewCitation, markers []int) {
			if r == nil || len(citations) == 0 || !sameConversation(r.Target) {
				return
			}
			item := api.ReviewBindingItem{Turn: r.ActualRoot, Item: r.AcceptedItem}
			if !items[item] {
				return
			}
			claimItem(item, r.ActionID)
			if claim := d.Inputs[r.ActionID]; claim.QueueEditAttempted {
				_, changed, err := managedworker.QueueSources(filepath.Dir(s.path), claim.Socket, *r)
				if err != nil || changed {
					return
				}
			}
			bound[item] = api.ReviewBinding{ReviewBindingItem: item, ActionID: r.ActionID, Citations: citations, Markers: markers}
		}
		for _, c := range d.Reviews {
			for _, entry := range c.Deliveries {
				del := entry.Delivery
				bind(del.Receipt, del.Citations, del.Markers)
			}
			for _, aside := range c.Asides {
				for _, turn := range aside.Turns {
					if turn.Citations != nil {
						bind(turn.Receipt, turn.Citations.Citations, turn.Citations.Markers)
					}
				}
			}
		}
		for _, claim := range d.Inputs {
			r := claim.Receipt
			if claim.ContextHome == nil && claim.Home == "" || !sameConversation(r.Target) {
				continue
			}
			item := api.ReviewBindingItem{Turn: r.ActualRoot, Item: r.AcceptedItem}
			if items[item] {
				claimItem(item, r.ActionID)
				if claim.ContextHome != nil && bound[item].ActionID != r.ActionID {
					asides[item] = api.ReviewBindingAside{Home: *claim.ContextHome, AsideID: claim.ContextAside, Receipt: r}
				}
			}
			if s.dispatching[r.ActionID] || claim.Socket == "" || r.Epoch == "" {
				continue
			}
			sameAction := actions[r.ActionID]
			switch r.State {
			case "claimed", "queued":
				if r.AcceptedItem == "" {
					pending = append(pending, BindingPending{Claim: claim, ObserveLive: sameAction || turns[r.ActualRoot]})
				}
			case "unknown":
				pending = append(pending, BindingPending{Claim: claim, ObserveLive: sameAction})
			}
			// The worker receipt may already be complete when a home settlement acknowledgement was lost.
			if items[item] && claim.Home != "" {
				if _, exists := bound[item]; !exists {
					pending = append(pending, BindingPending{Claim: claim})
				}
			}
		}
		for _, item := range query.Items {
			if ambiguous[item] {
				out.Conflicts = append(out.Conflicts, item)
				continue
			}
			if binding, ok := bound[item]; ok {
				out.Bindings = append(out.Bindings, binding)
			}
			if route, ok := asides[item]; ok {
				out.Asides = append(out.Asides, route)
			}
		}
		return nil
	})
	return
}
