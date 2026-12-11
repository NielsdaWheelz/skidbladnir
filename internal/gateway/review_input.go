package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

const workerProtocolUnavailable = "matching managed session worker unavailable."

func (g *Gateway) reviewActor(ctx context.Context, t sessions.TerminalTarget) (sessions.Session, api.ReviewTarget, error) {
	session, err := g.sessions.ResolveTerminal(ctx, t)
	if err != nil {
		return session, api.ReviewTarget{}, err
	}
	target, err := g.agents.ReviewTarget(g.machine.String(), session)
	return session, target, err
}

func (g *Gateway) conversationActor(ctx context.Context, thread string) (sessions.Session, api.ReviewTarget, error) {
	session, err := g.sessions.ResolveManaged(ctx, thread)
	if err != nil {
		return session, api.ReviewTarget{}, err
	}
	target, err := g.agents.ReviewTarget(g.machine.String(), session)
	return session, target, err
}

func (g *Gateway) reviewDestination(ctx context.Context, target api.Target) (sessions.Session, api.ReviewTarget, error) {
	if target.ConversationID != "" {
		return g.conversationActor(ctx, target.ConversationID)
	}
	return g.reviewActor(ctx, sessions.TerminalTarget{
		TmuxID: target.TmuxID, IdentityToken: target.IdentityToken, PaneID: target.PaneID, Root: target.Root,
	})
}

func readPromptOffer(ctx context.Context, socket, thread, epoch string, item api.ReviewBindingItem) (managedworker.Response, error) {
	selected, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "prompt-offer", Thread: thread, Epoch: epoch, WorkID: item.Turn, TargetID: item.Item})
	if err != nil {
		return selected, err
	}
	if selected.State != "ready" || selected.Thread != thread || selected.Epoch != epoch || selected.Prompt == nil || *selected.Prompt != item {
		return selected, review.ErrStale
	}
	return selected, nil
}

func (g *Gateway) reviewInput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("a")
	if r.Method == http.MethodGet {
		receipt, err := g.currentReviewInput(r.Context(), id, false)
		if errors.Is(err, review.ErrMissing) {
			receipt, err = g.observeUsageRetry(r.Context(), id)
		}
		reviewResult(w, receipt, err)
		return
	}
	g.putReviewInput(w, r, id, false)
}

func (g *Gateway) discardReviewInput(w http.ResponseWriter, r *http.Request) {
	g.putReviewInput(w, r, r.PathValue("a"), true)
}

func (g *Gateway) putReviewInput(w http.ResponseWriter, r *http.Request, id string, discard bool) {
	input, ok := decodeJSON[api.ReviewInput](w, r)
	if !ok {
		return
	}
	if input.Target.Session.Machine != g.machine.String() {
		writeError(w, errorMachineIdentityMismatch)
		return
	}
	// Managed messages must go through the home reservation.
	if input.Author != nil || input.MCPAppSource != "" || input.Automatic != "" || len(input.OutputSchema) != 0 || input.OrchestrationStop != "" || input.Action == nil && input.Scope != "child" || discard && input.Action != nil {
		reviewError(w, review.ErrInvalid)
		return
	}
	if input.SessionProtocol != api.ManagedSessionProtocol {
		reviewError(w, managedworker.ErrSessionProtocol)
		return
	}
	if discard && input.Scope == "child" {
		if _, err := g.managedActor(r.Context(), input.Target); err != nil {
			reviewError(w, err)
			return
		}
	}
	if discard {
		receipt, err := g.reviews.DiscardInput(id, input)
		reviewResult(w, receipt, err)
		return
	}
	receipt, err := g.submitReviewInput(r.Context(), id, input)
	if err == nil {
		err = reviewInputWriteError(receipt)
	}
	if err != nil && !errors.Is(err, review.ErrInvalid) && !errors.Is(err, review.ErrStale) && !errors.Is(err, review.ErrOversize) &&
		!errors.Is(err, managedworker.ErrPassageProtocol) && !errors.Is(err, managedworker.ErrSessionProtocol) {
		w.(*trackedResponseWriter).dispatch = "unknown"
	}
	reviewResult(w, receipt, err)
}

func reviewInputWriteError(receipt api.ReviewReceipt) error {
	switch receipt.State {
	case "invalid":
		return review.ErrInvalid
	case "conflict":
		if receipt.Reason == workerProtocolUnavailable {
			return managedworker.ErrSessionProtocol
		}
		return review.ErrStale
	}
	return nil
}

