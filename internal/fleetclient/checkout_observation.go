package fleetclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (c *Client) CheckoutObservation(ctx context.Context, authority api.LaunchHostCapabilities, target api.LiveTarget, part string, key *api.CheckoutKey) Result {
	request := api.CheckoutReadRequest{Kind: part, Key: key}
	if authority.Host == "" {
		return Result{Error: &Failure{Code: "CheckoutUnavailable", Message: "checkout host unavailable", Dispatch: "not_sent"}}
	}
	if authority.Checkout != api.CheckoutProtocol {
		return Result{Error: &Failure{Code: "CheckoutProtocolMismatch", Message: "checkout update required", Dispatch: "not_sent"}}
	}
	if !request.Valid() || !target.Valid() || authority.Host != target.Address.Host || authority.Enrollment != target.Address.Enrollment || !api.ValidUUID(string(authority.StoreIncarnation)) {
		return Failed("protocol_error", "not_sent")
	}
	data, err := api.EncodeJSON(request)
	if err != nil {
		return Failed("protocol_error", "not_sent")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	body, err := lifecycleJSON[json.RawMessage](ctx, c, authority.Host, authority.Enrollment, http.MethodPost, "/v2/instances/"+string(target.Address.Instance)+"/checkout/read", api.CheckoutEnvelope{Incarnation: authority.StoreIncarnation, Target: target, Request: data})
	if err != nil {
		var failure *Failure
		if errors.As(err, &failure) {
			return Result{Error: failure}
		}
		return Failed("protocol_error", "not_sent")
	}
	var o checkout.Observation
	if strictjson.Decode(body, &o) != nil || o.Incarnation != authority.StoreIncarnation || o.Target != target || o.Part != part || o.ObservedAt.IsZero() || key != nil && (o.Key == nil || *key != *o.Key) || !o.Valid() {
		return Failed("protocol_error", "not_sent")
	}
	if o.Part == "detail" && o.State == "ready" {
		for _, f := range o.Report.Repository.Files {
			if !slices.Contains([]string{"M", "A", "D", "R", "N", "U"}, f.Code) {
				return Failed("protocol_error", "not_sent")
			}
		}
		normalizeLineCounts(o.Report.Repository)
	}
	return success(o)
}
