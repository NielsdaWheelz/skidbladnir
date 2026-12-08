package fleetclient

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (c *Client) nativeFirstInput(ctx context.Context, live api.LiveTarget, key api.OperationKey, text *string) (api.NativeFirstInputReceipt, *Failure) {
	var receipt api.NativeFirstInputReceipt
	encoded, err := api.EncodeLifecycleReference(live)
	if err != nil || !key.Valid() {
		return receipt, Failed("SessionIdentityMismatch", "not_sent").Error
	}
	if _, owned := live.Binding.(api.OwnedBinding); !owned {
		return receipt, Failed("SessionIdentityMismatch", "not_sent").Error
	}
	host, ok := c.lifecyclePeer(live.Address.Host, live.Address.Enrollment)
	if !ok {
		return receipt, Failed("machine_enrollment_changed", "not_sent").Error
	}
	route := wireRoute{
		method: http.MethodGet, status: http.StatusOK,
		path: "/v2/instances/" + string(live.Address.Instance) + "/native-first-inputs/" + key.String(),
	}
	var body []byte
	if text != nil {
		route.method, route.write = http.MethodPut, true
		body, err = api.EncodeJSON(struct {
			Text string `json:"text"`
		}{*text})
		if err != nil || len(body) > api.PromptWireLimit {
			return receipt, Failed("input_limit", "not_sent").Error
		}
	}
	data, failure := c.exchangeBound(ctx, host, "native-first-input", route, body, api.RequestBodyLimit, encoded)
	if failure != nil {
		return receipt, failure
	}
	if strictjson.Decode(data, &receipt) != nil || receipt.InputID != key.ID ||
		receipt.SHA256 != "" && !api.ValidSHA256(receipt.SHA256) ||
		receipt.State == api.NativeInputAccepted && (!api.ValidUUID(receipt.ConversationID) || receipt.SHA256 == "") {
		return receipt, Failed("protocol_error", route.dispatch()).Error
	}
	switch receipt.State {
	case api.NativeInputAccepted, api.NativeInputRefused, api.NativeInputUnresolved, api.NativeInputWaiting:
		return receipt, nil
	default:
		return receipt, Failed("protocol_error", route.dispatch()).Error
	}
}

func (c *Client) sendNativeFirstInput(ctx context.Context, birth ManagedLaunch, value StartResult, text string, included bool) Result {
	if birth.Live == nil || birth.FirstInputID != value.InputID {
		value.Failure = Failed("SessionIdentityMismatch", "not_sent").Error
		return success(value)
	}
	key := api.OperationKey{Incarnation: birth.Operation.Incarnation, ID: value.InputID}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(text)))
	value.ReplyAddressIncluded = &included
	write := &text
	for {
		receipt, failure := c.nativeFirstInput(ctx, *birth.Live, key, write)
		if failure != nil {
			value.Failure = failure
			if failure.Dispatch != "not_sent" || write == nil {
				value.Prompt = "unknown"
			}
			return success(value)
		}
		if receipt.SHA256 != "" && receipt.SHA256 != digest {
			value.Failure = Failed("SessionIdentityMismatch", "unknown").Error
			value.Prompt = "unknown"
			return success(value)
		}
		switch receipt.State {
		case api.NativeInputAccepted:
			value.Prompt = "accepted"
			return success(value)
		case api.NativeInputRefused:
			value.Failure = Failed("native_first_input_refused", "not_sent").Error
			value.Failure.Message = receipt.Reason
			return success(value)
		case api.NativeInputUnresolved:
			write, value.Prompt = nil, "unknown"
		case api.NativeInputWaiting:
			// Readiness may be retried with the original bytes before contact.
		default:
			value.Failure = Failed("protocol_error", "unknown").Error
			value.Prompt = "unknown"
			return success(value)
		}
		select {
		case <-ctx.Done():
			value.Failure = Failed("readiness_timeout", "not_sent").Error
			if write == nil {
				value.Failure = Failed("native_first_input_unresolved", "unknown").Error
			}
			return success(value)
		case <-time.After(100 * time.Millisecond):
		}
	}
}
