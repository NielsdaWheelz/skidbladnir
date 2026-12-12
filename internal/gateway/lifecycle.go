package gateway

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

var errorLifecycleVersion = apiError{api.Error{Code: "LifecycleProtocolMismatch", Message: "update required"}, http.StatusConflict}

func (g *Gateway) registerLifecycleRoutes() {
	retired := endpoint{HandlerFunc: func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, errorLifecycleVersion)
	}, notSent: true}
	for _, route := range []string{
		"GET /v1/sessions", "POST /v1/sessions", "DELETE /v1/sessions/{tmuxId}", "POST /v1/sessions/{tmuxId}/shell",
		"POST /v1/sessions/{tmuxId}/checkout", "POST /v1/sessions/{tmuxId}/checkout/steps",
		"POST /v1/sessions/{tmuxId}/branch", "GET /v1/sessions/{tmuxId}/terminal", "POST /v1/sessions/{tmuxId}/terminal/close",
		"PUT /v1/agent-sessions/{launchId}", "GET /v1/agent-sessions/{launchId}",
		"PUT /v1/agent-sessions/{launchId}/switch", "GET /v1/agent-sessions/{launchId}/switch",
	} {
		g.routes.Handle(route, retired)
	}
	g.routes.HandleFunc("POST /v2/instances/{instance}/checkout/read", g.readCheckoutObservation)
	g.routes.Handle("POST /v2/instances/{instance}/checkout/action", endpoint{HandlerFunc: g.startCheckoutAction, notSent: true})
	g.routes.HandleFunc("GET /v2/capabilities", g.lifecycleCapabilities)
	g.routes.HandleFunc("GET /v2/handoffs/{id}", g.observeHandoff)
	g.routes.Handle("GET /v2/instances/{instance}", endpoint{HandlerFunc: g.lifecycleInstance, query: true})
	g.routes.Handle("GET /v2/instances/{instance}/terminal", endpoint{HandlerFunc: g.openLifecycleTerminal, query: true})
	g.routes.Handle("POST /v2/instances/{instance}/review-pages", endpoint{HandlerFunc: g.openLifecycleManagedView, query: true})
	g.routes.HandleFunc("PUT /v2/instances/{instance}/native-first-inputs/{op}", g.nativeFirstInput)
	g.routes.HandleFunc("GET /v2/instances/{instance}/native-first-inputs/{op}", g.nativeFirstInput)
	g.routes.Handle("GET /v2/current", endpoint{HandlerFunc: g.readLifecycleCurrent, query: true})
	g.routes.HandleFunc("GET /v2/current/watch", g.watchLifecycleCurrent)
	g.routes.HandleFunc("PUT /v2/launches/{op}", g.lifecycleLaunch)
	g.routes.HandleFunc("GET /v2/launches/{op}", g.lifecycleLaunch)
	g.routes.Handle("GET "+orchestrationSubjectPath, endpoint{HandlerFunc: g.observeOrchestration, query: true, notSent: true})
	g.routes.Handle("GET "+orchestrationSubjectPath+"/result", endpoint{HandlerFunc: g.orchestrationResult, query: true, notSent: true})
	g.routes.Handle("DELETE "+orchestrationSubjectPath+"/result", endpoint{HandlerFunc: g.orchestrationResult, notSent: true})
	g.routes.HandleFunc("PUT /v2/orchestration/stops/{op}", g.stopOrchestration)
	g.routes.Handle("POST /v2/orchestration/history", endpoint{HandlerFunc: g.orchestrationHistory, notSent: true})
	g.routes.Handle("GET "+orchestrationCallerPath+"{pid}/{started}", endpoint{HandlerFunc: g.readOrchestrationCaller, notSent: true})
	g.routes.HandleFunc("PUT "+orchestrationPeerNotes+"{id}", g.receiveOrchestrationNote)
	g.routes.HandleFunc("PUT "+orchestrationSubjectPath+"/replies/{reply}", g.replyOrchestration)
	g.routes.HandleFunc("PUT "+api.AgentDelegationsPath+"{id}/completion", g.delegatedCompletion)
	g.routes.HandleFunc("PUT "+api.AgentDelegationsPath+"{id}/followup", g.delegatedFollowup)
	if g.lifecycle != nil {
		g.current = sessions.NewCurrentService(g.lifecycle)
		g.launches = lifecycle.LaunchService{Store: g.lifecycle, Runtime: g.sessions}
	}
}

