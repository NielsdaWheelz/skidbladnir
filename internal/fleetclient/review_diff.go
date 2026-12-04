package fleetclient

import (
	"context"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// ReviewDiff reads one page under the caller's frozen checkout or edit scope.
func (client *Client) ReviewDiff(ctx context.Context, ref Reference, in api.ReviewPageRequest) (api.ReviewPage, error) {
	in.Target = api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID}
	var out api.ReviewPage
	if err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/review-pages", in, &out); err != nil {
		return api.ReviewPage{}, err
	}
	if in.Conversation == nil || out.Conversation == nil || *out.Conversation != *in.Conversation ||
		!api.ValidUUID(in.Epoch) || out.Epoch != in.Epoch || out.Session != ref.SessionRef() ||
		out.WorkspaceCWD != in.WorkspaceCWD || out.WorkID != in.WorkID || out.Turn != in.Turn {
		return api.ReviewPage{}, Failed("ReviewStale", "not_sent").Error
	}
	if q := in.CodeQuote; q != nil {
		c := out.ReviewComment
		if c == nil || !c.Valid() || c.ID != q.ID || c.Revision != q.Revision || c.Comment != q.Comment || out.CodeRevision != q.Revision {
			return api.ReviewPage{}, Failed("ReviewStale", "not_sent").Error
		}
	} else if out.ReviewComment != nil {
		return api.ReviewPage{}, Failed("ReviewStale", "not_sent").Error
	}
	for _, block := range out.Blocks {
		switch in.Kind {
		case "workspace-file":
			if in.File != nil && block.Source.Kind == "workspace-file" && block.Source.Worktree == in.Worktree && block.Source.NewPath == in.File.Path {
				continue
			}
		case "workspace-diff":
			scope := "uncommitted"
			if in.DiffBase != "" {
				scope = "branch"
			}
			if block.Source.Kind == "checkout" && block.Source.Scope == scope && block.Source.Worktree != "" {
				continue
			}
		case "edits":
			if block.IsNativeEdit() && in.Conversation.MatchesAccount(block.Source.Provider, block.Source.Account) &&
				block.Source.Thread == in.Conversation.Thread && (in.Turn == "" || block.Source.Turn == in.Turn) &&
				(in.WorkID == "" || block.WorkID == in.WorkID) {
				continue
			}
		}
		return api.ReviewPage{}, Failed("ReviewStale", "not_sent").Error
	}
	return out, nil
}
