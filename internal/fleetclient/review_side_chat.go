package fleetclient

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type ManagedSideChat struct {
	api.ReviewAsideChild
	Handle string `json:"handle,omitempty"`
}

// SideChat opens or observes the saved chat from the exact displayed source.
func (client *Client) SideChat(ctx context.Context, id string, source api.ReviewSideChatFrom, create bool) (api.ReviewAsideChild, error) {
	target := source.Target
	ref := ReferenceFromTarget(target.Session.Machine, target.Address())
	if !api.ValidUUID(source.Epoch) || !api.ValidConversationID(source.EnvironmentID) || !ref.valid() {
		return api.ReviewAsideChild{}, Failed("invalid_input", "not_sent").Error
	}
	result := client.sideChat(ctx, ref, Request{ID: id, Observe: !create, ReviewTarget: &target, Epoch: source.Epoch, EnvironmentID: source.EnvironmentID, ThroughTurn: source.ThroughTurn})
	if !result.OK {
		return api.ReviewAsideChild{}, result.Error
	}
	return result.Value.(ManagedSideChat).ReviewAsideChild, nil
}

func (client *Client) sideChat(ctx context.Context, ref Reference, request Request) Result {
	key, scoped := api.ParseOperationKey(request.ID)
	if scoped {
		request.ID = key.ID
	}
	if !api.ValidUUID(request.ID) || (!request.Observe && !scoped) {
		return Failed("invalid_input", "not_sent")
	}
	path := "/v2/review-asides/" + request.ID
	var child api.ReviewAsideChild
	err := client.Review(ctx, ref.Machine, http.MethodGet, path, nil, &child)
	if err == nil {
		if scoped && child.Operation != key {
			return Failed("ReviewStale", "not_sent")
		}
		return sideChatResult(ref, request, child, "not_sent")
	}
	if request.Observe || !asideFailure(err, "ReviewNotFound") {
		return reviewFailure(err)
	}

	if err := client.checkManagedSession(ctx, ref.Machine); err != nil {
		return reviewFailure(err)
	}
	view, err := client.managedView(ctx, ref, nil, request.Epoch)
	if err != nil {
		return reviewFailure(err)
	}
	if !slices.Contains(view.Capabilities, api.ReviewSideChatCapability) {
		return Failed("ReviewSideChatUnavailable", "not_sent")
	}
	source := api.ReviewSideChatFrom{Target: *view.Target, Epoch: view.Epoch, EnvironmentID: view.EnvironmentID, ThroughTurn: request.ThroughTurn}
	if !sideChatSourceMatches(ref, request, source) {
		return Failed("ReviewStale", "not_sent")
	}
	body := struct {
		SessionProtocol string                 `json:"sessionProtocol"`
		SideChatFrom    api.ReviewSideChatFrom `json:"sideChatFrom"`
	}{SessionProtocol: api.ManagedSessionProtocol, SideChatFrom: source}
	// Pin even an implicit selection when validating the write or its recovery.
	request.ReviewTarget, request.Epoch, request.EnvironmentID = &source.Target, source.Epoch, source.EnvironmentID
	err = client.Review(ctx, ref.Machine, http.MethodPut, "/v2/review-asides/"+key.String(), body, &child)
	if err == nil {
		if child.Operation != key {
			return Failed("protocol_error", "unknown")
		}
		return sideChatResult(ref, request, child, "unknown")
	}
	failed := reviewFailure(err)
	if failed.Error.Dispatch == "unknown" {
		read, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		child = api.ReviewAsideChild{}
		if err := client.Review(read, ref.Machine, http.MethodGet, path, nil, &child); err == nil && child.Operation == key {
			if observed := sideChatResult(ref, request, child, "unknown"); observed.OK {
				return observed
			}
		}
		failed.Error.ActionID, failed.Error.Target = key.String(), Ref{ref}
	}
	return failed
}

func sideChatSourceMatches(ref Reference, request Request, source api.ReviewSideChatFrom) bool {
	return managedTargetMatches(ref, source.Target) && api.ValidSHA256(source.Target.Account) &&
		api.ValidConversationID(source.Target.Thread) && api.ValidConversationID(source.EnvironmentID) && api.ValidUUID(source.Epoch) &&
		(source.ThroughTurn == request.ThroughTurn || request.Observe && request.ThroughTurn == "") &&
		(request.Epoch == "" || request.Epoch == source.Epoch) &&
		(request.EnvironmentID == "" || request.EnvironmentID == source.EnvironmentID) &&
		(request.ReviewTarget == nil || *request.ReviewTarget == source.Target)
}

func sideChatResult(ref Reference, request Request, child api.ReviewAsideChild, dispatch string) Result {
	failure := Failed("protocol_error", dispatch)
	if dispatch == "unknown" {
		failure.Error.ActionID, failure.Error.Target = request.ID, Ref{ref}
	}
	if child.AsideID != request.ID || !api.ValidSHA256(child.Digest) {
		return failure
	}
	source := child.SideChatFrom
	if source == nil || !sideChatSourceMatches(ref, request, *source) {
		if dispatch == "not_sent" {
			return Failed("ReviewStale", dispatch)
		}
		return failure
	}
	var pane Reference
	if child.Child != nil {
		pane = ReferenceFromTarget(ref.Machine, *child.Child)
		if !pane.valid() || pane.SessionEqual(ref) {
			return failure
		}
	}
	switch child.State {
	case "created":
		if child.Child == nil || child.Terminal != nil {
			return failure
		}
	case "launching", "unknown":
		if child.Child != nil || child.Terminal != nil {
			return failure
		}
	case "refused", "ended":
	default:
		return failure
	}
	result := ManagedSideChat{ReviewAsideChild: child}
	if child.Ready == nil {
		if child.ReadyEpoch != "" {
			return failure
		}
	} else {
		ready := *child.Ready
		if child.State != "created" || !api.ValidUUID(child.ReadyEpoch) || !managedTargetMatches(pane, ready) ||
			ready.Profile != source.Target.Profile || ready.Account != source.Target.Account ||
			ready.Foreground.Provider != source.Target.Foreground.Provider || ready.Thread != request.ID {
			return failure
		}
		if live := child.Live; live != nil {
			if live.Address.Host != ref.Machine || live.Binding != (api.ManagedBinding{Conversation: ready.Thread, Account: api.BoundSubscriber(ready.Account), Epoch: child.ReadyEpoch}) {
				return failure
			}
			var err error
			result.Handle, err = api.EncodeLifecycleReference(*live)
			if err != nil {
				return failure
			}
		} else if child.Operation.Valid() {
			return failure
		} else {
			result.Reason = "saved side chat · select its current conversation"
		}
	}
	return success(result)
}
