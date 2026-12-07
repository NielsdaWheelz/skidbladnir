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
	path := "/v1/agent-sessions/" + request.ID + "/switch"
	var out api.AgentSwitchReceipt
	err := client.Review(ctx, ref.Machine, http.MethodGet, path, nil, &out)
	var input api.AgentSwitchRequest
	var move *api.AgentWorktreeMove
	if request.NewWorktree {
		move = &api.AgentWorktreeMove{Branch: request.WorktreeBranch, BaseRef: request.WorktreeBaseRef}
	}
	if err == nil {
		input = out.Request
		if out.ID != request.ID || !managedTargetMatches(ref, input.From) || !api.ValidUUID(input.Epoch) ||
			request.Epoch != "" && request.Epoch != input.Epoch || request.ReviewTarget != nil && *request.ReviewTarget != input.From ||
			!request.Observe && (!reflect.DeepEqual(input.Worktree, move) || move == nil && input.Profile != request.Profile || input.ExpectedAccount != request.ExpectedAccount || !reflect.DeepEqual(input.Model, request.Model) || !reflect.DeepEqual(input.Effort, request.Effort)) {
			return Failed("AgentLaunchConflict", "not_sent")
		}
	} else if request.Observe || !asideFailure(err, "AgentSwitchNotFound") {
		return reviewFailure(err)
	} else {
		if err := client.checkManagedSession(ctx, ref.Machine); err != nil {
			return reviewFailure(err)
		}
		from, epoch := request.ReviewTarget, request.Epoch
		if from == nil {
			view, e := client.managedView(ctx, ref, nil, "")
			if e != nil {
				return reviewFailure(e)
			}
			from, epoch = view.Target, view.Epoch
		}
		if from == nil || !managedTargetMatches(ref, *from) || !api.ValidUUID(epoch) {
			return Failed("target_changed", "not_sent")
		}
		input = api.AgentSwitchRequest{SessionProtocol: api.ManagedSessionProtocol, From: *from, Epoch: epoch, Profile: request.Profile, ExpectedAccount: request.ExpectedAccount, Model: request.Model, Effort: request.Effort, Worktree: move}
		if move != nil {
			input.Profile = from.Profile
		}
	}
	if !request.Observe && (err != nil || out.Phase == "closing" || out.Phase == "released") {
		err = client.Review(ctx, ref.Machine, http.MethodPut, path, input, &out)
		if err != nil {
			return reviewFailure(err)
		}
	}
	if out.ID != request.ID || out.Thread != input.From.Thread || !reflect.DeepEqual(out.Request, input) || out.Phase == "" {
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
	var out api.ThreadReferencePage
	if err := client.Review(ctx, machine, http.MethodPost, "/v1/app-history", q, &out); err != nil {
		return out, err
	}
	nativePreview := q.Selection != nil && out.Source == "native" && q.Item == "" && q.LinkedFile == nil
	if (!nativePreview && out.Source != "app") || out.Messages == nil || out.Thread.ThreadID != q.Thread || out.Thread.EnvironmentID != machine {
		return out, Failed("protocol_error", "not_sent").Error
	}
	return out, nil
}