func (g *Gateway) submitReviewInput(ctx context.Context, id string, input api.ReviewInput, source ...api.ReviewSegment) (api.ReviewReceipt, error) {
	if input.SessionProtocol != api.ManagedSessionProtocol {
		return api.ReviewReceipt{}, managedworker.ErrSessionProtocol
	}
	switch err := g.reviews.ReplayInput(id, input); {
	case err == nil:
		return g.currentReviewInput(ctx, id, false)
	case !errors.Is(err, review.ErrMissing):
		return api.ReviewReceipt{}, err
	}
	socket, err := g.managedActor(ctx, input.Target)
	if err != nil {
		return api.ReviewReceipt{}, err
	}
	if input.FreshContext || input.CompactCommand || input.GoalCommand || len(input.PullRequests) != 0 || len(input.ReviewComments) != 0 {
		version, err := managedworker.ReviewCompositionTarget(ctx, socket, input.Target.Thread, input.Epoch)
		if err != nil || len(input.ReviewComments) != 0 && version.ComposerCodeQuotes != api.ReviewCodeQuoteCapability ||
			len(input.PullRequests) != 0 && version.ComposerPullRequests != api.ReviewPullRequestsCapability || input.FreshContext && version.FreshContext != api.ReviewFreshContextCapability ||
			input.CompactCommand && version.ComposerCompaction != api.ReviewComposerCompactionCapability ||
			input.GoalCommand && version.ComposerGoal != api.ReviewComposerGoalCapability {
			return api.ReviewReceipt{}, managedworker.ErrSessionProtocol
		}
	}
	var offsets [][2]int
	if len(input.ReviewComments) != 0 {
		offsets, err = review.QueueSegmentOffsets(source, input.Payload)
		if err != nil {
			return api.ReviewReceipt{}, err
		}
		// A main queue holds its own frozen structured editor.
		if input.Scope == "main" {
			source = nil
		}
	}
	receipt, owned, err := g.reviews.ClaimInput(id, input)
	if err != nil {
		return receipt, err
	}
	if !owned {
		return g.currentReviewInput(ctx, id, false)
	}
	// Once the claim commits, finish this single bounded call even if the client leaves.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if current, err := g.resolveManagedActor(ctx, input.Target); err != nil || current != socket {
		receipt.State, receipt.Reason = "conflict", "the destination writer changed"
		return g.reviews.FinishInput(receipt)
	}
	return g.submitWorkerReviewInput(ctx, socket, input, receipt, source, offsets)
}