func (g *Gateway) lifecycleCapabilities(w http.ResponseWriter, _ *http.Request) {
	if g.lifecycle == nil {
		writeError(w, errorLifecycleVersion)
		return
	}
	caps := api.HostAdvertisement{HostIdentity: g.lifecycle.Identity(), CurrentProtocol: api.CurrentProtocol,
		Checkout: api.CheckoutProtocol, ManagedOrchestration: api.ManagedOrchestrationProtocol, Requests: api.RequestsCapability,
		LaunchProfiles: make(map[string]api.EnrollmentScope),
	}
	for _, profile := range g.sessions.Profiles() {
		if profile.Provider != "" {
			caps.LaunchProfiles[string(profile.Key)] = api.EnrollmentScope(agentruntime.ConfiguredAccountScope(profile))
		}
	}
	writeJSON(w, http.StatusOK, caps, nil)
}

func (g *Gateway) lifecycleInstance(w http.ResponseWriter, r *http.Request) {
	switch r.URL.RawQuery {
	case "":
	case api.NativeLaunchSetupQuery:
		g.nativeLaunchSetup(w, r)
		return
	default:
		writeError(w, errorInvalidRequest)
		return
	}
	id := r.PathValue("instance")
	if !api.ValidUUID(id) {
		writeError(w, errorInvalidRequest)
		return
	}
	target, err := g.lifecycle.Target(r.Context(), api.InstanceID(id))
	switch {
	case errors.Is(err, lifecycle.ErrEnded):
		writeError(w, apiError{api.Error{Code: "InstanceEnded", Message: "this session ended"}, http.StatusGone})
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, errorSessionNotFound)
	case errors.Is(err, lifecycle.ErrPendingBinding):
		writeError(w, apiError{api.Error{Code: "InstancePending", Message: err.Error()}, http.StatusServiceUnavailable})
	case errors.Is(err, lifecycle.ErrBinding):
		writeError(w, errorSessionIdentityMismatch)
	case err != nil:
		writeError(w, errorInternal)
	default:
		writeJSON(w, http.StatusOK, target, nil)
	}
}

func (g *Gateway) nativeLaunchSetup(w http.ResponseWriter, r *http.Request) {
	if r.ContentLength != 0 {
		writeError(w, errorInvalidRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), terminalStartupTimeout)
	defer cancel()
	target, ok := g.admitLifecycleTarget(w, r.WithContext(ctx))
	if !ok {
		return
	}
	setup, err := g.sessions.NativeLaunchSetup(ctx, target)
	if err != nil {
		writeError(w, terminalFailure(err))
		return
	}
	if !setup.Valid() {
		writeError(w, errorTerminalUnavailable)
		return
	}
	writeJSONWithin(w, http.StatusOK, setup, api.RequestBodyLimit, &errorRequestTooLarge)
}

func (g *Gateway) lifecycleOwner(r *http.Request) string {
	id, _ := r.Context().Value(deviceContextKey{}).(string)
	if strings.HasPrefix(id, "local-") {
		return g.lifecycle.Identity().Enrollment
	}
	return id
}

