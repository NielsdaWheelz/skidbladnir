package gateway

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func (g *Gateway) reviewModels(w http.ResponseWriter, r *http.Request) {
	key := r.PathValue("profile")
	account, ok := strings.CutPrefix(r.URL.RawQuery, "account=")
	if !ok || !api.ValidSHA256(account) || key == "" || len(key) > 32 {
		reviewError(w, review.ErrInvalid)
		return
	}
	profile, ok := g.sessions.Profile(agentruntime.ProfileKey(key))
	current, err := agentruntime.AccountScope(profile)
	if !ok || profile.Provider == "" || err != nil || account != current {
		reviewError(w, review.ErrStale)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()
	out := api.ReviewModels{Profile: key, Account: account, Models: []string{}}
	inventory, err := g.sessions.List(ctx)
	if err != nil {
		writeError(w, sessionFailure(err))
		return
	}
	for _, session := range inventory.Sessions {
		if session.Agent == nil || session.Agent.Profile != profile.Key || session.Agent.WorkerSocket == "" {
			continue
		}
		socket := session.Agent.WorkerSocket
		if err := managedworker.CheckPassageProtocol(ctx, socket); err != nil {
			continue
		}
		state, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-controls"})
		if err != nil || state.Thread == "" || state.State == "unavailable" {
			continue
		}
		models, err := managedworker.Call(ctx, socket, managedworker.Request{Op: "review-models", Thread: state.Thread})
		if err != nil || models.State != "ready" || models.Thread != state.Thread {
			continue
		}
		for _, model := range models.Models {
			if model != "" && len(model) <= 256 && model == strings.TrimSpace(model) &&
				!strings.ContainsFunc(model, unicode.IsControl) && !slices.Contains(out.Models, model) {
				out.Models = append(out.Models, model)
			}
		}
		break
	}
	reviewResult(w, out, nil)
}