// The execution claim and pane identity are established before reaching this socket.
func (g *Gateway) submitWorkerReviewInput(ctx context.Context, socket string, input api.ReviewInput, receipt api.ReviewReceipt, source []api.ReviewSegment, offsets [][2]int) (api.ReviewReceipt, error) {
	id, thread := receipt.ActionID, receipt.Target.Thread
	if action := input.Action; action != nil && (action.Operation == "thread.archive" || action.Operation == "thread.delete") {
		receipt.State, receipt.Reason = "refused", sessions.ErrAppLifecycleWriterLive.Error()
		return g.reviews.FinishInput(receipt)
	}
	if err := managedworker.CheckSessionProtocol(ctx, socket); err != nil {
		receipt.State, receipt.Reason = "conflict", workerProtocolUnavailable
		saved, saveErr := g.reviews.FinishInput(receipt)
		if saveErr != nil {
			return saved, saveErr
		}
		return saved, managedworker.ErrSessionProtocol
	}
	if err := g.reviews.BindWorker(id, socket); err != nil {
		receipt.State, receipt.Reason = "refused", "worker binding could not be saved."
		return g.reviews.FinishInput(receipt)
	}
	if input.SealedInput != nil {
		if err := g.verifyAsideInput(id, input, socket); err != nil {
			receipt.State, receipt.Reason = "refused", "sealed input unavailable or destination changed."
			return g.reviews.FinishInput(receipt)
		}
	}
	parts, refs := input.Attachments, input.ThreadReferences
	operation := api.ReviewAttachmentOperation(input.Mode, input.ObservedRoot, input.FreshContext)
	if a := input.Action; a != nil && a.Operation == "queue.edit" {
		edit, _ := a.QueueEdit() // validated when claiming this input
		parts, refs, operation = edit.Attachments, edit.ThreadReferences, "queue"
	}
	if err := g.verifyInputAttachments(ctx, socket, id, input.Target, input.Epoch, operation, parts, input.MessageQuestionID); err != nil {
		receipt.State, receipt.Reason = "conflict", "sealed attachments unavailable or destination changed."
		return g.reviews.FinishInput(receipt)
	}
	if len(refs) != 0 {
		controls, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
		if err != nil || !threadReferenceScope(controls, thread, input.Epoch) || controls.EnvironmentID != input.Target.Session.Machine || !g.verifyThreadReferences(ctx, input.Target, refs) {
			receipt.State, receipt.Reason = "conflict", "thread_reference_unavailable"
			return g.reviews.FinishInput(receipt)
		}
	}
	request := managedworker.Request{
		ExpectedWorkspace: input.ExpectedWorkspace,
		Author:            input.Author,
		MessageQuestionID: input.MessageQuestionID, MCPAppSource: input.MCPAppSource,
		OutputSchema: input.OutputSchema, Automatic: input.Automatic, ThreadReferences: input.ThreadReferences, VerifiedThreadReferences: refs,
		Interactive: input.Interactive && input.Target.Foreground.Provider == "Antigravity",
		WantResult:  input.WantResult, FreshContext: input.FreshContext, CompactBeforeSend: input.CompactBeforeSend, CompactCommand: input.CompactCommand, GoalCommand: input.GoalCommand, Op: "review-input", ActionID: id, Thread: thread,
		SessionProtocol: input.SessionProtocol, Digest: receipt.Digest,
		Mode: input.Mode, Brief: input.Payload, ObservedRoot: input.ObservedRoot,
		EditorRevision: input.EditorRevision, Scope: input.Scope, Epoch: input.Epoch,
		Home: input.Home, SealedInput: input.SealedInput,
		// An older worker rejects this top-level field rather than accepting
		// a sealed prompt while ignoring its nested file descriptors.
		SealedContextFiles: input.SealedInput != nil && len(input.SealedInput.Manifest.Files) != 0,
		Attachments:        input.Attachments, SourceSegments: source, SourceOffsets: offsets,
	}
	if input.Orchestration != nil {
		request.OrchestrationMode = input.Orchestration.Mode
		request.OrchestrationNotice = input.Orchestration.Notice != nil
		request.OrchestrationTaskReturn = request.OrchestrationNotice && input.Orchestration.Notice.TaskContinuation()
		caps := g.lifecycle.Identity()
		address := api.SavedAddress{Host: caps.Host, Enrollment: caps.Enrollment, Conversation: api.ReviewConversation{
			Provider: input.Target.Foreground.Provider, Account: input.Target.Account, Thread: input.Target.Thread,
		}}
		subject := api.InputSubject(address, input.Orchestration.Key)
		request.OrchestrationProvenance = &api.OrchestrationOrigin{Conversation: address, Sender: input.Orchestration.Origin, Input: &subject}
	}
	if action := input.Action; action != nil {
		request.Op, request.Operation, request.TargetID, request.Arguments = "review-action", action.Operation, action.TargetID, action.Arguments
		request.OrchestrationStop = input.OrchestrationStop != ""
	}
	if err := g.sessions.CheckConversationWriter(ctx, receipt.Target); err != nil {
		receipt.State, receipt.Reason = "conflict", "conversation writer could not be verified."
		return g.reviews.FinishInput(receipt)
	}
	if input.Action != nil && input.Action.Operation == "claude.memory.open" {
		return g.openClaudeMemoryEditor(ctx, socket, input, receipt)
	}
	if input.Action != nil && input.Action.Operation == api.ReviewWorkspaceEditorOperation {
		return g.openWorkspaceEditor(ctx, socket, input, receipt)
	}
	if input.Action != nil && workflowOperation(input.Action.Operation) {
		return g.applyWorkflow(ctx, socket, input, receipt)
	}
	if input.Action != nil && scheduleOperation(input.Action.Operation) {
		return g.applySchedule(ctx, socket, input, receipt)
	}
	if action := input.Action; action != nil && action.Operation == "message.edit" && string(action.Arguments["restoreFiles"]) == "true" {
		var turn string
		if json.Unmarshal(action.Arguments["turnId"], &turn) != nil || turn == "" {
			receipt.State, receipt.Reason = "invalid", "invalid_arguments"
			return g.reviews.FinishInput(receipt)
		}
		selected, e := readPromptOffer(ctx, socket, thread, input.Epoch, api.ReviewBindingItem{Turn: turn, Item: action.TargetID})
		if e != nil || selected.PromptEdit == nil || !selected.PromptEdit.RestoreFiles || selected.PromptCheckout == "" {
			receipt.State, receipt.Reason = "refused", "this prompt has no verified private worktree"
			return g.reviews.FinishInput(receipt)
		}
		release, e := g.sessions.PromptCheckoutLease(ctx, receipt.Target, selected.PromptCheckout)
		if e != nil {
			receipt.State, receipt.Reason = "refused", "the checkout is shared or a writer could not be verified"
			return g.reviews.FinishInput(receipt)
		}
		defer release()
		request.VerifiedCheckout = selected.PromptCheckout
	}
	var childStopErr error
	if input.Action != nil && input.Action.Operation == "work.stop" {
		childStopErr = g.bindParentStop(ctx, socket, input, id)
	}
	out, err := managedworker.Call(ctx, socket, request)
	var netErr *net.OpError
	switch {
	case errors.As(err, &netErr) && netErr.Op == "dial":
		receipt.State, receipt.Reason = "refused", "worker unavailable."
	case err != nil:
		// A lost socket answer can hide a durable provider receipt. Observe
		// the action without another mutation.
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		out, err = managedworker.Call(readCtx, socket, managedworker.Request{Op: "review-receipt", ActionID: id, Thread: thread})
		cancel()
		if err != nil {
			out = managedworker.Response{}
		}
		setWorkerReceipt(&receipt, out)
	default:
		setWorkerReceipt(&receipt, out)
	}
	if childStopErr != nil && receipt.State == "applied" {
		receipt.Reason = "native stop applied; delegated child stop unconfirmed"
	}
	saved, err := g.reviews.FinishInput(receipt)
	if err != nil {
		return saved, errors.Join(review.ErrDeliveryUnknown, err)
	}
	return saved, nil
}

