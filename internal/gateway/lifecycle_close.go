package gateway

import (
	"context"

	"encoding/base64"
	"net/http"
	"net/url"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/lifecycle"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

type lifecycleDecisionCommand struct {
	Attempt  api.CloseAttempt `json:"attempt" required:"true"`
	Decision string           `json:"decision" required:"true"`
}

type lifecycleParticipantCommand struct {
	Participant api.CloseParticipant `json:"participant" required:"true"`
	Action      string               `json:"action" required:"true"`
}

type lifecycleAdmissionCommand struct {
	Admission api.ChildAdmission `json:"admission" required:"true"`
	Action    string             `json:"action" required:"true"`
}

func (g *Gateway) registerLifecycleClose() {
	g.registerReparent()
	g.routes.HandleFunc("GET /v2/closes/{op}", g.lifecycleClose)
	g.routes.HandleFunc("PUT /v2/closes/{op}", g.lifecycleClose)
	g.routes.Handle("GET /v2/instances/{instance}/family", endpoint{HandlerFunc: g.lifecycleFamily, query: true})
	g.routes.Handle("GET /v2/plans/{plan}", endpoint{HandlerFunc: g.lifecyclePlan, query: true})
	g.routes.HandleFunc("PUT /v2/plans/{plan}/attempts/{attempt}/decision", g.lifecycleDecision)
	g.routes.Handle("GET /v2/plans/{plan}/participants/{instance}", endpoint{HandlerFunc: g.lifecycleParticipant, query: true})
	g.routes.HandleFunc("PUT /v2/plans/{plan}/participants/{instance}", g.lifecycleParticipant)
	g.routes.Handle("GET /v2/instances/{instance}/admissions/{admission}", endpoint{HandlerFunc: g.lifecycleAdmission, query: true})
	g.routes.HandleFunc("PUT /v2/instances/{instance}/admissions/{admission}", g.lifecycleAdmission)
	g.routes.Handle("GET /v2/admissions/{admission}", endpoint{HandlerFunc: g.lifecycleBirth, query: true})
	g.routes.HandleFunc("PUT /v2/admissions/{admission}", g.lifecycleBirth)
	if g.lifecycle != nil && g.sessions != nil {
		caps := g.lifecycle.Capabilities()
		g.closes = &lifecycle.CloseService{Store: g.lifecycle, Host: caps.Host, Enrollment: caps.Enrollment, Runtime: g.sessions, Peers: g.peers}
		g.launches.ParentProof = func(ctx context.Context, admission api.ChildAdmission) (api.ChildDisposition, error) {
			if admission.Parent.Address.Host == caps.Host {
				return g.closes.ChildStatus(ctx, admission)
			}
			return g.peers.LifecycleParentStatus(ctx, admission)
		}
	}
}

func lifecycleQuery[T any](w http.ResponseWriter, r *http.Request) (value T, ok bool) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	values := query["query"]
	if err != nil || len(query) != 1 || len(values) != 1 || len(values[0]) > 4096 {
		writeError(w, errorInvalidRequest)
		return value, false
	}
	blob, err := base64.RawURLEncoding.Strict().DecodeString(values[0])
	if err != nil || strictjson.Decode(blob, &value) != nil {
		writeError(w, errorInvalidRequest)
		return value, false
	}
	return value, true
}

func replyLifecycle(w http.ResponseWriter, value any, err error) {
	if err != nil {
		writeLifecycleError(w, err)
		return
	}
	status := http.StatusOK
	if result, ok := value.(api.LifecycleCloseResult); ok && result.Phase == "closing" {
		status = http.StatusAccepted
	}
	writeJSON(w, status, value, nil)
}

func (g *Gateway) lifecycleClose(w http.ResponseWriter, r *http.Request) {
	key, ok := api.ParseOperationKey(r.PathValue("op"))
	if !ok || g.closes == nil {
		writeError(w, errorInvalidRequest)
		return
	}
	owner := g.lifecycleOwner(r)
	if r.Method == http.MethodGet {
		result, err := g.closes.Get(r.Context(), owner, key)
		replyLifecycle(w, result, err)
		return
	}
	command, ok := decodeJSON[api.CloseCommand](w, r)
	if !ok {
		return
	}
	result, err := g.closes.Put(r.Context(), owner, key, command)
	if command.Target != nil {
		result.Root = command.Target.Address
	} else if result.Attempt != nil {
		result.Root = result.Attempt.Root
	}
	replyLifecycle(w, result, err)
}

