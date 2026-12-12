package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

var errorReviewSourceOffline = apiError{api.Error{Code: "ReviewSourceOffline", Message: "source offline"}, http.StatusServiceUnavailable}

func validPageRequest(in api.ReviewPageRequest) bool {
	if q := in.CodeQuote; q != nil && (!q.Valid() ||
		in.Kind != "checkout" && in.Kind != "diff" && in.Kind != "workspace-file" && in.Kind != "workspace-diff" && in.Kind != "edits" ||
		in.FileRevision != "" || in.FileAssets != "" || in.FileDependency != "" || in.DiffBase == "list") {
		return false
	}
	t := in.Target
	if t.ConversationID != "" {
		if !api.ValidUUID(t.ConversationID) || t != (api.Target{ConversationID: t.ConversationID}) ||
			in.Kind != "conversation" && in.Kind != "edits" && in.Kind != "attachment-preview" &&
				in.Kind != "workspace-diff" && in.Kind != "workspace-file" && in.Kind != "diff" && in.Kind != "checkout" {
			return false
		}
	} else if !tmux.ValidID(t.TmuxID, '$') || !tmux.ValidID(t.PaneID, '%') || t.IdentityToken == "" {
		return false
	}
	if in.ComposerOnly {
		c := in.Conversation
		return in == (api.ReviewPageRequest{Kind: "conversation", Target: t, Conversation: c, Epoch: in.Epoch, Latest: true, ComposerOnly: true}) &&
			c != nil && c.Provider != "" && c.Account != "" && c.Thread != "" &&
			api.ValidUUID(in.Epoch)
	}
	if q := in.LinkedFile; q != nil {
		return in == (api.ReviewPageRequest{Kind: "conversation", Target: t, Conversation: in.Conversation, Epoch: in.Epoch, Detail: in.Detail, LinkedFile: q}) &&
			in.Conversation != nil && in.Conversation.Provider != "" && in.Conversation.Account != "" && in.Conversation.Thread != "" &&
			api.ValidUUID(in.Epoch) && in.Detail != nil && in.Detail.Valid() && q.Valid() && q.ItemRevision == in.Detail.Revision
	}
	if p := in.AttachmentPreview; p != nil || in.Kind == "attachment-preview" {
		return p != nil && in == (api.ReviewPageRequest{Kind: "attachment-preview", Target: t, Epoch: in.Epoch, AttachmentPreview: p}) &&
			api.ValidUUID(in.Epoch) && p.Valid() && t.TmuxID == p.Target.Session.TmuxID &&
			t.IdentityToken == p.Target.Session.IdentityToken && t.PaneID == p.Target.PaneID &&
			t.ConversationID == p.Target.Session.ConversationID
	}
	if in.Prompt != nil {
		return in == (api.ReviewPageRequest{Kind: "conversation", Target: t, Conversation: in.Conversation, Epoch: in.Epoch, Prompt: in.Prompt}) &&
			in.Conversation != nil && in.Conversation.Provider != "" && in.Conversation.Account != "" && in.Conversation.Thread != "" &&
			api.ValidUUID(in.Epoch) && api.ValidReviewWorkID(in.Prompt.Turn) && api.ValidReviewWorkID(in.Prompt.Item)
	}
	if in.UsageLimits && (in.Kind != "conversation" || !in.Latest || in.Conversation == nil || in.Conversation.Thread == "" || !api.ValidUUID(in.Epoch) || in.WorkID != "" || in.Since != "" || in.Detail != nil) {
		return false
	}
	if in.RawOffset != nil {
		if in.Detail == nil || in.Figure != nil || in.PlanOffset != nil ||
			*in.RawOffset < 0 || *in.RawOffset%api.ReviewPageSize != 0 {
			return false
		}
		key, raw := strings.CutPrefix(in.Detail.SourceItemID, "raw:")
		if !raw || !api.ValidSHA256(key) || !api.ValidSHA256(in.Detail.Revision) {
			return false
		}
	}
	if in.Figure != nil && (in.Detail == nil || in.PlanOffset != nil || !in.Figure.Valid()) {
		return false
	}
	if in.PlanOffset != nil && (in.Detail == nil || *in.PlanOffset < 0 || *in.PlanOffset%api.ReviewPageSize != 0) {
		return false
	}
	if in.Detail != nil && in.Kind != "conversation" || in.FileRevision != "" && (in.Kind != "workspace-file" || !api.ValidSHA256(in.FileRevision) || in.Cursor != "") {
		return false
	}
	if in.FileAssets != "" && (in.FileRevision == "" || !api.ValidSHA256(in.FileAssets)) {
		return false
	}
	if in.FileDependency != "" && (in.FileRevision == "" || in.FileAssets != "" || in.CompleteSource || workdir.HTMLAssetType(in.FileDependency) == "") {
		return false
	}
	if in.DiffBase != "" && (in.Kind != "workspace-diff" || !api.ValidDiffBase(in.DiffBase) || in.DiffBase == "list" && in.Cursor != "") {
		return false
	}
	if in.CompleteSource && in.Kind != "workspace-file" {
		return false
	}
	if in.Kind == "workspace-diff" || in.Kind == "workspace-file" || in.Kind == "edits" {
		return validDiffRequest(in)
	}
	if in.WorkspaceCWD != "" || in.Turn != "" {
		return false
	}
	switch in.Kind {
	case "conversation":
		if in.File != nil || in.Checkout != nil || in.Worktree != "" || in.Since != "" && !in.Latest ||
			in.Epoch != "" && !api.ValidUUID(in.Epoch) ||
			in.Delta && in.Since == "" || (!in.Latest || in.WorkID != "") && in.Conversation == nil ||
			in.WorkID != "" && !api.ValidReviewWorkID(in.WorkID) || len(in.Cursor) > 512 || len(in.Since) > 512 ||
			in.Seek != nil && (len(in.Seek.Parts) > api.ReviewSeekPartsLimit || len(in.Seek.Continuation) > 512) {
			return false
		}
		if in.Detail != nil && (!in.Detail.Valid() || !api.ValidUUID(in.Epoch) || in.WorkID != "" && in.RawOffset == nil) {
			return false
		}
		count := 0
		for _, selected := range []bool{in.Latest, in.Cursor != "", in.Seek != nil, in.Detail != nil} {
			if selected {
				count++
			}
		}
		conversation := in.Conversation
		return count == 1 && (conversation == nil || conversation.Provider != "" && conversation.Account != "" && conversation.Thread != "")
	case "checkout", "diff":
		if in.Latest || in.Delta || in.Seek != nil || in.Conversation != nil || in.WorkID != "" || in.Epoch != "" || len(in.Cursor) > 108 || in.Since != "" || !filepath.IsAbs(in.Worktree) {
			return false
		}
		if in.Kind == "checkout" {
			return in.File == nil && in.Checkout != nil && in.Checkout.Valid()
		}
		if in.Checkout != nil || in.File == nil || !filepath.IsLocal(in.File.Path) {
			return false
		}
		switch in.File.Code {
		case "R":
			return filepath.IsLocal(in.File.From)
		case "M", "A", "D", "N", "U":
			return in.File.From == ""
		}
	}
	return false
}