func (g *Gateway) lifecycleLaunch(w http.ResponseWriter, r *http.Request) {
	key, ok := api.ParseOperationKey(r.PathValue("op"))
	if !ok || g.sessions == nil {
		writeError(w, errorInvalidRequest)
		return
	}
	var receipt api.LifecycleLaunchReceipt
	var err error
	if r.Method == http.MethodGet {
		receipt, err = g.launches.Get(r.Context(), g.lifecycleOwner(r), key)
	} else {
		contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if contentType != "application/json" {
			writeError(w, errorInvalidRequest)
			return
		}
		body, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, api.PromptWireLimit))
		if readErr != nil {
			writeError(w, errorRequestTooLarge)
			return
		}
		command, decodeErr := api.DecodeCreateCommand(body)
		if decodeErr != nil {
			writeError(w, errorInvalidRequest)
			return
		}
		var assignmentCaller string
		var admit func(context.Context) error
		if agent, ok := command.(api.AgentCreate); ok {
			options := agent.Options
			switch {
			case options.Assignment != nil:
				member, err := g.fleet.Authenticate(r)
				if err != nil {
					writeError(w, errorUnauthenticated)
					return
				}
				assignmentCaller = member.DeviceID
				admit = func(ctx context.Context) error {
					a := options.Assignment
					if !options.ValidAssignment(api.AssignmentLaunchID(a.InputID)) ||
						a.Parent != nil && agent.Placement == nil {
						return lifecycle.ErrLaunchCommand
					}
					if a.Parent != nil {
						return g.checkDelegatedAssignment(ctx, member.Machine, options)
					}
					return nil
				}
			case options.DelegationModes != nil:
				admit = func(ctx context.Context) error {
					if agent.Placement == nil {
						return lifecycle.ErrLaunchCommand
					}
					parent := lifecycleSessionRef(agent.Placement.Parent)
					options.Parent = &parent
					return g.checkDelegatedBirth(ctx, key.ID, options)
				}
			}
		}
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		receipt, err = g.launches.Put(ctx, g.lifecycleOwner(r), assignmentCaller, key, command, admit)
	}
	if err != nil {
		writeLifecycleError(w, err)
		return
	}
	// An older receipt may predate the saved address. A still-held writer
	// can prove it without opening that conversation.
	if receipt.Saved == nil && receipt.Target != nil {
		if binding, ok := receipt.Target.Binding.(api.ManagedBinding); ok {
			if saved, err := g.lifecycle.Writer(r.Context(), receipt.Target.Address.Instance); err == nil && saved.Thread == binding.Conversation && saved.Account == binding.Account.Scope() {
				receipt.Saved = &api.SavedAddress{Host: receipt.Target.Address.Host, Enrollment: receipt.Target.Address.Enrollment, Conversation: saved}
			}
		}
	}
	if receipt.FirstInput != nil {
		inputRequest := r
		if r.Method == http.MethodPut {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 12*time.Second)
			defer cancel()
			inputRequest = r.Clone(ctx)
		}
		receipt, err = g.launchFirstInput(inputRequest, receipt)
		if err != nil {
			writeLifecycleError(w, err)
			return
		}
	}
	if receipt.Effects != nil {
		presented := presentAgentLaunch(*receipt.Effects)
		receipt.Effects = &presented
	}
	status := http.StatusOK
	if receipt.Phase == api.LaunchReserved || receipt.Phase == api.LaunchDispatching {
		status = http.StatusAccepted
	}
	writeJSON(w, status, receipt, nil)
}

func writeLifecycleError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, lifecycle.ErrLaunchOwner):
		writeError(w, apiError{api.Error{Code: "OperationNotOwned", Message: "the operation belongs to another caller"}, http.StatusForbidden})
	case errors.Is(err, lifecycle.ErrLaunchCommand):
		writeError(w, errorInvalidRequest)
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, apiError{api.Error{Code: "OperationUnobserved", Message: "outcome unknown · check the original operation"}, http.StatusNotFound})
	case errors.Is(err, lifecycle.ErrGated):
		writeError(w, apiError{api.Error{Code: "LifecycleGated", Message: "updating · reconnecting"}, http.StatusServiceUnavailable})
	case errors.Is(err, lifecycle.ErrIncarnation), errors.Is(err, lifecycle.ErrBinding), errors.Is(err, lifecycle.ErrLaunchConflict),
		errors.Is(err, lifecycle.ErrWriterClaim), errors.Is(err, lifecycle.ErrCloseConflict), errors.Is(err, lifecycle.ErrFamilyChanged):
		writeError(w, apiError{api.Error{Code: "LifecycleConflict", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, lifecycle.ErrFamilyPending), errors.Is(err, lifecycle.ErrCloseUnavailable):
		writeError(w, apiError{api.Error{Code: "LifecyclePending", Message: err.Error()}, http.StatusServiceUnavailable})
	default:
		writeError(w, errorInternal)
	}
}
