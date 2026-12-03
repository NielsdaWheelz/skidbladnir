package fleetclient

import (
	"context"
	"net/http"
	"net/url"
	"path"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (client *Client) worktreeLayout(ctx context.Context, request Request) Result {
	host, found := client.managedPeer(request)
	if !found {
		return Failed("machine_unknown", "not_sent")
	}
	selection := api.WorktreeLayoutSelection{Project: request.CWD}
	if request.LayoutVerb != "inspect" && strictjson.Decode([]byte(request.Text), &selection) != nil {
		return Failed("invalid_input", "not_sent")
	}
	return client.WorktreeLayout(ctx, host.Machine, request.LayoutVerb, selection)
}

func (client *Client) WorktreeLayout(ctx context.Context, machine, verb string, selection api.WorktreeLayoutSelection) Result {
	if !path.IsAbs(selection.Project) {
		return Failed("invalid_input", "not_sent")
	}
	method, route := http.MethodGet, api.WorktreeLayoutPath
	var input any
	if verb == "inspect" {
		route += "?cwd=" + url.QueryEscape(selection.Project)
	} else {
		if !selection.ValidMutation(verb) {
			return Failed("invalid_input", "not_sent")
		}
		method, route, input = http.MethodPut, route+"/"+verb, selection
	}
	var layout api.WorktreeLayout
	if err := client.Review(ctx, machine, method, route, input, &layout); err != nil {
		return reviewFailure(err)
	}
	if !path.IsAbs(layout.Project) || layout.Commands == nil {
		dispatch := "unknown"
		if verb == "inspect" {
			dispatch = "not_sent"
		}
		return Failed("protocol_error", dispatch)
	}
	return success(layout)
}
