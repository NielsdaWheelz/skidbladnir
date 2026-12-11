package gateway

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// The selected app thread owns both the credential-bearing checkout and the
// saved links. A picked snapshot in a prompt never calls this mutation path.
func (g *Gateway) reviewPullRequests(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewPullRequestQuery](w, r)
	if !ok {
		return
	}
	if in.Selection != nil {
		s := in.Selection
		_, n := api.GitHubPullRequest(s.URL)
		if !api.ValidUUID(s.Event) || !api.ValidSHA256(s.Version) || n == 0 || s.ID == "" || len(s.ID) > 2048 ||
			(s.Kind != "review-comment" && s.Kind != "issue-comment" && s.Kind != "review") ||
			in.Event != "" || in.Query != "" || in.History || in.Operation != "" || in.Cursor != "" {
			reviewError(w, review.ErrInvalid)
			return
		}
	}
	if in.Cursor != "" && (!in.History && in.Event == "" || len(in.Cursor) > 128) || in.History && in.Operation != "" {
		reviewError(w, review.ErrInvalid)
		return
	}
	if in.History && in.Query != "" {
		if _, n := api.GitHubPullRequest(in.Query); n == 0 {
			reviewError(w, review.ErrInvalid)
			return
		}
	}
	if v := in.ExpectedRevision; v != nil {
		if _, n := api.GitHubPullRequest(in.Reference); n == 0 || in.Operation == "" || *v != "" && !api.ValidSHA256(*v) {
			reviewError(w, review.ErrInvalid)
			return
		}
	}
	if (in.Event != "" && (!api.ValidUUID(in.Event) || in.Operation != "")) || !api.ValidUUID(in.Epoch) || !api.ValidUUID(in.Target.Thread) || (in.Until != "" && (in.Operation != "watch" || (in.Until != "checks" && in.Until != "merged"))) || len([]rune(in.Query)) > 2048 || strings.ContainsRune(in.Query, 0) ||
		(in.Operation != "" && in.Operation != "link" && in.Operation != "unlink" && in.Operation != "watch" && in.Operation != "unwatch") || (in.Operation != "") != (in.Reference != "" && api.ValidUUID(in.ID)) || (in.Operation == "" && (in.ID != "" || in.Reference != "")) {
		reviewError(w, review.ErrInvalid)
		return
	}
	ctx := r.Context()
	socket, err := g.managedActor(ctx, in.Target)
	if err != nil {
		reviewError(w, err)
		return
	}
	controls, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
	if err != nil || !threadReferenceScope(controls, in.Target.Thread, in.Epoch) || controls.EnvironmentID != g.machine.String() {
		reviewError(w, review.ErrStale)
		return
	}
	g.readThreadPullRequests(w, ctx, in)
}

func (g *Gateway) readThreadPullRequests(w http.ResponseWriter, ctx context.Context, in api.ReviewPullRequestQuery) {
	query := sessions.ThreadPullRequestQuery{Thread: in.Target.Thread, ID: in.ID, Operation: in.Operation, Reference: in.Reference, Until: in.Until, Event: in.Event, History: in.History, Cursor: in.Cursor, Selection: in.Selection, Query: in.Query, ExpectedRevision: in.ExpectedRevision}
	read := func() (sessions.ThreadPullRequestLinks, bool) {
		result, err := g.sessions.ThreadPullRequests(ctx, query)
		if result.Conflict {
			err = review.ErrStale
		}
		if err != nil {
			reviewError(w, err)
			return result, false
		}
		return result, true
	}
	saved, ok := read()
	if !ok {
		return
	}
	if in.History || in.Event != "" {
		if saved.InvalidCursor {
			reviewError(w, review.ErrStale)
			return
		}
		if !in.History && in.Event != "" && len(saved.Sources) == 0 {
			reviewError(w, review.ErrMissing)
			return
		}
		reviewResult(w, api.ThreadPullRequests{NextCursor: saved.NextCursor, Sources: saved.Sources, Linked: saved.Linked, Matches: []api.PullRequestContext{}}, nil)
		return
	}
	if saved.Recorded {
		reviewResult(w, api.ThreadPullRequests{Linked: saved.Linked, Matches: []api.PullRequestContext{}}, nil)
		return
	}
	owner, err := g.sessions.CurrentConversation(ctx, in.Target.Thread)
	if err != nil || g.checkout == nil {
		reviewError(w, review.ErrStale)
		return
	}
	if in.Selection != nil {
		if len(saved.Sources) != 1 || saved.Sources[0].Snapshot == nil || len(saved.Sources[0].Event.Remarks) != 1 {
			pullRemarkError(w, false)
			return
		}
		source := saved.Sources[0]
		selected, err := g.checkout.ReadPullRemark(ctx, owner.CWD, *source.Snapshot, source.Event.Remarks[0])
		if errors.Is(err, checkout.ErrPullRemarkTooLarge) {
			reviewError(w, review.ErrOversize)
			return
		}
		if err != nil {
			pullRemarkError(w, errors.Is(err, checkout.ErrPullRemarkChanged))
			return
		}
		reviewResult(w, api.ThreadPullRequests{Selected: &selected, Linked: saved.Linked, Matches: []api.PullRequestContext{}}, nil)
		return
	}
	if in.Operation != "" {
		query.URL, err = g.checkout.PullRequestAddress(ctx, owner.CWD, in.Reference)
		if err != nil {
			writeError(w, apiError{api.Error{Code: "PullRequestUnavailable", Message: err.Error(), Dispatch: "not_sent"}, http.StatusConflict})
			return
		}
		if in.Operation == "watch" {
			if snapshot, e := g.checkout.ResolvePullRequest(ctx, owner.CWD, query.URL); e == nil {
				query.Snapshot = &snapshot
			}
		}
		if saved, ok = read(); ok {
			if in.Operation == "watch" || in.Operation == "unwatch" || in.Operation == "unlink" {
				select {
				case g.pullWatchChanged <- struct{}{}:
				default:
				}
			}
			reviewResult(w, api.ThreadPullRequests{Linked: saved.Linked, Matches: []api.PullRequestContext{}}, nil)
		}
		return
	}
	page, changed := g.checkout.ComposerPullRequests(ctx, owner.CWD, in.Query, saved.Linked)
	if len(changed) != 0 {
		query.Refresh = changed
		if saved, ok = read(); !ok {
			return
		}
		page.Linked = saved.Linked
	}
	reviewResult(w, page, nil)
}

func pullRemarkError(w http.ResponseWriter, changed bool) {
	problem := api.Error{Code: "PullRemarkUnavailable", Message: "this comment is unavailable. reopen review activity.", Dispatch: "not_sent"}
	if changed {
		problem.Code = "PullRemarkChanged"
		problem.Message = "this comment changed. review the latest version before adding it."
	}
	writeError(w, apiError{problem, http.StatusConflict})
}
