package sessions

import (
	"context"
	"encoding/json"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
)

func (m *Manager) MCPApp(ctx context.Context, thread, id string, request api.MCPAppRequest) (string, json.RawMessage, error) {
	if request.Method == "open" || request.Method == "document" {
		query, err := json.Marshal(map[string]any{"environment": m.recovery.machine.String(), "mcpApp": map[string]any{"thread": thread, "id": id, "request": request}})
		if err != nil {
			return "", nil, err
		}
		var out struct {
			State  string          `json:"state"`
			Result json.RawMessage `json:"result"`
		}
		err = m.readBoundedConversationCatalog(ctx, query, &out, api.ReviewResponseLimit)
		return out.State, out.Result, err
	}
	owner, err := m.CurrentConversation(ctx, thread)
	if err != nil {
		return "", nil, err
	}
	writer, err := m.liveConversation(ctx, api.AgentConversation{Provider: owner.Provider, Account: owner.Account, Thread: thread}, nil, "")
	if err != nil || writer == nil {
		return "stopped", nil, err
	}
	reply, err := managedworker.Call(ctx, writer.Socket, managedworker.Request{
		Op: "mcp-app", SessionProtocol: api.ManagedSessionProtocol, Thread: thread,
		Account: owner.Account, ID: id, MCPApp: &request,
	})
	return reply.State, reply.MCPAppResult, err
}
