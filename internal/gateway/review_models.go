package gateway

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

// Antigravity accepts a subscriber scope and an active-login home scope. A
// catalogue must come from a writer bound to the exact scope the caller chose.
func (g *Gateway) modelProfile(key agentruntime.ProfileKey, account string) (agentruntime.Profile, bool) {
	p, ok := g.sessions.Profile(key)
	if !ok || p.Provider == "" {
		return p, false
	}
	actual := p
	if actual.AuthHome != "" {
		actual.Home = actual.AuthHome // re-resolve the configured symlink at observation time
	}
	enrollment, err := agentruntime.AccountScope(actual)
	if err != nil || p.AuthHome != "" && enrollment != agentruntime.ConfiguredAccountScope(p) {
		return p, false
	}
	if account == enrollment {
		return p, true
	}
	if p.Provider != agentruntime.ProviderAntigravity {
		return p, false
	}
	home, err := agentruntime.ActiveAntigravityScope(actual)
	return p, err == nil && account == home
}

func (g *Gateway) reviewModels(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("profile")
	account, ok := strings.CutPrefix(r.URL.RawQuery, "account=")
	if !ok || !api.ValidSHA256(account) || key == "" || len(key) > 32 {
		reviewError(w, review.ErrInvalid)
		return
	}
	profile, ok := g.modelProfile(agentruntime.ProfileKey(key), account)
	if !ok {
		reviewError(w, review.ErrStale)
		return
	}
	if g.lifecycle == nil {
		writeError(w, errorLifecycleVersion)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	targets, err := g.lifecycle.ModelWriters(ctx, strings.ToLower(profile.Provider.String()), account, key)
	if err != nil {
		writeError(w, errorInternal)
		return
	}
	out := api.ReviewModels{Profile: key, Account: account, Models: []string{}}
	unverified := false
	for _, target := range targets {
		binding, ok := target.Binding.(api.ManagedBinding)
		if !ok {
			unverified = true
			continue
		}
		conversation := api.ReviewConversation{Provider: profile.Provider.String(), Account: account, Thread: binding.Conversation}
		row, err := g.sessions.ResolveProfileWriter(ctx, conversation, profile.Key)
		if errors.Is(err, sessions.ErrOtherWriterProfile) || errors.Is(err, sessions.ErrModelWriterExited) {
			continue
		}
		unverified = true
		if err != nil {
			continue
		}
		a := row.Agent
		// The controls name the native thread, which may differ from the app
		// conversation. Every exchange verifies the same OS process.
		handshake, err := managedworker.CallWriter(ctx, a.WorkerSocket, a.PID, a.StartIdentity, managedworker.Request{Op: "review-controls"})
		if err != nil || handshake.SessionProtocol != api.ManagedSessionProtocol || handshake.State == "unavailable" ||
			handshake.Epoch != binding.Epoch || !api.ValidUUID(handshake.Thread) {
			continue
		}
		reply, err := managedworker.CallWriter(ctx, a.WorkerSocket, a.PID, a.StartIdentity, managedworker.Request{Op: "review-models", Thread: handshake.Thread})
		if err != nil || reply.State != "ready" || reply.Thread != handshake.Thread || reply.Models == nil {
			continue
		}
		budget := 0
		observed, err := managedworker.CallWriter(ctx, a.WorkerSocket, a.PID, a.StartIdentity, managedworker.Request{Op: "status", StatusBudgetMS: &budget})
		if err != nil || observed.SessionProtocol != api.ManagedSessionProtocol || observed.ExecutionBackend != managedworker.ExecutionBackend ||
			observed.Thread != binding.Conversation || observed.Epoch != binding.Epoch || observed.State == "unavailable" {
			continue
		}
		current, err := g.lifecycle.Target(ctx, target.Address.Instance)
		if err != nil || current != target {
			continue
		}
		for _, model := range reply.Models {
			if model != "" && len(model) <= 256 && model == strings.TrimSpace(model) &&
				!strings.ContainsFunc(model, unicode.IsControl) && !slices.Contains(out.Models, model) {
				out.Models = append(out.Models, model)
			}
		}
		unverified = false
		break
	}
	if current, valid := g.modelProfile(profile.Key, account); !valid || current != profile {
		reviewError(w, review.ErrStale)
		return
	}
	if unverified {
		writeError(w, apiError{api.Error{Code: "ModelCatalogueUnavailable", Message: "could not read models for this profile"}, http.StatusServiceUnavailable})
		return
	}
	reviewResult(w, out, nil)
}
