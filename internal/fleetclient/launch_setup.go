package fleetclient

import (
	"context"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (c *Client) NativeLaunchSetup(ctx context.Context, target api.LiveTarget) (api.NativeLaunchSetup, error) {
	var setup api.NativeLaunchSetup
	_, native := target.BindingTarget()
	bound, err := api.EncodeLifecycleReference(target)
	if !native || err != nil {
		return setup, Failed("SessionIdentityMismatch", "not_sent").Error
	}
	address := target.Address
	host, ok := c.lifecyclePeer(address.Host, address.Enrollment)
	if !ok {
		return setup, Failed("machine_enrollment_changed", "not_sent").Error
	}
	route := wireRoute{method: http.MethodGet, status: http.StatusOK,
		path: "/v2/instances/" + string(address.Instance) + "?" + api.NativeLaunchSetupQuery}
	data, failure := c.exchangeBound(ctx, host, "native-launch-setup", route, nil, api.RequestBodyLimit, bound)
	if failure != nil {
		return setup, failure
	}
	if strictjson.Decode(data, &setup) != nil || !setup.Valid() {
		return api.NativeLaunchSetup{}, Failed("protocol_error", "not_sent").Error
	}
	if setup.Target != target {
		return api.NativeLaunchSetup{}, Failed("SessionIdentityMismatch", "not_sent").Error
	}
	return setup, nil
}
