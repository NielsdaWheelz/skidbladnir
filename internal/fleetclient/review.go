package fleetclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// Plain visit routes on older gateways reject query parameters. A scoped visit
// therefore fails before admission even when the host runs an older release.
func visitPath(target api.LiveTarget, surface string, store api.StoreIncarnation) string {
	path := "/v2/instances/" + string(target.Address.Instance) + "/" + surface
	if store != "" {
		path += "?storeIncarnation=" + string(store)
	}
	return path
}

func (client *Client) ReviewLivePage(ctx context.Context, target api.LiveTarget, request api.ReviewPageRequest, page *api.ReviewPage) error {
	return client.ReviewScopedPage(ctx, target, "", request, page)
}

func (client *Client) ReviewScopedPage(ctx context.Context, target api.LiveTarget, store api.StoreIncarnation, request api.ReviewPageRequest, page *api.ReviewPage) error {
	if store != "" && !api.ValidUUID(string(store)) {
		return Failed("invalid_input", "not_sent").Error
	}
	binding, managed := target.Binding.(api.ManagedBinding)
	if !managed {
		return Failed("invalid_input", "not_sent").Error
	}
	peer, ok := client.peerByMachine(target.Address.Host)
	if !ok {
		return Failed("machine_unknown", "not_sent").Error
	}
	exact, err := api.EncodeLifecycleReference(target)
	if err != nil {
		return Failed("invalid_input", "not_sent").Error
	}
	body, err := api.EncodeJSON(request)
	if err != nil || len(body) > MaximumInputBytes {
		return Failed("invalid_input", "not_sent").Error
	}
	route := wireRoute{method: http.MethodPost, path: visitPath(target, "review-pages", store), status: http.StatusOK}
	response, failure := client.openBoundResponse(ctx, peer, "managed-visit", route, body, "application/json", exact)
	if failure != nil {
		return failure
	}
	defer response.Body.Close()
	limit := api.PromptResponseLimit + 1
	data, err := io.ReadAll(io.LimitReader(response.Body, int64(limit+1)))
	if err != nil || len(data) > limit {
		return Failed("unavailable", "not_sent").Error
	}
	if response.StatusCode != http.StatusOK {
		if failure := decodeFailure("managed-visit", data, "not_sent", peer.Machine); failure != nil {
			return failure
		}
		return Failed("protocol_error", "not_sent").Error
	}
	if json.Unmarshal(data, page) != nil {
		return Failed("protocol_error", "not_sent").Error
	}
	if page.Epoch != binding.Epoch || page.Conversation == nil || page.Conversation.Thread != binding.Conversation ||
		page.Conversation.Account != binding.Account.Scope() || page.Session != (api.SessionRef{Machine: target.Address.Host, ConversationID: binding.Conversation}) {
		return Failed("SessionIdentityMismatch", "not_sent").Error
	}
	return nil
}

// Review exchanges one document with its named owner. Callers keep the exact
// action id across a lost response and reconcile at the destination before resuming.
func (client *Client) Review(ctx context.Context, machine, method, path string, in, out any) error {
	target, ok := client.peerByMachine(machine)
	if !ok {
		return Failed("machine_unknown", "not_sent").Error
	}
	return client.reviewAt(ctx, target, method, path, in, out)
}