func (g *Gateway) verifyReviewAttachments(ctx context.Context, socket, id string, target api.ReviewTarget, epoch, operation string, attachments []api.ReviewAttachment) error {
	return g.verifyInputAttachments(ctx, socket, id, target, epoch, operation, attachments, "")
}

func (g *Gateway) verifyInputAttachments(ctx context.Context, socket, id string, target api.ReviewTarget, epoch, operation string, attachments []api.ReviewAttachment, group string) error {
	if len(attachments) == 0 {
		return nil
	}
	types, err := attachmentTypes(ctx, socket, target.Thread, epoch)
	if err != nil {
		return err
	}
	for _, attachment := range attachments {
		if !slices.Contains(types[operation], attachment.MediaType) {
			return managedworker.ErrAttachmentUnavailable
		}
	}
	if group != "" {
		return g.reviews.VerifyQuestionAttachments(socket, id, target, epoch, group, attachments)
	}
	return g.reviews.VerifyAttachments(socket, id, target, epoch, attachments)
}

// A read after gateway restart can recover an authoritative worker receipt.
// It never issues another input operation.
func (g *Gateway) currentReviewInput(ctx context.Context, id string, requireResult bool) (api.ReviewReceipt, error) {
	claim, active, err := g.reviews.Input(id, requireResult)
	receipt := claim.Receipt
	if err != nil || active {
		return receipt, err
	}
	if claim.Mode == "action" && (receipt.State == "claimed" || receipt.State == "unknown") {
		if effect, ok, err := g.schedules.Receipt(id); err != nil {
			return receipt, err
		} else if ok && effect.Digest == receipt.Digest {
			if effect.State == "unknown" && (effect.Operation == "start" || effect.Operation == "cancel" || effect.Operation == "answer") {
				confirmed, run := g.workflows.Receipt(ctx, effect.Operation, id, strings.TrimPrefix(effect.Target, runPrefix))
				if confirmed {
					effect.NativeID, effect.State, effect.Reason = effect.Target, "applied", ""
					if effect.Operation == "start" {
						effect.NativeID = runPrefix + run
					}
					if err := g.schedules.Record(id, effect); err != nil {
						return receipt, err
					}
				}
			}
			receipt.State, receipt.Reason, receipt.NativeID = effect.State, effect.Reason, effect.NativeID
			return g.reviews.FinishInput(receipt)
		}
	}
	if receipt.Epoch == "" {
		// Settle an old native insert claim without touching its terminal.
		if claim.Mode == "insert" && receipt.State == "claimed" {
			receipt.State, receipt.Reason = "unknown", "delivery unknown. inspect the destination."
			return g.reviews.FinishInput(receipt)
		}
		return receipt, nil
	}
	if receipt.State != "claimed" && receipt.State != "queued" && (receipt.State != "unknown" || claim.Socket == "") {
		return receipt, nil
	}
	if claim.Socket == "" {
		// A managed input cannot contact the worker before binding its socket.
		receipt.State, receipt.Reason = "refused", "worker was never contacted."
		return g.reviews.FinishInput(receipt)
	}
	t := receipt.Target
	actor, err := process.Observe(process.PID(t.Foreground.PID))
	if err != nil && !errors.Is(err, process.ErrProcessAbsent) {
		return receipt, err
	}
	var out managedworker.Response
	departed := errors.Is(err, process.ErrProcessAbsent) || string(actor.StartIdentity) != t.Foreground.StartIdentity
	if departed {
		out, err = managedworker.DepartedReceipt(g.stateDir, claim.Socket, id, t.Thread)
		if err == nil && (out.State == "unknown" || !workerReceiptMatches(receipt, out)) {
			// A resumed launch can prove the prior item's association from history.
			// This observation has no dispatch authority.
			readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			session, actual, observeErr := g.reviewDestination(readCtx, t.Address())
			if observeErr == nil && session.Agent != nil && session.Agent.WorkerSocket == claim.Socket &&
				actual.Account == t.Account && actual.Foreground.Provider == t.Foreground.Provider {
				resumed, observeErr := managedworker.Call(readCtx, claim.Socket, managedworker.Request{
					Op: "review-receipt", ActionID: id, Thread: t.Thread,
				})
				if observeErr == nil && workerReceiptMatches(receipt, resumed) {
					out = resumed
				}
			}
			cancel()
		}
	} else {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		out, err = managedworker.Call(ctx, claim.Socket, managedworker.Request{Op: "review-receipt", ActionID: id, Thread: t.Thread})
	}
	if ctx.Err() != nil || !departed && (err != nil || !workerReceiptMatches(receipt, out)) {
		return receipt, nil
	}
	if err != nil || !workerReceiptMatches(receipt, out) || out.State == "queued" && departed || out.State == "unknown" || out.Reason == "parent_archive_pending" {
		disposition, e := g.sessions.ArchivedOrSettledInput(ctx, t.Thread, claim.Socket, id)
		if e == nil && (disposition.Reason == "conversation_archived" || disposition.Reason == "conversation_deleted") && disposition.Digest == receipt.Digest && disposition.Epoch == receipt.Epoch && disposition.Root == "" {
			receipt.State, receipt.Reason = "interrupted", "cancelled_before_dispatch_by_archive"
			if disposition.Reason == "conversation_deleted" {
				receipt.Reason = "cancelled_before_dispatch_by_delete"
			}
			return g.reviews.FinishInput(receipt)
		}
		if e == nil && disposition.Reason == "conversation_settled" && workerReceiptMatches(receipt, out) && out.State == "queued" {
			out.State, out.Reason = "refused", disposition.Reason
		}
	}
	if err != nil || !workerReceiptMatches(receipt, out) {
		if receipt.State != "claimed" {
			return receipt, nil
		}
		out = managedworker.Response{}
	}
	setWorkerReceipt(&receipt, out)
	return g.reviews.FinishInput(receipt)
}

