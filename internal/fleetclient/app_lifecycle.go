package fleetclient

import (
	"context"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (client *Client) ConversationLifecycle(ctx context.Context, machine, thread, id string, q *api.AppLifecycleChange) (api.AppLifecycleReceipt, error) {
	p, ok := client.peerByMachine(machine)
	if !ok {
		return api.AppLifecycleReceipt{}, Failed("machine_unknown", "not_sent").Error
	}
	return client.conversationLifecycleAt(ctx, p, thread, id, q)
}

func (client *Client) ConversationLifecycleAt(ctx context.Context, host api.HostIdentity, route, thread, id string, q *api.AppLifecycleChange) (api.AppLifecycleReceipt, error) {
	p, ok := client.lifecyclePeer(host.Host, host.Enrollment)
	if !ok || p.enrollment != host.Enrollment || route == "" || p.route != route {
		return api.AppLifecycleReceipt{}, Failed("machine_enrollment_changed", "not_sent").Error
	}
	return client.conversationLifecycleAt(ctx, p, thread, id, q)
}

func (client *Client) conversationLifecycleAt(ctx context.Context, p peer, thread, id string, q *api.AppLifecycleChange) (api.AppLifecycleReceipt, error) {
	out := api.AppLifecycleReceipt{Thread: thread}
	path := api.AppConversationsPath + thread + "/lifecycle"
	if id == "" {
		var state api.AppLifecycle
		err := client.reviewAt(ctx, p, http.MethodGet, path, nil, &state)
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
	err := client.reviewAt(ctx, p, method, path+"/"+id, body, &out)
	if err == nil && (out.Thread != thread || out.ID != id || out.Lifecycle == nil || (out.State != "applied" && out.State != "refused" && (out.State != "pending" || out.TitleOutcome != "pending"))) {
		return out, Failed("protocol_error", "unknown").Error
	}
	return out, err
}
