package sessions

import (
	"context"
	"encoding/json"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (m *Manager) LinkWorkflowIssue(ctx context.Context, thread string, issue api.WorkflowIssueLink) error {
	if !api.ValidUUID(thread) {
		return ErrRetainedUnavailable
	}
	data, err := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "linkIssue": map[string]any{"thread": thread, "issue": issue}})
	if err != nil {
		return err
	}
	var result struct{ Issue api.WorkflowIssueLink }
	if err = m.readConversationCatalog(ctx, data, &result); err != nil {
		return err
	}
	if result.Issue != issue {
		return ErrRetainedUnavailable
	}
	return nil
}
