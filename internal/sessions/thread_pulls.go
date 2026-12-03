package sessions

import (
	"context"
	"encoding/json"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (m *Manager) ThreadPullRequests(ctx context.Context, thread, op, id, url string, pr *api.PullRequestContext) ([]api.PullRequestContext, error) {
	if !api.ValidUUID(thread) {
		return nil, ErrRetainedUnavailable
	}
	req := map[string]any{"thread": thread}
	if id != "" {
		req["id"], req["operation"], req["url"] = id, op, url
		if pr != nil {
			req["snapshot"] = pr
		}
	}
	data, err := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "pullRequests": req})
	if err != nil {
		return nil, err
	}
	var out struct {
		Linked []api.PullRequestContext `json:"linked"`
	}
	if err = m.readConversationCatalog(ctx, data, &out); err != nil {
		return nil, err
	}
	if out.Linked == nil {
		return nil, ErrRetainedUnavailable
	}
	return out.Linked, nil
}
