package fleetclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (c *Client) CreateCheckoutPullRequest(ctx context.Context, host api.LaunchHostCapabilities, target api.LiveTarget, request api.CheckoutCreatePRRequest) Result {
	if host.Checkout != api.CheckoutProtocol || host.Host != target.Address.Host ||
		host.Enrollment != target.Address.Enrollment || !target.Valid() || !request.Action.Key.Valid() ||
		!api.ValidUUID(string(host.StoreIncarnation)) || !api.ValidUUID(request.Action.ID) {
		return Failed("CheckoutProtocolMismatch", "not_sent")
	}
	p, ok := c.lifecyclePeer(host.Host, host.Enrollment)
	if !ok {
		return Failed("machine_enrollment_changed", "not_sent")
	}
	data, err := api.EncodeJSON(request)
	if err != nil {
		return Failed("invalid_input", "not_sent")
	}
	body, err := api.EncodeJSON(api.CheckoutEnvelope{Incarnation: host.StoreIncarnation, Target: target, Request: data})
	if err != nil {
		return Failed("invalid_input", "not_sent")
	}
	route := wireRoute{
		method: http.MethodPost, path: "/v2/instances/" + string(target.Address.Instance) + "/checkout/action", write: true,
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	response, failure := c.openResponse(ctx, p, "checkout_action", route, body, "application/json")
	if failure != nil {
		return Result{Error: failure}
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusAccepted || response.StatusCode == http.StatusConflict {
		kind, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
		var receipt api.CheckoutReceipt
		encoded, err := io.ReadAll(io.LimitReader(response.Body, api.RequestBodyLimit+1))
		if err == nil && len(encoded) <= api.RequestBodyLimit && kind == "application/json" &&
			strictjson.Decode(encoded, &receipt) == nil && receipt.Matches(host.StoreIncarnation, target, request.Action.Key.Worktree, request.Action.ID) {
			if response.StatusCode == http.StatusAccepted && receipt.Phase == api.CheckoutAccepted ||
				response.StatusCode == http.StatusConflict && receipt.Phase == api.CheckoutRefused {
				return success(receipt)
			}
		}
	}
	return Failed("checkout_outcome_unknown", "unknown")
}

func (c *Client) CheckoutRun(ctx context.Context, host api.LaunchHostCapabilities, target api.LiveTarget, req api.CheckoutRunRequest) Result {
	if host.Checkout != api.CheckoutProtocol || host.Host != target.Address.Host ||
		host.Enrollment != target.Address.Enrollment || !target.Valid() || !req.Valid() || !api.ValidUUID(string(host.StoreIncarnation)) {
		return Failed("CheckoutProtocolMismatch", "not_sent")
	}
	data, err := api.EncodeJSON(req)
	if err != nil {
		return Failed("invalid_input", "not_sent")
	}
	body, err := lifecycleJSON[json.RawMessage](ctx, c, host.Host, host.Enrollment, http.MethodPost,
		"/v2/instances/"+string(target.Address.Instance)+"/checkout/read",
		api.CheckoutEnvelope{Incarnation: host.StoreIncarnation, Target: target, Request: data})
	if err != nil {
		var failure *Failure
		if errors.As(err, &failure) {
			return Result{Error: failure}
		}
		return Failed("protocol_error", "not_sent")
	}
	var receipt api.CheckoutReceipt
	if strictjson.Decode(body, &receipt) != nil || !receipt.Matches(host.StoreIncarnation, target, req.Worktree, req.ID) ||
		receipt.Phase == api.CheckoutAccepted || receipt.Phase == api.CheckoutRefused {
		return Failed("protocol_error", "not_sent")
	}
	return success(receipt)
}
