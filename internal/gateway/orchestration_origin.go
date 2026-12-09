package gateway

import (
	"context"
	"net/http"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/process"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

const orchestrationCallerPath = "/v2/orchestration/callers/"

func (g *Gateway) readOrchestrationCaller(w http.ResponseWriter, r *http.Request) {
	pid, err := strconv.ParseInt(r.PathValue("pid"), 10, 32)
	caller := api.OrchestrationCaller{PID: pid, Started: r.PathValue("started")}
	if err != nil || !caller.Valid() {
		reviewError(w, review.ErrInvalid)
		return
	}
	sender, ok := g.orchestrationCaller(r.Context(), caller)
	switch {
	case ok:
		reviewResult(w, sender, nil)
	case sender.Address.Valid():
		writeError(w, apiError{api.Error{Code: "ManagedCallerTurnUnproved", Message: "could not observe the calling conversation's turn", Dispatch: "not_sent"}, http.StatusServiceUnavailable})
	default:
		writeError(w, apiError{api.Error{Code: "ManagedCallerUnavailable", Message: "no proven managed calling conversation"}, http.StatusNotFound})
	}
}

func (g *Gateway) orchestrationCaller(ctx context.Context, caller api.OrchestrationCaller) (api.OrchestrationSender, bool) {
	proc, err := process.Observe(process.PID(caller.PID))
	if err != nil || string(proc.StartIdentity) != caller.Started {
		return api.OrchestrationSender{}, false
	}
	for proc.PID > 1 && ctx.Err() == nil {
		env, err := process.ObserveEnvironment(proc)
		if err == nil && env["SKID_MANAGED_SOCKET"] != "" {
			thread := env["SKID_RESUME_THREAD"]
			if thread == "" {
				thread = env["SKID_LAUNCH_ID"]
			}
			if api.ValidAgentThread(thread) {
				session, actor, err := g.conversationActor(ctx, thread)
				if err == nil && session.Agent != nil && session.Agent.WorkerSocket == env["SKID_MANAGED_SOCKET"] &&
					actor.Foreground.PID == int64(proc.PID) && actor.Foreground.StartIdentity == string(proc.StartIdentity) {
					caps := g.lifecycle.Capabilities()
					saved := api.SavedAddress{Host: caps.Host, Enrollment: caps.Enrollment,
						Conversation: api.ReviewConversation{Thread: thread, Provider: actor.Foreground.Provider, Account: actor.Account}}
					origin := api.OrchestrationSender{Address: saved, Incarnation: caps.StoreIncarnation}
					parent, err := managedworker.Call(ctx, session.Agent.WorkerSocket, managedworker.Request{Op: "delegation-parent"})
					if err != nil || parent.SessionProtocol != api.ManagedSessionProtocol || parent.Thread != thread ||
						!api.ValidUUID(parent.Epoch) {
						return origin, false
					}
					if parent.CurrentRoot != "" {
						turn := api.OrchestrationTurn{Conversation: saved, WriterEpoch: parent.Epoch, ReceivingTurn: parent.CurrentRoot}
						if !turn.Valid() {
							return origin, false
						}
						origin.Turn = &turn
					}
					return origin, saved.Valid()
				}
			}
		}
		if proc.ParentPID <= 1 || proc.ParentPID == proc.PID {
			break
		}
		proc, err = process.Observe(proc.ParentPID)
		if err != nil {
			break
		}
	}
	return api.OrchestrationSender{}, false
}

func (g *Gateway) verifyOrchestrationSender(r *http.Request, origin api.OrchestrationSender, caller api.OrchestrationCaller) bool {
	member, err := g.fleet.Authenticate(r)
	if err != nil || member.Kind != "computer" || !origin.Address.Valid() || !api.ValidUUID(string(origin.Incarnation)) || !caller.Valid() || member.Machine != origin.Address.Host || g.lifecycleOwner(r) != origin.Address.Enrollment {
		return false
	}
	if origin.Address.Host == g.machine.String() {
		actual, ok := g.orchestrationCaller(r.Context(), caller)
		return ok && sameOrchestrationSender(actual, origin)
	}
	var actual api.OrchestrationSender
	path := orchestrationCallerPath + strconv.FormatInt(caller.PID, 10) + "/" + caller.Started
	err = g.peers.Review(r.Context(), origin.Address.Host, http.MethodGet, path, nil, &actual)
	return err == nil && sameOrchestrationSender(actual, origin)
}

func sameOrchestrationSender(a, b api.OrchestrationSender) bool {
	return a.Address == b.Address && a.Incarnation == b.Incarnation && (a.Turn == nil && b.Turn == nil ||
		a.Turn != nil && b.Turn != nil && *a.Turn == *b.Turn)
}