func workerReceiptMatches(receipt api.ReviewReceipt, out managedworker.Response) bool {
	return api.ValidUUID(receipt.Epoch) && api.ValidSHA256(receipt.Digest) &&
		out.ActionID == receipt.ActionID && out.Digest == receipt.Digest &&
		(out.DispatchEpoch == "" || api.ValidUUID(out.DispatchEpoch)) &&
		(receipt.DispatchEpoch == "" || out.DispatchEpoch == receipt.DispatchEpoch) &&
		out.Thread == receipt.Target.Thread && out.Epoch == receipt.Epoch
}

func setWorkerReceipt(receipt *api.ReviewReceipt, out managedworker.Response) {
	if workerReceiptMatches(*receipt, out) {
		receipt.DispatchEpoch = out.DispatchEpoch
		if receipt.NativeID == "" && out.NativeID != "" {
			receipt.NativeID = out.NativeID
		}
		if receipt.SavedForkRoot == "" && api.ValidUUID(out.SavedForkRoot) && out.SavedForkRoot != receipt.Target.Thread {
			receipt.SavedForkRoot = out.SavedForkRoot
		}
		switch out.State {
		case "claimed":
			// A read during queue drain still proves custody.
			if receipt.State != "queued" || out.DispatchEpoch != "" {
				receipt.State = "claimed"
			}
			return
		case "unknown":
			receipt.State, receipt.Reason = out.State, out.Reason
			return
		case "accepted", "steered", "queued", "refused", "invalid", "conflict", "applied", "failed", "interrupted":
			receipt.State, receipt.ActualRoot, receipt.AcceptedItem, receipt.Reason = out.State, out.ActualRoot, out.AcceptedItem, out.Reason
			receipt.NativeID = out.NativeID
			if out.State == "refused" {
				switch out.Reason {
				case "target_changed", "editor_changed", "turn_changed", "turn_ended":
					receipt.State = "conflict"
				}
			}
			return
		}
	}
	receipt.State, receipt.ActualRoot, receipt.AcceptedItem, receipt.Reason = "unknown", "", "", "delivery unknown. inspect the destination."
}
