package fleetclient

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (client *Client) SearchConversations(ctx context.Context, machine, profile, cwd, query, shelf string) Result {
	return client.conversationPage(ctx, machine, api.AgentConversationsRequest{Profile: profile, CWD: cwd, Query: query, Shelf: shelf})
}

func (client *Client) ResumeConversations(ctx context.Context, machine, profile, cwd, query, shelf, cursor string) Result {
	return client.conversationPage(ctx, machine, api.AgentConversationsRequest{
		Profile: profile, CWD: cwd, Query: query, Shelf: shelf, Cursor: cursor, ClosedOnly: true,
	})
}

func (client *Client) conversationPage(ctx context.Context, machine string, in api.AgentConversationsRequest) Result {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	var page api.AgentConversationPage
	if err := client.Review(ctx, machine, http.MethodPost, api.AgentConversationsPath, in, &page); err != nil {
		return reviewFailure(err)
	}
	return success(page)
}

func (client *Client) threadReferences(ctx context.Context, ref Reference, query string) Result {
	view, err := client.managedView(ctx, ref, nil, "")
	if err != nil {
		return reviewFailure(err)
	}
	if !api.ValidConversationID(view.EnvironmentID) || !slices.Contains(view.Capabilities, api.ManagedSessionProtocol) ||
		!slices.Contains(view.Capabilities, api.ReviewThreadReferencesCapability) {
		return Failed("ReviewThreadReferencesUnavailable", "not_sent")
	}
	out, err := client.ReviewThreadReferences(ctx, *view.Target, view.Epoch, query)
	if err != nil {
		return reviewFailure(err)
	}
	return success(out)
}

func (client *Client) ChangeConversation(ctx context.Context, machine, id string, in api.AgentConversationAction) (api.AgentConversationActionReceipt, error) {
	return client.savedConversationReceipt(ctx, machine, id, http.MethodPut, in)
}

func (client *Client) ObserveConversationChange(ctx context.Context, machine, id string) (api.AgentConversationActionReceipt, error) {
	return client.savedConversationReceipt(ctx, machine, id, http.MethodGet, nil)
}

func (client *Client) savedConversationReceipt(ctx context.Context, machine, id, method string, in any) (api.AgentConversationActionReceipt, error) {
	var receipt api.AgentConversationActionReceipt
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	if !api.ValidUUID(id) {
		return receipt, Failed("invalid_input", "not_sent").Error
	}
	err := client.Review(ctx, machine, method, api.AgentConversationActionsPath+id, in, &receipt)
	// Earlier gateways reject this well-formed GET as InvalidRequest. A host with
	// observation returns ConversationActionNotFound only for an absent claim.
	var failure *Failure
	if method == http.MethodGet && errors.As(err, &failure) && failure.Code == "InvalidRequest" {
		return receipt, Failed("ConversationObservationUnsupported", "not_sent").Error
	}
	if err == nil && (receipt.ActionID != id || (receipt.State != "applied" && receipt.State != "observed" && receipt.State != "unknown" && receipt.State != "refused" && receipt.State != "conflict")) {
		return api.AgentConversationActionReceipt{}, Failed("invalid_response", "unknown").Error
	}
	return receipt, err
}