func (client *Client) reviewAt(ctx context.Context, target peer, method, path string, in, out any) error {
	taskID, taskPath := strings.CutPrefix(path, api.AgentDelegationsPath)
	delegation := taskPath && api.ValidUUID(taskID)
	var body []byte
	if in != nil {
		var err error
		body, err = api.EncodeJSON(in)
		if err != nil {
			return Failed("invalid_input", "not_sent").Error
		}
		limit := MaximumInputBytes
		switch input := in.(type) {
		case api.AgentLaunchRequest:
			if input.Assignment != nil {
				limit = api.PromptWireLimit
			}
		case api.ReviewInteractionAnswer:
			limit = api.QuestionAnswerWireLimit
		case api.ReviewDeliveryRequest, api.ReviewEditorEdit:
			limit = api.PromptWireLimit
		default:
			if delegation || strings.HasPrefix(path, "/v1/review-input/") || strings.Contains(path, "/deliveries/") {
				limit = api.PromptWireLimit
			}
		}
		if len(body) > limit {
			return Failed("input_limit", "not_sent").Error
		}
	}
	read := method == http.MethodGet || method == http.MethodPost && (path == "/v1/app-history" || path == "/v2/orchestration/history" || path == api.AgentConversationsPath || path == threadReferencesPath || path == api.AgentWorktreesPath || path == api.ReviewWorkspacePath || path == api.ReviewInputHistoryPath || strings.HasPrefix(path, "/v1/review-pages") || strings.HasSuffix(path, "/terminal/inspect") || strings.HasSuffix(path, "/terminal/grid") || strings.HasSuffix(path, "/terminal/listeners") ||
		strings.Contains(path, "/managed/editor/") && strings.HasSuffix(path, "/receipt") ||
		strings.Contains(path, "/managed/interactions/") && strings.HasSuffix(path, "/answer"))
	if pull, ok := in.(api.ReviewPullRequestQuery); ok {
		read = pull.Operation == ""
	}
	route := wireRoute{method: method, path: path, write: !read, status: http.StatusOK}
	if out == nil {
		route.status = http.StatusNoContent
	}
	operation := "review"
	if _, ok := in.(api.ReviewAttachmentStage); ok {
		// The last page can run a document reader for up to 15 seconds.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 40*time.Second)
		defer cancel()
		operation = "review_held"
	}
	if _, bounded := ctx.Deadline(); bounded && (method == http.MethodGet ||
		method == http.MethodPut && (strings.HasPrefix(path, "/v1/review-context/") || strings.HasPrefix(path, "/v1/agent-sessions/") && strings.HasSuffix(path, "/switch"))) {
		operation = "review_held"
	}
	limit := api.ReviewResponseLimit
	if strings.Contains(path, "/deliveries/") {
		limit = api.ReviewDeliveryResponseLimit
	} else if delegation || strings.Contains(path, "/managed/editor/") || path == "/v1/review-pages" || path == api.ReviewInputHistoryPath {
		limit = api.PromptResponseLimit
	}
	if pull, ok := in.(api.ReviewPullRequestQuery); ok && pull.Selection != nil {
		limit = api.PromptResponseLimit
	}
	if req, ok := in.(api.ReviewPageRequest); ok && req.Kind == "attachment-preview" {
		limit = 2 * api.ReviewPageSize // One base64 page plus its target and response envelope.
	}
	if strings.HasSuffix(path, "/terminal/grid") {
		limit = 8 << 20
	} // The whole visible PTY grid may exceed one review page.
	encoded, failure := client.exchange(ctx, target, operation, route, body, limit)
	if failure != nil {
		return failure
	}
	if out != nil && (bytes.Equal(bytes.TrimSpace(encoded), []byte("null")) || json.Unmarshal(encoded, out) != nil) {
		return Failed("protocol_error", route.dispatch()).Error
	}
	return nil
}

func (client *Client) CheckPassageProtocol(ctx context.Context, machine string) error {
	return client.checkPassageProtocol(ctx, machine, false)
}

func (client *Client) CheckManagedPassageProtocol(ctx context.Context, machine string) error {
	return client.checkPassageProtocol(ctx, machine, true)
}

func (client *Client) checkPassageProtocol(ctx context.Context, machine string, managed bool) error {
	target, ok := client.peerByMachine(machine)
	if !ok {
		return Failed("machine_unknown", "not_sent").Error
	}
	var support api.PassageSupport
	if err := client.Review(ctx, machine, http.MethodGet, "/v1/passage-protocol", nil, &support); err != nil {
		var failure *Failure
		if errors.As(err, &failure) && (failure.Code == "InvalidRequest" || failure.Code == "protocol_error") {
			return &Failure{Code: "PassageProtocolMismatch", Dispatch: "not_sent", Message: target.Label + " needs a skid gateway update."}
		}
		return err
	}
	if support.Gateway != api.PassageProtocol {
		return &Failure{Code: "PassageProtocolMismatch", Dispatch: "not_sent", Message: target.Label + " needs a skid gateway update."}
	}
	if managed && support.Worker != api.PassageProtocol {
		return &Failure{Code: "PassageWorkerMismatch", Dispatch: "not_sent", Message: target.Label + " needs a managed worker update."}
	}
	return nil
}
