package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func validPageRequest(in api.ReviewPageRequest) bool {
	t := in.Target
	if !tmux.ValidID(t.TmuxID, '$') || !tmux.ValidID(t.PaneID, '%') || t.IdentityToken == "" {
		return false
	}
	switch in.Kind {
	case "conversation":
		if in.File != nil || in.Checkout != nil || in.Worktree != "" || in.Since != "" && !in.Latest || !in.Latest && in.Conversation == nil {
			return false
		}
		count := 0
		for _, selected := range []bool{in.Latest, in.Cursor != "", in.Seek != nil} {
			if selected {
				count++
			}
		}
		conversation := in.Conversation
		return count == 1 && (conversation == nil || conversation.Provider != "" && conversation.Account != "" && conversation.Thread != "")
	case "checkout", "diff":
		if in.Latest || in.Seek != nil || in.Conversation != nil || len(in.Cursor) > 108 || in.Since != "" || !filepath.IsAbs(in.Worktree) {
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
	if !validPageRequest(in) {
		writeError(w, errorInvalidRequest)
		return
	}
	target := sessions.TerminalTarget{TmuxID: in.Target.TmuxID, IdentityToken: in.Target.IdentityToken, PaneID: in.Target.PaneID}
	if in.Kind == "conversation" {
		g.openManagedView(w, r, in, target)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	session, err := g.sessions.ResolveTerminal(ctx, target)
	if err != nil {
		writeError(w, terminalFailure(err))
		return
	}
	page := api.ReviewPage{
		Session:  api.SessionRef{Machine: g.machine.String(), TmuxID: target.TmuxID, IdentityToken: target.IdentityToken},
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
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	session, actor, err := g.reviewActor(ctx, target)
	if err != nil {
		writeError(w, terminalFailure(err))
		return
	}
	if session.Agent == nil || session.Agent.WorkerSocket == "" || actor.Account == "" {
		writeError(w, errorTerminalUnavailable)
		return
	}
	if expected := in.Conversation; expected != nil && !expected.MatchesAccount(actor.Foreground.Provider, actor.Account) {
		writeError(w, errorTerminalTargetChanged)
		return
	}
	view, err := managedworker.ReadView(ctx, session.Agent.WorkerSocket, actor.Account, in)
	switch {
	case errors.Is(err, managedworker.ErrReviewThreadChanged):
		writeError(w, errorTerminalTargetChanged)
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
		writeError(w, apiError{api.Error{Code: "ReviewSourceOffline", Message: "source offline"}, http.StatusServiceUnavailable})
	}
	if err != nil {
		return
	}
	current, closing, err := g.reviewActor(ctx, target)
	if err != nil || current.Agent == nil || *current.Agent != *session.Agent || closing != actor {
		writeError(w, errorTerminalTargetChanged)
		return
	}
	actor.Thread = view.Thread
	if view.Citation != nil {
		view.Citation.Route = actor.Session
	}
	out := api.ReviewPage{
		Session: actor.Session, Target: &actor, TabLabel: session.TmuxName, WorkspaceLabel: session.Group.String(),
		Capabilities: []string{"copy", "quote", "note", "ask", "jump"},
		Conversation: &api.ReviewConversation{Provider: actor.Foreground.Provider, Account: actor.Account, Thread: view.Thread},
		Blocks:       view.Blocks, OlderCursor: view.OlderCursor, NewerCursor: view.NewerCursor,
		ClippedBefore: view.OlderCursor != "", OmittedBefore: view.OmittedBefore, ClippedAfter: view.NewerCursor != "",
		Epoch: view.Epoch, Revision: view.Revision, Reset: view.Reset, Unchanged: view.Unchanged,
		CurrentRoot: view.CurrentRoot, Model: view.Model, Activity: view.Activity, Modes: view.Modes, EditorRevision: view.EditorRevision, Editor: view.Editor, Interaction: view.Interaction,
		SeekState: view.SeekState, Continuation: view.Continuation, Citation: view.Citation,
	}
	reviewResult(w, out, nil)
}
