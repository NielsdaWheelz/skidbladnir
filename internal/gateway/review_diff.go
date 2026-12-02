package gateway

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func validDiffWorkspace(cwd string) bool {
	return len(cwd) <= 4096 && filepath.IsAbs(cwd) && filepath.Clean(cwd) == cwd && !strings.ContainsFunc(cwd, unicode.IsControl)
}

func validDiffRequest(in api.ReviewPageRequest) bool {
	conversation := in.Conversation
	if !api.ValidUUID(in.Epoch) || conversation == nil || conversation.Provider == "" ||
		conversation.Account == "" || conversation.Thread == "" || in.Seek != nil ||
		in.Since != "" || in.Delta || in.Worktree != "" || in.Checkout != nil || in.File != nil {
		return false
	}
	if in.Kind == "workspace-diff" {
		return validDiffWorkspace(in.WorkspaceCWD) && in.WorkID == "" && in.Turn == "" && !in.Latest && len(in.Cursor) <= 108
	}
	return in.WorkspaceCWD == "" && (in.WorkID == "" || api.ValidReviewWorkID(in.WorkID)) &&
		(in.Turn == "" || api.ValidReviewWorkID(in.Turn)) && len(in.Cursor) <= 512 && in.Latest != (in.Cursor != "")
}

func (g *Gateway) openWorkspaceDiff(w http.ResponseWriter, r *http.Request, in api.ReviewPageRequest, target sessions.TerminalTarget) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	session, actor, err := g.reviewActor(ctx, target)
	if err != nil || session.Agent == nil || !in.Conversation.MatchesAccount(actor.Foreground.Provider, actor.Account) {
		reviewError(w, review.ErrStale)
		return
	}
	actor.Thread = in.Conversation.Thread
	socket, err := g.managedActor(ctx, actor)
	if err != nil {
		reviewError(w, err)
		return
	}
	binding, err := managedworker.ReviewCompositionTarget(ctx, socket, actor.Thread, in.Epoch)
	if err != nil || binding.Workspace != in.WorkspaceCWD {
		reviewError(w, review.ErrStale)
		return
	}
	blocks, clipped, err := g.checkout.CurrentDiff(ctx, binding.Workspace)
	if err != nil {
		if errors.Is(err, checkout.ErrNotRepository) {
			failure := errorCheckoutUnavailable
			failure.Message = err.Error()
			writeError(w, failure)
			return
		}
		writeError(w, checkoutFailure(err))
		return
	}
	current, err := g.managedActor(ctx, actor)
	if err != nil || current != socket {
		reviewError(w, review.ErrStale)
		return
	}
	closing, err := managedworker.ReviewCompositionTarget(ctx, socket, actor.Thread, in.Epoch)
	if err != nil || closing.Workspace != binding.Workspace {
		reviewError(w, review.ErrStale)
		return
	}
	page, err := review.DiffPage(api.ReviewPage{
		Session: actor.Session, TabLabel: session.TmuxName, WorkspaceLabel: session.Group.String(),
		Conversation: in.Conversation, Epoch: in.Epoch, WorkspaceCWD: binding.Workspace,
		Capabilities: []string{"copy"}, ClippedAfter: clipped, Blocks: blocks,
	}, in)
	reviewResult(w, page, err)
}

// Keep the native item's identity and bytes, including its disposition.
// Cursors and omission markers still describe the underlying transcript scan.
func editReviewPage(page api.ReviewPage, turn string) api.ReviewPage {
	out := api.ReviewPage{
		Session: page.Session, TabLabel: page.TabLabel, WorkspaceLabel: page.WorkspaceLabel,
		Conversation: page.Conversation, Epoch: page.Epoch, WorkID: page.WorkID, Turn: turn,
		OlderCursor: page.OlderCursor, NewerCursor: page.NewerCursor, Gaps: page.Gaps,
		ClippedBefore: page.ClippedBefore, ClippedAfter: page.ClippedAfter, OmittedBefore: page.OmittedBefore,
		Capabilities: []string{"copy"}, Blocks: []api.ReviewBlock{},
	}
	for _, block := range page.Blocks {
		if (turn == "" || block.Source.Turn == turn) &&
			(page.WorkID == "" || block.WorkID == page.WorkID) && block.IsNativeEdit() {
			out.Blocks = append(out.Blocks, block)
		}
	}
	return out
}