func (g *Gateway) openReviewPage(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewPageRequest](w, r)
	if !ok {
		return
	}
	if !validPageRequest(in) || in.CompleteSource && in.FileRevision != "" && r.Header.Get("Accept") != "text/html" {
		writeError(w, errorInvalidRequest)
		return
	}
	if in.AttachmentPreview != nil {
		g.previewAttachment(w, r, in)
		return
	}
	target := sessions.TerminalTarget{TmuxID: in.Target.TmuxID, IdentityToken: in.Target.IdentityToken, PaneID: in.Target.PaneID}
	if in.Kind == "workspace-diff" || in.Kind == "workspace-file" {
		g.openWorkspaceDiff(w, r, in)
		return
	}
	if in.Kind == "conversation" || in.Kind == "edits" {
		g.openManagedView(w, r, in, target)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	var session sessions.Session
	var err error
	if target := in.Target; target.ConversationID == "" {
		session, err = g.sessions.ResolveTerminal(ctx, sessions.TerminalTargetFrom(target))
	} else {
		session, err = g.sessions.ResolveManaged(ctx, target.ConversationID)
	}
	if err != nil {
		writeError(w, terminalFailure(err))
		return
	}
	page := api.ReviewPage{
		Session:  api.SessionRef{Machine: g.machine.String(), ConversationID: session.ConversationID, TmuxID: session.TmuxID, IdentityToken: session.IdentityToken},
		TabLabel: session.TmuxName, WorkspaceLabel: session.Group.String(),
	}
	if in.Kind == "diff" {
		page.Blocks, page.ClippedAfter, err = g.checkout.Diff(ctx, session.CWD, in.Worktree, *in.File)
	} else {
		page.Blocks, page.ClippedAfter, err = g.checkout.SectionDiff(ctx, session.CWD, in.Worktree, *in.Checkout)
	}
	switch {
	case errors.Is(err, checkout.ErrRowChanged):
		writeError(w, apiError{api.Error{Code: "CheckoutRowChanged", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, checkout.ErrGit), errors.Is(err, checkout.ErrFolder), errors.Is(err, checkout.ErrNoGit), errors.Is(err, checkout.ErrSlow):
		failure := errorCheckoutUnavailable
		failure.Message = err.Error()
		writeError(w, failure)
	case err != nil:
		writeError(w, terminalFailure(err))
	default:
		page, err := review.DiffPage(page, in)
		reviewResult(w, page, err)
	}
}

func (g *Gateway) openManagedView(w http.ResponseWriter, r *http.Request, in api.ReviewPageRequest, target sessions.TerminalTarget) {
	timeout := 5 * time.Second
	if in.Figure != nil || in.LinkedFile != nil {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	var session sessions.Session
	var actor api.ReviewTarget
	var err error
	bound, exact := r.Context().Value(lifecycleManagedPageKey{}).(lifecycleManagedPage)
	if exact {
		session, actor = bound.session, bound.actor
	} else if in.Target.ConversationID != "" {
		session, actor, err = g.conversationActor(ctx, in.Target.ConversationID)
		if errors.Is(err, managedworker.ErrSessionProtocol) {
			writeError(w, errorManagedSessionProtocol)
			return
		}
		if err != nil {
			writeError(w, errorReviewSourceOffline)
			return
		}
		if in.Conversation != nil && in.Conversation.Thread != actor.Thread {
			reviewError(w, review.ErrStale)
			return
		}
	} else {
		session, actor, err = g.reviewActor(ctx, target)
		if err != nil {
			writeError(w, terminalFailure(err))
			return
		}
	}
	if session.Agent == nil || session.Agent.WorkerSocket == "" || actor.Account == "" {
		if in.Detail != nil || in.Prompt != nil || in.UsageLimits || in.ComposerOnly {
			writeError(w, errorReviewSourceOffline)
			return
		}
		if session.Agent == nil {
			g.openPaneView(w, ctx, in, target, session)
			return
		}
		writeError(w, errorTerminalUnavailable)
		return
	}
	if expected := in.Conversation; expected != nil && !expected.MatchesAccount(actor.Foreground.Provider, actor.Account) {
		writeError(w, errorTerminalTargetChanged)
		return
	}
	if in.Prompt != nil {
		actor.Thread = in.Conversation.Thread
		selected, e := readPromptOffer(ctx, session.Agent.WorkerSocket, actor.Thread, in.Epoch, *in.Prompt)
		if e != nil {
			if errors.Is(e, review.ErrStale) {
				reviewError(w, e)
			} else {
				writeError(w, errorReviewSourceOffline)
			}
			return
		}
		if current, e := g.managedActor(ctx, actor); e != nil || current != session.Agent.WorkerSocket {
			reviewError(w, review.ErrStale)
			return
		}
		reviewResult(w, api.ReviewPromptOffer{Target: actor, Epoch: in.Epoch, Prompt: *in.Prompt, EditFromHere: selected.PromptEdit}, nil)
		return
	}
	first := exact && in.Kind == "conversation" && in.Latest && in.Since == "" && in.WorkID == "" && in.Detail == nil && !in.UsageLimits && !in.ComposerOnly
	var view managedworker.View
	var automationWork []api.ReviewWork
	if first || in.ComposerOnly {
		view, err = managedworker.ReadWriterView(ctx, session.Agent.WorkerSocket, actor, in)
	} else {
		view, automationWork, err = g.conversationQuestionPage(ctx, session.Agent.WorkerSocket, actor, in)
	}
	switch {
	case errors.Is(err, managedworker.ErrReviewUpstreamOffline):
		writeError(w, errorReviewSourceOffline)
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, managedworker.ErrReviewViewOffline):
		if in.Target.ConversationID != "" || in.Detail != nil || in.UsageLimits || in.ComposerOnly {
			writeError(w, errorReviewSourceOffline)
			return
		}
		if in.Conversation == nil {
			// A failed live read can authorize only the same provider account.
			in.Conversation = &api.ReviewConversation{Provider: actor.Foreground.Provider, Account: actor.Account}
		}
		g.openPaneView(w, ctx, in, target, session)
		return
	case errors.Is(err, managedworker.ErrReviewViewStale):
		reviewError(w, review.ErrStale)
	case errors.Is(err, managedworker.ErrReviewThreadChanged):
		writeError(w, errorTerminalTargetChanged)
	case errors.Is(err, managedworker.ErrReviewWorkUnavailable):
		writeError(w, apiError{api.Error{Code: "ReviewWorkScopeUnavailable", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, managedworker.ErrReviewViewInvalid):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, managedworker.ErrReviewPositionUnavailable):
		writeError(w, apiError{api.Error{Code: "ReviewPositionUnavailable", Message: err.Error()}, http.StatusGone})
	case errors.Is(err, managedworker.ErrReviewWindowExpired):
		writeError(w, apiError{api.Error{Code: "ReviewWindowExpired", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, managedworker.ErrReviewSeekBusy):
		writeError(w, apiError{api.Error{Code: "ReviewSourceBusy", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, managedworker.ErrPassageProtocol):
		writeError(w, errorPassageWorkerMismatch)
		return
	case errors.Is(err, managedworker.ErrReviewViewIncompatible):
		writeError(w, apiError{api.Error{Code: "ManagedViewIncompatible", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, io.ErrShortBuffer):
		writeError(w, errorRequestTooLarge)
	case err != nil:
		writeError(w, errorReviewSourceOffline)
	}
	if err != nil {
		return
	}
	if in.Epoch != "" && in.Epoch != view.Epoch {
		reviewError(w, review.ErrStale)
		return
	}
	if in.Target.ConversationID != "" && view.Thread != actor.Thread {
		reviewError(w, review.ErrStale)
		return
	}
	before := actor
	actor.Thread = view.Thread
	socket := session.Agent.WorkerSocket
	var composition managedworker.ReviewComposition
	var fastWorkspace string
	var currentProtocol, requests bool
	if in.LinkedFile == nil {
		probe, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		version, err := managedworker.BoundSessionHandshake(probe, socket, session.Agent.PID, session.Agent.StartIdentity)
		cancel()
		requests = err == nil && version.ServesRequests(view.Thread) && version.Epoch == view.Epoch
		if err != nil || version.Requests == api.RequestsCapability && !requests {
			writeError(w, errorReviewSourceOffline)
			return
		}
		currentProtocol = version.Protocol == api.ManagedSessionProtocol && version.ExecutionBackend == managedworker.ExecutionBackend
		bound := version.Thread == view.Thread && version.Epoch == view.Epoch && api.ValidUUID(view.Epoch)
		// A first exact read can name the inherited workspace without offering the full composition surface.
		if first && currentProtocol && bound && view.SessionProtocol == api.ManagedSessionProtocol &&
			version.Workspace == session.CWD && validDiffWorkspace(version.Workspace) {
			fastWorkspace = version.Workspace
		}
		if currentProtocol && bound && !first && !in.ComposerOnly && (version.Workspace != "" ||
			version.Attachments == api.ReviewAttachmentsCapability || version.InputHistory == api.ReviewInputHistoryCapability) {
			composition = version
		}
	}
	if view.Citation != nil {
		view.Citation.Route = actor.Session
		view.Citation.WorkID = in.WorkID
		if !matchesReviewSelection(in.Seek, view.Citation) {
			writeError(w, apiError{api.Error{Code: "ManagedViewIncompatible", Message: "worker returned an unmatched selection"}, http.StatusConflict})
			return
		}
	}
	out := api.ReviewPage{
		Turns: view.Turns, Clock: view.Clock,
		WorkspaceCWD: fastWorkspace,
		Session:      actor.Session, WorkID: view.WorkID, TabLabel: session.TmuxName, WorkspaceLabel: session.Group.String(),
		Capabilities: []string{"copy", "quote", "jump"}, WorkInspection: view.WorkInspection, QueuedMessage: view.QueuedMessage,
		Conversation: &api.ReviewConversation{Provider: actor.Foreground.Provider, Account: actor.Account, Thread: view.Thread},
		Blocks:       view.Blocks, OlderCursor: view.OlderCursor, NewerCursor: view.NewerCursor,
		ClippedBefore: view.OlderCursor != "", OmittedBefore: view.OmittedBefore, ClippedAfter: view.NewerCursor != "",
		Epoch: view.Epoch, Revision: view.Revision, Reset: view.Reset, Unchanged: view.Unchanged,
		BaseRevision: view.BaseRevision, RetainBlocks: view.RetainBlocks, Gaps: view.Gaps,
		SeekState: view.SeekState, Continuation: view.Continuation, Citation: view.Citation,
	}
	if out.WorkInspection != nil || out.QueuedMessage != nil {
		out.Capabilities = []string{}
	}
	if in.Detail != nil {
		out.Capabilities = []string{}
	}
	if in.Detail == nil && in.WorkID == "" && in.Kind != "edits" {
		out.Target = &actor
		if in.Latest && !first && !in.ComposerOnly {
			out.WorktreeHandoff = g.sessions.WorktreeHandoffOrigin(actor, session.Agent.WorkerSocket)
		}
		if in.Latest && len(view.ReadRevision) <= 256 && !strings.ContainsFunc(view.ReadRevision, unicode.IsControl) {
			out.ReadRevision = view.ReadRevision
		}
		out.Capabilities = []string{"copy", "quote", "note", "jump", "edits"}
		if view.ExecutionBackend == managedworker.ExecutionBackend && view.SessionProtocol == api.ManagedSessionProtocol && api.ValidConversationID(view.EnvironmentID) {
			out.EnvironmentID = view.EnvironmentID
			out.Capabilities = append(out.Capabilities, api.ReviewSideChatCapability, api.ReviewThreadReferencesCapability)
		}
		if view.SessionProtocol == api.ManagedSessionProtocol || !exact && currentProtocol {
			out.Capabilities = append(out.Capabilities, api.ManagedSessionProtocol)
			out.AvailableActions = view.AvailableActions
			if g.lifecycle != nil && actor.Session.ConversationID == view.Thread {
				caps := g.lifecycle.Identity()
				address := api.SavedAddress{Host: caps.Host, Enrollment: caps.Enrollment, Conversation: *out.Conversation}
				out.SavedRef, _ = api.EncodeLifecycleReference(address)
				out.OrchestrationModes = view.OrchestrationModes
				if view.CurrentRoot != "" {
					turn := api.OrchestrationTurn{Conversation: address, WriterEpoch: view.Epoch, ReceivingTurn: view.CurrentRoot}
					out.RunningTurnRef, _ = turn.Ref()
				}
			}
			out.Lifecycle = view.Lifecycle
			if in.Latest && in.WorkID == "" {
				out.ResumeCompaction = view.ResumeCompaction
				out.PromptSuggestion = view.PromptSuggestion
			}
			out.Issues = view.Issues
			if in.Latest && actor.Foreground.Provider == "Codex" && view.FeedbackAvailable &&
				api.ValidSHA256(actor.Account) && api.ValidUUID(view.Thread) && api.ValidUUID(view.Epoch) {
				out.Capabilities = append(out.Capabilities, api.ReviewFeedbackCapability)
				if view.FeedbackLogsAvailable {
					out.Capabilities = append(out.Capabilities, api.ReviewFeedbackLogsCapability)
				}
			}
			if composition.LinkedFile == api.ReviewLinkedFileCapability {
				out.Capabilities = append(out.Capabilities, api.ReviewLinkedFileCapability)
			}
			if composition.ComposerCodeQuotes == api.ReviewCodeQuoteCapability {
				out.Capabilities = append(out.Capabilities, api.ReviewCodeQuoteCapability)
			}
			if in.Latest {
				out.AttachmentTypes = view.AttachmentTypes
			} else if composition.Attachments == api.ReviewAttachmentsCapability {
				out.AttachmentTypes = composition.Types
			}
			if len(out.AttachmentTypes) != 0 {
				out.AttachmentLimits = api.OfferedAttachmentLimits(actor.Foreground.Provider, out.AttachmentTypes)
				out.Capabilities = append(out.Capabilities, api.ReviewAttachmentsCapability)
			}
			if composition.ComposerGoal == api.ReviewComposerGoalCapability {
				out.Capabilities = append(out.Capabilities, api.ReviewComposerGoalCapability)
			}
			if composition.ComposerCompaction == api.ReviewComposerCompactionCapability {
				out.Capabilities = append(out.Capabilities, api.ReviewComposerCompactionCapability)
			}
			if composition.ComposerPullRequests == api.ReviewPullRequestsCapability {
				out.Capabilities = append(out.Capabilities, api.ReviewPullRequestsCapability)
			}
			if composition.FreshContext == api.ReviewFreshContextCapability {
				out.Capabilities = append(out.Capabilities, api.ReviewFreshContextCapability)
			}
			if composition.InputHistory == api.ReviewInputHistoryCapability {
				out.Capabilities = append(out.Capabilities, api.ReviewInputHistoryCapability)
			}
			if composition.Workspace != "" {
				out.Capabilities = append(out.Capabilities, api.ReviewWorkspaceCapability)
				if cwd := composition.Workspace; in.Latest && validDiffWorkspace(cwd) {
					out.WorkspaceCWD = cwd
					out.Capabilities = append(out.Capabilities, "workspace-diff", api.ReviewWorkspaceFileCapability)
					if g.hostEditor() != "" {
						out.Capabilities = append(out.Capabilities, api.ReviewWorkspaceEditorCapability)
					}
				}
			}
		}
		out.CurrentRoot, out.Activity = view.CurrentRoot, view.Activity
		out.ComposerSequence = view.ComposerSequence
		out.Model, out.Effort = view.Model, view.Effort
		out.EditorRevision, out.Editor = view.EditorRevision, view.Editor
		out.Modes, out.UnavailableModes = view.Modes, view.UnavailableModes
		out.Work = append(view.PublicWork(), automationWork...)
		if view.SessionProtocol == api.ManagedSessionProtocol && !first {
			socket := session.Agent.WorkerSocket
			if in.Latest && !in.ComposerOnly || out.Editor != nil && out.Editor.RecalledInput != nil {
				proofs, _ := managedworker.RecalledInputs(g.stateDir, socket)
				g.projectRecalledInput(out.Editor, socket, actor, proofs)
				if in.Latest && !in.ComposerOnly && len(proofs) != 0 {
					out.RecalledNotes = g.reviews.RecalledNotes(socket, actor, view.Epoch, proofs)
				}
			}
		}
		out.Commands = view.Commands
	}
	if view.ScrollProtocol == api.ReviewScrollProtocol && in.Kind == "conversation" && in.Detail == nil && !in.ComposerOnly && !in.UsageLimits && out.QueuedMessage == nil && out.WorkInspection == nil {
		out.Capabilities = append(out.Capabilities, api.ReviewScrollProtocol)
	}
	if in.UsageLimits {
		out.UsageLimits = g.conversationLimits(ctx, actor)
		if out.UsageLimits == nil {
			writeError(w, errorProfileUnknown)
			return
		}
	}
	if exact {
		if target, err := g.lifecycle.Target(ctx, bound.target.Address.Instance); err != nil || target != bound.target {
			writeError(w, errorTerminalTargetChanged)
			return
		}
	} else {
		current, closing, err := g.reviewDestination(ctx, in.Target)
		if err != nil || current.Agent == nil || *current.Agent != *session.Agent || closing != before {
			writeError(w, errorTerminalTargetChanged)
			return
		}
	}
	if q := in.LinkedFile; q != nil {
		// ReadView already verified the exact epoch, app thread and immutable native item detail.
		b := view.Blocks[0]
		scope := []string{"live", view.Thread, view.Epoch, b.Source.Provider, actor.Account,
			in.Detail.SourceThreadID, b.Source.Turn, in.Detail.SourceItemID}
		g.readLinkedFile(w, ctx, scope, b.LinkedFiles, *q, func() bool {
			socket, err := g.managedActor(ctx, actor)
			if err != nil || socket != session.Agent.WorkerSocket {
				return false
			}
			binding, err := managedworker.ReviewCompositionTarget(ctx, socket, view.Thread, view.Epoch)
			return err == nil && binding.LinkedFile == api.ReviewLinkedFileCapability
		})
		return
	}
	for i := range out.Blocks {
		out.Blocks[i].AuthoredAction = ""
		hideLinkDestinations(out.Blocks[i].LinkedFiles)
	}
	if in.Kind == "edits" {
		out = editReviewPage(out, in.Turn)
		if composition.ComposerCodeQuotes == api.ReviewCodeQuoteCapability && validDiffWorkspace(composition.Workspace) {
			out.CodeWorkspace = composition.Workspace
			out.CodeRepository = g.checkout.RepositoryRoot(ctx, composition.Workspace)
		}
		out, err = review.CodePage(out, in)
		if err != nil {
			reviewError(w, err)
			return
		}
	}
	if requests {
		out.Capabilities = append(out.Capabilities, api.RequestsCapability)
	}
	out.Awaiting = view.Awaiting
	if first || in.ComposerOnly || in.Kind != "conversation" || in.WorkID != "" || view.SessionProtocol != api.ManagedSessionProtocol {
		out.Awaiting, err = g.currentAwaiting(ctx, actor, out.Awaiting)
	}
	if out.Awaiting.Unshown > 0 && !view.Unchanged && (in.Since == "" || in.Since != view.Revision) {
		g.logger.Warn("awaiting items could not be shown", "skidbladnir.session.thread", actor.Thread,
			"skidbladnir.awaiting.revision", view.Revision, "skidbladnir.awaiting.count", out.Awaiting.Unshown,
			"skidbladnir.awaiting.drops", out.Awaiting.Drops)
	}
	reviewResult(w, out, err)
}

func matchesReviewSelection(seek *api.ReviewSeek, citation *api.ReviewCitation) bool {
	if seek == nil || !seek.Seal || seek.Cancel || len(citation.Parts) != len(seek.Parts) ||
		review.ValidateSegments([]api.ReviewSegment{{Citation: citation}}) != nil {
		return false
	}
	var text strings.Builder
	for i, part := range citation.Parts {
		wanted := seek.Parts[i]
		if wanted.Source != part.Source || wanted.StartByte != part.StartByte || wanted.EndByte != part.EndByte {
			return false
		}
		if i > 0 && part.Source != citation.Parts[i-1].Source {
			text.WriteByte('\n')
		}
		text.WriteString(wanted.Text)
	}
	return text.String() == citation.Text
}
