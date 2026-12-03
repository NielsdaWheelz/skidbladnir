package gateway

import (
	"net/http"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

// The selected app thread owns both the credential-bearing checkout and the
// saved links. A picked snapshot in a prompt never calls this mutation path.
func (g *Gateway) reviewPullRequests(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewPullRequestQuery](w, r)
	if !ok {
		return
	}
	if !api.ValidUUID(in.Epoch) || !api.ValidUUID(in.Target.Thread) || len([]rune(in.Query)) > 200 || strings.ContainsRune(in.Query, 0) ||
		(in.Operation != "" && in.Operation != "link" && in.Operation != "unlink") || (in.Operation != "") != (in.Reference != "" && api.ValidUUID(in.ID)) || (in.Operation == "" && (in.ID != "" || in.Reference != "")) {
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
	owner, err := g.sessions.CurrentConversation(ctx, in.Target.Thread)
	if err != nil || g.checkout == nil {
		reviewError(w, review.ErrStale)
		return
	}
	var selected *api.PullRequestContext
	address := in.Reference
	switch in.Operation {
	case "link":
		pr, err := g.checkout.ResolvePullRequest(ctx, owner.CWD, address)
		if err != nil {
			writeError(w, apiError{api.Error{Code: "PullRequestUnavailable", Message: err.Error(), Dispatch: "not_sent"}, http.StatusConflict})
			return
		}
		address, selected = pr.URL, &pr
	case "unlink":
		if _, number := api.GitHubPullRequest(address); number == 0 {
			reviewError(w, review.ErrInvalid)
			return
		}
	}
	linked, err := g.sessions.ThreadPullRequests(ctx, in.Target.Thread, in.Operation, in.ID, address, selected)
	if err != nil {
		reviewError(w, err)
		return
	}
	if in.Operation != "" {
		reviewResult(w, api.ThreadPullRequests{Linked: linked, Matches: []api.PullRequestContext{}}, nil)
		return
	}
	out, err := g.checkout.ComposerPullRequests(ctx, owner.CWD, in.Query, linked)
	if err != nil {
		out.Unavailable = true
	}
	reviewResult(w, out, nil)
}