func (g *Gateway) lifecycleFamily(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	values := query["target"]
	if err != nil || len(query) != 1 || len(values) != 1 {
		writeError(w, errorInvalidRequest)
		return
	}
	ref, err := api.DecodeLifecycleReference(values[0])
	target, ok := ref.(api.LiveTarget)
	if err != nil || !ok || string(target.Address.Instance) != r.PathValue("instance") {
		writeError(w, errorInvalidRequest)
		return
	}
	result, err := g.closes.Family(r.Context(), target)
	replyLifecycle(w, result, err)
}

func (g *Gateway) lifecyclePlan(w http.ResponseWriter, r *http.Request) {
	key, ok := api.ParseOperationKey(r.PathValue("plan"))
	if !ok {
		writeError(w, errorInvalidRequest)
		return
	}
	if r.URL.RawQuery == "" {
		result, err := g.closes.Plan(r.Context(), key)
		replyLifecycle(w, result, err)
		return
	}
	a, ok := lifecycleQuery[api.CloseAttempt](w, r)
	if !ok {
		return
	}
	if a.Plan != key {
		writeError(w, errorInvalidRequest)
		return
	}
	result, err := g.closes.Decision(r.Context(), a)
	replyLifecycle(w, result, err)
}

func (g *Gateway) lifecycleDecision(w http.ResponseWriter, r *http.Request) {
	command, ok := decodeJSON[lifecycleDecisionCommand](w, r)
	if !ok {
		return
	}
	if command.Attempt.Plan.String() != r.PathValue("plan") || command.Attempt.ID != r.PathValue("attempt") {
		writeError(w, errorInvalidRequest)
		return
	}
	result, err := g.closes.Decide(r.Context(), command.Attempt, command.Decision)
	replyLifecycle(w, result, err)
}

func (g *Gateway) lifecycleParticipant(w http.ResponseWriter, r *http.Request) {
	var member api.CloseParticipant
	var action string
	if r.Method == http.MethodGet {
		var ok bool
		member, ok = lifecycleQuery[api.CloseParticipant](w, r)
		if !ok {
			return
		}
	} else {
		input, ok := decodeJSON[lifecycleParticipantCommand](w, r)
		if !ok {
			return
		}
		member, action = input.Participant, input.Action
	}
	if member.Attempt.Plan.String() != r.PathValue("plan") || string(member.Instance) != r.PathValue("instance") {
		writeError(w, errorInvalidRequest)
		return
	}
	if r.Method == http.MethodGet {
		result, err := g.closes.ParticipantStatus(r.Context(), member)
		replyLifecycle(w, result, err)
		return
	}
	result, err := g.closes.Participant(r.Context(), member, action)
	replyLifecycle(w, result, err)
}

func readAdmission(w http.ResponseWriter, r *http.Request) (api.ChildAdmission, string, bool) {
	if r.Method == http.MethodGet {
		a, ok := lifecycleQuery[api.ChildAdmission](w, r)
		return a, "", ok
	}
	command, ok := decodeJSON[lifecycleAdmissionCommand](w, r)
	return command.Admission, command.Action, ok
}

func (g *Gateway) lifecycleAdmission(w http.ResponseWriter, r *http.Request) {
	a, action, ok := readAdmission(w, r)
	if !ok {
		return
	}
	if a.ID != r.PathValue("admission") || string(a.Parent.Address.Instance) != r.PathValue("instance") {
		writeError(w, errorInvalidRequest)
		return
	}
	var result api.ChildDisposition
	var err error
	switch {
	case r.Method == http.MethodGet:
		result, err = g.closes.ChildStatus(r.Context(), a)
	case action == "reserve":
		result, err = g.closes.ReserveChild(r.Context(), a)
	case action == "settle":
		result, err = g.closes.FinishChild(r.Context(), a)
	default:
		writeError(w, errorInvalidRequest)
		return
	}
	replyLifecycle(w, result, err)
}

func (g *Gateway) lifecycleBirth(w http.ResponseWriter, r *http.Request) {
	a, action, ok := readAdmission(w, r)
	if !ok {
		return
	}
	if a.ID != r.PathValue("admission") || r.Method == http.MethodPut && action != "cancel" {
		writeError(w, errorInvalidRequest)
		return
	}
	if r.Method == http.MethodGet {
		result, err := g.closes.BirthStatus(r.Context(), a)
		replyLifecycle(w, result, err)
		return
	}
	result, err := g.closes.CancelBirth(r.Context(), a)
	replyLifecycle(w, result, err)
}
