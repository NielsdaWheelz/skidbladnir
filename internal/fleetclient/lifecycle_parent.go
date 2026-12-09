package fleetclient

import (
	"context"
	"errors"
	"net/http"
	"reflect"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (c *Client) ReadLifecycleParent(ctx context.Context, t api.LiveTarget) (api.ParentBinding, error) {
	b, err := lifecycleJSON[api.ParentBinding](ctx, c, t.Address.Host, t.Address.Enrollment, http.MethodGet, "/v2/instances/"+string(t.Address.Instance)+"/parent", t)
	if err == nil && (b.Child.Target != t || !b.Child.Valid() || !b.Child.Session().Valid() || b.Revision == "" || b.Parent != nil && (!b.Parent.Valid() || !b.Parent.Session().Valid() || b.Child.Session() == b.Parent.Session())) {
		err = errors.New("invalid exact parent receipt")
	}
	return b, err
}
func (c *Client) ReparentAuthority(ctx context.Context) (api.HostCapabilities, string, error) {
	t := c.hubTarget()
	caps, err := c.LifecycleCapabilities(ctx, t.Machine)
	if err != nil {
		return caps, "", err
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.quotaLocal.Hub != caps.Host || c.quotaLocal.Computer(caps.Host) != caps.Enrollment {
		return caps, "", errors.New("hub enrollment changed")
	}
	return caps, c.quotaLocal.FleetID, nil
}

func parentReceipt(r api.ReparentReceipt, h api.HostCapabilities, k api.OperationKey, e error) (api.ReparentReceipt, error) {
	if e != nil {
		return r, e
	}
	if (!r.Historical && r.Hub != h || r.Historical && (r.Hub.Host != h.Host || r.Hub.Enrollment != h.Enrollment)) || r.Operation != k || !r.Request.Valid() {
		return r, errors.New("unverified hub grant")
	}
	switch r.Phase {
	case "checking", "preparing", "aborting", "committing", "releasing", "done", "aborted":
		return r, nil
	}
	return r, errors.New("unknown hub grant decision")
}
func (c *Client) LifecycleReparent(ctx context.Context, h api.HostCapabilities, k api.OperationKey, request api.ReparentRequest) (api.ReparentReceipt, error) {
	if k.Incarnation != h.StoreIncarnation || request.Hub != h || !request.Addressed() {
		return api.ReparentReceipt{}, errors.New("invalid parent edit")
	}
	r, err := lifecycleJSON[api.ReparentReceipt](ctx, c, h.Host, h.Enrollment, http.MethodPut, "/v2/parent-edits/"+k.String(), request)
	if err == nil && !reflect.DeepEqual(r.Request, request) {
		return r, errors.New("parent edit receipt changed")
	}
	return parentReceipt(r, h, k, err)
}
func (c *Client) ObserveReparent(ctx context.Context, h api.HostCapabilities, k api.OperationKey) (api.ReparentReceipt, error) {
	r, err := lifecycleCall[api.ReparentReceipt](ctx, c, h.Host, h.Enrollment, http.MethodGet, "/v2/parent-edits/"+k.String(), nil)
	return parentReceipt(r, h, k, err)
}
func (c *Client) ActiveReparent(ctx context.Context, h api.HostCapabilities) (api.ReparentReceipt, error) {
	r, err := lifecycleCall[api.ReparentReceipt](ctx, c, h.Host, h.Enrollment, http.MethodGet, "/v2/parent-edits/active", nil)
	return parentReceipt(r, h, r.Operation, err)
}
func (c *Client) AbortReparent(ctx context.Context, k api.OperationKey, request api.ReparentRequest) (api.ReparentReceipt, error) {
	h := request.Hub
	r, err := lifecycleJSON[api.ReparentReceipt](ctx, c, h.Host, h.Enrollment, http.MethodPut, "/v2/parent-edits/"+k.String()+"/abort", request)
	r, err = parentReceipt(r, h, k, err)
	if err == nil && !reflect.DeepEqual(r.Request, request) {
		return r, errors.New("parent edit receipt changed")
	}
	return r, err
}

func (c *Client) DeliverReparent(ctx context.Context, q api.ReparentParticipant) (api.ReparentAck, error) {
	a := q.Member.Target.Address
	return lifecycleJSON[api.ReparentAck](ctx, c, a.Host, a.Enrollment, http.MethodPut, "/v2/instances/"+string(a.Instance)+"/parent-edits/"+q.Grant.Operation.String(), q)
}

func (c *Client) ReadMovedExit(ctx context.Context, child api.ParentEndpoint) (api.MovedExit, error) {
	a := child.Target.Address
	return lifecycleJSON[api.MovedExit](ctx, c, a.Host, a.Enrollment, http.MethodGet, "/v2/instances/"+string(a.Instance)+"/parent-exit", child)
}
func (c *Client) SettleMovedExit(ctx context.Context, b api.ParentBinding) (api.MovedExit, error) {
	a := b.Parent.Target.Address
	return lifecycleJSON[api.MovedExit](ctx, c, a.Host, a.Enrollment, http.MethodPut, "/v2/instances/"+string(a.Instance)+"/retired-child", b)
}
