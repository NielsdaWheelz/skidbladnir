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

// Clients may select antigravity by its enrollment scope or its managed home.
// Its managed writer claim always uses the home scope.
func (g *Gateway) modelScope(key agentruntime.ProfileKey, account string) (agentruntime.Profile, string, bool) {
	p, ok := g.sessions.Profile(key)
	if !ok || !p.Supports(api.LaunchManaged) {
		return p, "", false
	}
	actual := p
	if actual.AuthHome != "" {
		actual.Home = actual.AuthHome // re-resolve the configured symlink at observation time
	}
	enrollment, err := agentruntime.AccountScope(actual)
	if err != nil {
		return p, "", false
	}
	writer := enrollment
	if p.Provider == agentruntime.ProviderAntigravity {
		writer, err = agentruntime.ActiveAntigravityScope(actual)
	}
	return p, writer, err == nil && (account == writer || account == enrollment)
}

func (g *Gateway) reviewModels(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("profile")
	account, ok := strings.CutPrefix(r.URL.RawQuery, "account=")
	if !ok || !api.ValidSHA256(account) || key == "" || len(key) > 32 {
		reviewError(w, review.ErrInvalid)
		return
	}
	profile, scope, ok := g.modelScope(agentruntime.ProfileKey(key), account)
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
	targets, err := g.lifecycle.ModelWriters(ctx, strings.ToLower(profile.Provider.String()), scope, key)
	if err != nil {
		writeError(w, errorInternal)
		return
	}
	out := api.ReviewModels{Profile: key, Account: account, Models: []string{}}
	unverified := false
	for _, target := range targets {
		binding := target.Binding.(api.ManagedBinding)
		conversation := api.ReviewConversation{Provider: profile.Provider.String(), Account: scope, Thread: binding.Conversation}
		row, err := g.sessions.ResolveProfileWriter(ctx, conversation, profile.Key)
		if errors.Is(err, sessions.ErrOtherWriterProfile) {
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
	if current, currentScope, valid := g.modelScope(profile.Key, account); !valid || current != profile || currentScope != scope {
		reviewError(w, review.ErrStale)
		return
	}
	if unverified {
		writeError(w, apiError{api.Error{Code: "ModelCatalogueUnavailable", Message: "could not read models for this profile"}, http.StatusServiceUnavailable})
		return
	}
	reviewResult(w, out, nil)
}
