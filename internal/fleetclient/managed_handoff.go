package fleetclient

import (
	"context"
	"net/http"
	"reflect"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (client *Client) switchProvider(ctx context.Context, ref Reference, request Request) Result {
	if !api.ValidUUID(request.ID) {
		return Failed("invalid_input", "not_sent")
	}
	path := "/v2/handoffs/" + request.ID
	var out api.AgentSwitchReceipt
	err := client.Review(ctx, ref.Machine, http.MethodGet, path, nil, &out)
	if err != nil {
		if !request.Observe && asideFailure(err, "AgentSwitchNotFound") {
			failure := Failed("AgentSwitchRefused", "not_sent")
			failure.Error.Message = "provider retirement is unverified · source session remains open"
			return failure
		}
		return reviewFailure(err)
	}
	var move *api.AgentWorktreeMove
	if request.NewWorktree {
		move = &api.AgentWorktreeMove{Branch: request.WorktreeBranch, BaseRef: request.WorktreeBaseRef}
	}
	input := out.Request
	if !managedTargetMatches(ref, input.From) || !api.ValidUUID(input.Epoch) ||
		request.Epoch != "" && request.Epoch != input.Epoch || request.ReviewTarget != nil && *request.ReviewTarget != input.From ||
		!request.Observe && (!reflect.DeepEqual(input.Worktree, move) || move == nil && input.Profile != request.Profile || input.ExpectedAccount != request.ExpectedAccount || !reflect.DeepEqual(input.Model, request.Model) || !reflect.DeepEqual(input.Effort, request.Effort)) {
		return Failed("AgentLaunchConflict", "not_sent")
	}
	if out.ID != request.ID || out.Thread != input.From.Thread || out.Phase == "" {
		return Failed("protocol_error", "unknown")
	}
	if out.Target != nil {
		next := Reference{Machine: ref.Machine, ConversationID: out.Target.ConversationID, TmuxID: out.Target.TmuxID, IdentityToken: out.Target.IdentityToken, PaneID: out.Target.PaneID}
		if !next.valid() || out.State != "created" {
			return Failed("protocol_error", "unknown")
		}
		out.Ref, out.Handle = next.Encode(), next.Handle()
	}
	return success(out)
}

func (client *Client) appHistory(ctx context.Context, request Request) Result {
	target, ok := client.managedPeer(request)
	if !ok {
		return Failed("machine_unknown", "not_sent")
	}
	q := api.AppHistoryRequest{Thread: request.Text, Item: request.ContextID, After: request.ReferenceAfter}
	out, err := client.ReadAppHistory(ctx, target.Machine, q)
	if err != nil {
		return reviewFailure(err)
	}
	return success(out)
}

func (client *Client) ReadAppHistory(ctx context.Context, machine string, q api.AppHistoryRequest) (api.ThreadReferencePage, error) {
	p, ok := client.peerByMachine(machine)
	if !ok {
		return api.ThreadReferencePage{}, Failed("machine_unknown", "not_sent").Error
	}
	return client.readAppHistory(ctx, p, q)
}

func (client *Client) ReadSavedHistoryAt(ctx context.Context, host api.HostIdentity, route string, q api.AppHistoryRequest) (api.ThreadReferencePage, error) {
	p, ok := client.lifecyclePeer(host.Host, host.Enrollment)
	if !ok || p.enrollment != host.Enrollment || route == "" || p.route != route {
		return api.ThreadReferencePage{}, Failed("machine_enrollment_changed", "not_sent").Error
	}
	return client.readAppHistory(ctx, p, q)
}

func (client *Client) readAppHistory(ctx context.Context, p peer, q api.AppHistoryRequest) (api.ThreadReferencePage, error) {
	var out api.ThreadReferencePage
	if err := client.reviewAt(ctx, p, http.MethodPost, "/v1/app-history", q, &out); err != nil {
		return out, err
	}
	nativePreview := q.Selection != nil && out.Source == "native" && q.Item == "" && q.LinkedFile == nil
	if (!nativePreview && out.Source != "app") || out.Messages == nil || out.Thread.ThreadID != q.Thread || out.Thread.EnvironmentID != p.Machine {
		return out, Failed("protocol_error", "not_sent").Error
	}
	return out, nil
}
