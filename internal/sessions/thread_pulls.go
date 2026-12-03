package sessions

import (
	"context"
	"encoding/json"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type ThreadPullRequestQuery struct {
	Thread    string                   `json:"thread"`
	ID        string                   `json:"id,omitempty"`
	Operation string                   `json:"operation,omitempty"`
	Reference string                   `json:"reference,omitempty"`
	URL       string                   `json:"url,omitempty"`
	Until     string                   `json:"until,omitempty"`
	Snapshot  *api.PullRequestContext  `json:"snapshot,omitempty"`
	Refresh   []api.PullRequestContext `json:"refresh,omitempty"`
}

type ThreadPullRequestLinks struct {
	Linked   []api.ThreadPullRequestLink `json:"linked"`
	Recorded bool                        `json:"recorded,omitempty"`
	Conflict bool                        `json:"conflict,omitempty"`
}

func (m *Manager) ThreadPullRequests(ctx context.Context, query ThreadPullRequestQuery) (out ThreadPullRequestLinks, err error) {
	if !api.ValidUUID(query.Thread) {
		return out, ErrRetainedUnavailable
	}
	data, err := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "pullRequests": query})
	if err != nil {
		return out, err
	}
	if err = m.readConversationCatalog(ctx, data, &out); err == nil && out.Linked == nil {
		err = ErrRetainedUnavailable
	}
	return
}
