package fleetclient

import (
	"context"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (client *Client) ConversationLifecycle(ctx context.Context, machine, thread, id string, q *api.AppLifecycleChange) (api.AppLifecycleReceipt, error) {
	out := api.AppLifecycleReceipt{Thread: thread}
	path := api.AppConversationsPath + thread + "/lifecycle"
	if id == "" {
		var state api.AppLifecycle
		err := client.Review(ctx, machine, http.MethodGet, path, nil, &state)
		if err != nil {
			return out, err
		}
		if state.State != "active" && state.State != "snoozed" && state.State != "settled" && state.State != "archived" {
			return out, Failed("protocol_error", "not_sent").Error
		}
		out.Lifecycle = &state
		return out, nil
	}
	method := http.MethodGet
	var body any
	if q != nil {
		method = http.MethodPut
		body = q
	}
	err := client.Review(ctx, machine, method, path+"/"+id, body, &out)
	if err == nil && (out.Thread != thread || out.ID != id || out.Lifecycle == nil || (out.State != "applied" && out.State != "refused" && (out.State != "pending" || out.TitleOutcome != "pending"))) {
		return out, Failed("protocol_error", "unknown").Error
	}
	return out, err
}
