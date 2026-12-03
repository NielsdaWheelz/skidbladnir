package fleetclient

import (
	"context"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (c *Client) projectAction(ctx context.Context, r Request) Result {
	host, ok := c.managedPeer(r)
	if !ok {
		return Failed("machine_unknown", "not_sent")
	}
	var req api.ProjectActionRequest
	if r.ProjectAction != "inspect" && strictjson.Decode([]byte(r.Text), &req) != nil {
		return Failed("invalid_input", "not_sent")
	}
	return c.ProjectActions(ctx, host.Machine, r.ContextID, r.ProjectAction, req)
}

func (c *Client) ProjectActions(ctx context.Context, machine, thread, op string, req api.ProjectActionRequest) Result {
	if !api.ValidUUID(thread) {
		return Failed("invalid_input", "not_sent")
	}
	route := api.AppConversationsPath + thread + "/project-actions"
	method := http.MethodGet
	var in any
	switch op {
	case "inspect":
	case "save", "import", "remove", "run":
		route, method, in = route+"/"+op, http.MethodPut, req
	default:
		return Failed("invalid_input", "not_sent")
	}
	var out api.ProjectActions
	if err := c.Review(ctx, machine, method, route, in, &out); err != nil {
		return reviewFailure(err)
	}
	return success(out)
}
