package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/automation"
)

// Only this explicitly selected, authenticated operation lists secret hook paths.
func (g *Gateway) workflowHooks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	raw, err := g.workflows.Call(ctx, "hooks", nil)
	if errors.Is(err, automation.ErrWorkflowsOff) {
		writeJSON(w, http.StatusOK, api.WorkflowHooks{Hooks: []api.WorkflowHook{}}, nil)
		return
	}
	if err != nil {
		writeError(w, apiError{api.Error{Code: "WorkflowsUnavailable", Message: "workflow hooks are unavailable on this machine."}, http.StatusServiceUnavailable})
		return
	}
	writeJSON(w, http.StatusOK, raw, nil)
}

// The T3 engine owns token checking, deduplication and the rate limit. The gateway
// owns the HTTP body limit and whether this machine accepts webhook deliveries.
func (g *Gateway) deliverWorkflowHook(w http.ResponseWriter, r *http.Request) {
	respond := func(status int, outcome string, body map[string]string) {
		w.Header().Set("x-t3-hook-outcome", outcome)
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, status, body, nil)
	}
	fail := func(status int, code string) {
		outcome := code
		switch code {
		case "hook_not_found":
			outcome = "not_found"
		case "body_too_large_or_unreadable":
			outcome = "body_too_large"
		case "internal_error":
			outcome = "error"
		}
		respond(status, outcome, map[string]string{"error": code})
	}
	path := strings.TrimPrefix(r.URL.EscapedPath(), "/api/hooks/")
	first, second, ok := strings.Cut(path, "/")
	id, e1 := url.PathUnescape(first)
	token, e2 := url.PathUnescape(second)
	if !ok || e1 != nil || e2 != nil || strings.Contains(second, "/") || !strings.HasPrefix(id, "wf-") || !api.ValidUUID(token) {
		fail(404, "hook_not_found")
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch:
	default:
		w.Header().Set("Allow", "GET, POST, PUT, PATCH")
		fail(405, "method_not_allowed")
		return
	}
	const size = 1 << 20
	if r.ContentLength > size {
		fail(413, "body_too_large")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, size))
	if err != nil {
		fail(413, "body_too_large_or_unreadable")
		return
	}
	settings, err := g.workflows.Settings()
	if err != nil {
		fail(500, "internal_error")
		return
	}
	if settings.WebhooksDisabled {
		fail(403, "blocked_by_policy")
		return
	}
	if !settings.Enabled {
		fail(404, "hook_not_found")
		return
	}
	headers := map[string]string{"host": r.Host}
	for name, values := range r.Header {
		if !strings.EqualFold(name, "cookie") {
			headers[strings.ToLower(name)] = strings.Join(values, ", ")
		}
	}
	request := map[string]any{"method": r.Method, "query": r.URL.RawQuery, "headers": headers, "body": body}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	raw, err := g.workflows.Call(ctx, "deliver", map[string]any{"hookId": id, "token": token, "request": request})
	var result struct {
		RunID   string
		Error   string
		Problem string
	}
	if errors.Is(err, automation.ErrWorkflowsOff) {
		fail(404, "hook_not_found")
		return
	}
	if err != nil || json.Unmarshal(raw, &result) != nil {
		fail(500, "internal_error")
		return
	}
	switch result.Error {
	case "":
		if result.RunID == "" {
			fail(500, "internal_error")
			return
		}
		respond(202, "accepted", map[string]string{"runId": result.RunID})
	case "hook_not_found":
		fail(404, "hook_not_found")
	case "invalid_request":
		respond(400, "invalid", map[string]string{"error": "invalid_request", "problem": result.Problem})
	case "rate_limited":
		w.Header().Set("Retry-After", "60")
		fail(429, "rate_limited")
	default:
		fail(500, "internal_error")
	}
}
