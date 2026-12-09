package gateway

import (
	"context"
	"errors"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
)

func (g *Gateway) registerReparent() {
	g.routes.Handle("GET /v2/instances/{instance}/parent-exit", endpoint{HandlerFunc: g.readMovedExit, query: true})
	g.routes.HandleFunc("PUT /v2/instances/{instance}/retired-child", g.settleMovedExit)
	g.routes.Handle("GET /v2/instances/{instance}/parent", endpoint{HandlerFunc: g.readParent, query: true})
	g.routes.HandleFunc("GET /v2/parent-edits/{op}", g.hubParentEdit)
	g.routes.HandleFunc("PUT /v2/parent-edits/{op}", g.hubParentEdit)
	g.routes.HandleFunc("PUT /v2/parent-edits/{op}/abort", g.abortParentEdit)
	g.routes.HandleFunc("PUT /v2/instances/{instance}/parent-edits/{op}", g.participateParentEdit)
}

func (g *Gateway) readParent(w http.ResponseWriter, r *http.Request) {
	t, ok := lifecycleQuery[api.LiveTarget](w, r)
	if !ok {
		return
	}
	if string(t.Address.Instance) != r.PathValue("instance") {
		writeError(w, errorInvalidRequest)
		return
	}
	b, err := g.readOwnedParent(r.Context(), t)
	replyLifecycle(w, b, err)
}

// A service must belong to the same enrolled hub as the caller's grant. In
// particular a recovered member cannot act as the former fleet's coordinator.
func (g *Gateway) enrolledHub(h api.HostCapabilities) bool {
	if g.fleet == nil {
		return false
	}
	l, _ := g.fleet.Watch()
	return l.Hub == h.Host && l.Computer(l.Hub) == h.Enrollment && h.Protocol == api.LifecycleProtocol
}
func (g *Gateway) ownsParent(req api.ReparentRequest) bool {
	if g.fleet == nil {
		return false
	}
	l, _ := g.fleet.Watch()
	return l.FleetID == req.Fleet && l.Hub == req.Hub.Host && l.Computer(l.Hub) == req.Hub.Enrollment && req.Hub.Protocol == api.LifecycleProtocol
}

func (g *Gateway) hubParentEdit(w http.ResponseWriter, r *http.Request) {
	if !g.enrolledHub(g.lifecycle.Capabilities()) {
		writeLifecycleError(w, lifecycle.ErrFamilyChanged)
		return
	}
	if r.Method == http.MethodGet && r.PathValue("op") == "active" {
		result, err := g.lifecycle.ActiveReparent(r.Context())
		result.Historical = result.Historical || !g.ownsParent(result.Request)
		replyLifecycle(w, result, err)
		return
	}
	k, ok := api.ParseOperationKey(r.PathValue("op"))
	if !ok {
		writeError(w, errorInvalidRequest)
		return
	}
	if r.Method == http.MethodGet {
		result, err := g.lifecycle.ParentGrant(r.Context(), k)
		result.Historical = result.Historical || !g.ownsParent(result.Request)
		replyLifecycle(w, result, err)
		return
	}
	req, ok := decodeJSON[api.ReparentRequest](w, r)
	if !ok {
		return
	}
	if !g.ownsParent(req) {
		writeLifecycleError(w, lifecycle.ErrFamilyChanged)
		return
	}
	result, err := g.lifecycle.RunReparent(r.Context(), k, req, g)
	replyLifecycle(w, result, err)
}
func (g *Gateway) abortParentEdit(w http.ResponseWriter, r *http.Request) {
	if !g.enrolledHub(g.lifecycle.Capabilities()) {
		writeLifecycleError(w, lifecycle.ErrFamilyChanged)
		return
	}
	k, ok := api.ParseOperationKey(r.PathValue("op"))
	if !ok {
		writeError(w, errorInvalidRequest)
		return
	}
	req, ok := decodeJSON[api.ReparentRequest](w, r)
	if !ok {
		return
	}
	if !g.ownsParent(req) {
		writeLifecycleError(w, lifecycle.ErrFamilyChanged)
		return
	}
	result, err := g.lifecycle.AbortReparent(r.Context(), k, req, g)
	replyLifecycle(w, result, err)
}
func (g *Gateway) participateParentEdit(w http.ResponseWriter, r *http.Request) {
	q, ok := decodeJSON[api.ReparentParticipant](w, r)
	if !ok {
		return
	}
	if q.Grant.Operation.String() != r.PathValue("op") || string(q.Member.Target.Address.Instance) != r.PathValue("instance") {
		writeError(w, errorInvalidRequest)
		return
	}
	out, err := g.acceptParent(r.Context(), q)
	replyLifecycle(w, out, err)
}
func (g *Gateway) acceptParent(ctx context.Context, q api.ReparentParticipant) (api.ReparentAck, error) {
	h := q.Grant.Hub
	if !g.ownsParent(q.Grant.Request) || q.Grant.Request.Hub != h {
		return api.ReparentAck{}, lifecycle.ErrFamilyChanged
	}
	var proof api.ReparentReceipt
	var err error
	if h.Host == g.machine.String() {
		proof, err = g.lifecycle.ParentGrant(ctx, q.Grant.Operation)
	} else {
		proof, err = g.peers.ObserveReparent(ctx, h, q.Grant.Operation)
	}
	if err != nil {
		return api.ReparentAck{}, err
	}
	return g.lifecycle.AcceptReparent(ctx, q, proof)
}
func (g *Gateway) readOwnedParent(ctx context.Context, t api.LiveTarget) (api.ParentBinding, error) {
	if g.peers == nil {
		return g.lifecycle.ReadFamilyParent(ctx, t, nil)
	}
	return g.lifecycle.ReadFamilyParent(ctx, t, g.peers.Family)
}
func (g *Gateway) ReadLifecycleParent(ctx context.Context, t api.LiveTarget) (api.ParentBinding, error) {
	if t.Address.Host == g.machine.String() {
		return g.readOwnedParent(ctx, t)
	}
	b, err := g.peers.ReadLifecycleParent(ctx, t)
	var failure *fleetclient.Failure
	if errors.As(err, &failure) && (failure.Code == "LifecycleConflict" || failure.Code == "OperationUnobserved") {
		err = lifecycle.ErrFamilyChanged
	}
	return b, err
}
func (g *Gateway) DeliverReparent(ctx context.Context, q api.ReparentParticipant) (api.ReparentAck, error) {
	if q.Member.Target.Address.Host == g.machine.String() {
		return g.acceptParent(ctx, q)
	}
	return g.peers.DeliverReparent(ctx, q)
}

func (g *Gateway) readMovedExit(w http.ResponseWriter, r *http.Request) {
	p, ok := lifecycleQuery[api.ParentEndpoint](w, r)
	if !ok {
		return
	}
	if string(p.Target.Address.Instance) != r.PathValue("instance") {
		writeError(w, errorInvalidRequest)
		return
	}
	out, err := g.lifecycle.MovedExit(r.Context(), p)
	replyLifecycle(w, out, err)
}
func (g *Gateway) settleMovedExit(w http.ResponseWriter, r *http.Request) {
	b, ok := decodeJSON[api.ParentBinding](w, r)
	if !ok {
		return
	}
	if b.Parent == nil || string(b.Parent.Target.Address.Instance) != r.PathValue("instance") {
		writeError(w, errorInvalidRequest)
		return
	}
	out, err := g.lifecycle.SettleMovedExit(r.Context(), b, g.peers)
	replyLifecycle(w, out, err)
}
