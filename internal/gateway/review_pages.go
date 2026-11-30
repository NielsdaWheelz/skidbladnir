package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

var errorReviewPageMissing = apiError{api.Error{Code: "ReviewPageMissing", Message: "reopen source"}, http.StatusNotFound}

// The source kind owns its request fields. A released phone selection can
// outlive the pane that was active when the phone attached.
func validPageRequest(in api.ReviewPageRequest) bool {
	t := in.Target
	if !tmux.ValidID(t.TmuxID, '$') || t.IdentityToken == "" || (in.Kind != "phoneScreen" || t.PaneID != "") && !tmux.ValidID(t.PaneID, '%') {
		return false
	}
	phone := in.Kind == "phoneScreen"
	diff, checkoutPage := in.Kind == "diff", in.Kind == "checkout"
	if (in.ScreenText != nil) != phone || (in.ClippedBefore != nil) != phone || (in.ClippedAfter != nil) != phone ||
		(in.File != nil) != diff || (in.Checkout != nil) != checkoutPage || (in.Worktree != "") != (diff || checkoutPage) {
		return false
	}
	if in.Cursor != "" && !strings.HasPrefix(in.Cursor, ":") && (in.Kind != "conversation" || !strings.HasPrefix(in.Cursor, "provider:") || in.Cursor == "provider:") {
		return false
	}
	switch in.Kind {
	case "terminal", "phoneScreen", "conversation":
		return true
	case "checkout":
		return filepath.IsAbs(in.Worktree) && in.Checkout.Valid()
	case "diff":
		file := in.File
		if !filepath.IsAbs(in.Worktree) || !filepath.IsLocal(file.Path) {
			return false
		}
		switch file.Code {
		case "R":
			return filepath.IsLocal(file.From)
		case "M", "A", "D", "N", "U":
			return file.From == ""
		default:
			return false
		}
	default:
		return false
	}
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
	if strings.HasPrefix(in.Cursor, ":") {
		page, err := g.pages.Continue(in)
		if errors.Is(err, review.ErrMissing) {
			writeError(w, errorReviewPageMissing)
			return
		}
		reviewResult(w, page, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	page := api.ReviewPage{Capabilities: []string{"copy", "quote", "note", "ask"}, Session: api.SessionRef{Machine: g.machine.String(), TmuxID: target.TmuxID, IdentityToken: target.IdentityToken}}
	var err error
	var origin *review.AsideOrigin
	var session sessions.Session
	switch in.Kind {
	case "phoneScreen":
		page.TabLabel, page.WorkspaceLabel, err = g.sessions.SessionLabels(ctx, target.TmuxID, target.IdentityToken)
		if err == nil {
			page.ClippedBefore, page.ClippedAfter = *in.ClippedBefore, *in.ClippedAfter
			page.Blocks = []api.ReviewBlock{{Source: api.ReviewSource{Kind: "phoneScreen"}, VisibleText: *in.ScreenText}}
		}
	case "terminal":
		var read api.ReadResult
		session, read, err = g.sessions.ReadTerminal(ctx, target, 32<<10)
		page.ClippedBefore = read.Truncated
		page.Blocks = []api.ReviewBlock{{Source: api.ReviewSource{Kind: "terminal", PaneID: target.PaneID, Scope: read.Scope}, VisibleText: read.Text}}
	case "diff":
		session, err = g.sessions.ResolveTerminal(ctx, target)
		if err == nil {
			page.Blocks, page.ClippedAfter, err = g.checkout.Diff(ctx, session.CWD, in.Worktree, *in.File)
		}
	case "checkout":
		session, err = g.sessions.ResolveTerminal(ctx, target)
		if err == nil {
			page.Blocks, page.ClippedAfter, err = g.checkout.SectionDiff(ctx, session.CWD, in.Worktree, *in.Checkout)
		}
	case "conversation":
		var actor api.ReviewTarget
		session, actor, err = g.reviewActor(ctx, target)
		if err != nil {
			break
		}
		if session.Agent == nil || session.Agent.WorkerSocket == "" {
			writeError(w, errorTerminalUnavailable)
			return
		}
		var cursor, expectedThread string
		if in.Cursor != "" {
			cursor, expectedThread, err = g.pages.ProviderCursor(in, actor)
			if errors.Is(err, review.ErrMissing) {
				writeError(w, errorReviewPageMissing)
				return
			}
			if err != nil {
				reviewError(w, err)
				return
			}
		}
		var native managedworker.Page
		native, err = managedworker.ReviewPage(ctx, session.Agent.WorkerSocket, cursor, expectedThread)
		if err != nil {
			break
		}
		current, closing, e := g.reviewActor(ctx, target)
		if e != nil {
			err = e
			break
		}
		if current.Agent == nil || *current.Agent != *session.Agent || closing != actor {
			err = sessions.ErrTerminalTargetChanged
			break
		}
		actor.Thread = native.Thread
		origin = &review.AsideOrigin{Target: actor, CWD: native.CWD, Model: native.Model, Effort: native.Effort, SettingsDigest: native.SettingsDigest}
		page.Blocks, page.NextCursor, page.ClippedBefore = native.Blocks, native.NextCursor, native.ClippedBefore
		page.OmittedBefore = native.OmittedBefore
		if native.SettingsDigest == "" || actor.Profile == "" || actor.Account == "" {
			for i := range page.Blocks {
				page.Blocks[i].Source.Cutoff = ""
			}
		}
		page.ClippedAfter = native.NextCursor != ""
	}
	if in.Kind != "phoneScreen" {
		page.TabLabel, page.WorkspaceLabel = session.TmuxName, session.Group.String()
		if session.Agent != nil && session.Agent.WorkerSocket != "" {
			page.Capabilities = append(page.Capabilities, "conversation")
		}
	}
	switch {
	case errors.Is(err, managedworker.ErrReviewThreadChanged):
		writeError(w, errorTerminalTargetChanged)
	case errors.Is(err, io.ErrShortBuffer):
		writeError(w, errorRequestTooLarge)
	case errors.Is(err, checkout.ErrRowChanged):
		writeError(w, apiError{api.Error{Code: "CheckoutRowChanged", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, checkout.ErrGit), errors.Is(err, checkout.ErrFolder), errors.Is(err, checkout.ErrNoGit), errors.Is(err, checkout.ErrSlow):
		failure := errorCheckoutUnavailable
		failure.Message = err.Error()
		writeError(w, failure)
	case err != nil:
		writeError(w, terminalFailure(err))
	default:
		page, err = g.pages.Freeze(page, in, origin)
		if errors.Is(err, review.ErrMissing) {
			writeError(w, errorReviewPageMissing)
			return
		}
		reviewResult(w, page, err)
	}
}

func (g *Gateway) exportReviewExcerpt(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewExcerptRequest](w, r)
	if !ok {
		return
	}
	snapshot, origin, err := g.pages.Excerpt(r.PathValue("id"), in.Parts)
	if errors.Is(err, review.ErrMissing) {
		writeError(w, errorReviewPageMissing)
		return
	}
	if err == nil && origin != nil {
		err = g.reviews.AttestAside(snapshot, *origin)
	}
	reviewResult(w, snapshot, err)
}
