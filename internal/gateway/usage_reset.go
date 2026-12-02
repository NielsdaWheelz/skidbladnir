package gateway

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/quota"
)

func (g *Gateway) prepareQuota(parent context.Context, key string) api.QuotaPreparation {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	local, _ := g.fleet.Watch()
	result := api.QuotaPreparation{Version: api.QuotaProtocol, FleetID: local.FleetID, ConfigRevision: local.ConfigRevision}
	index := slices.IndexFunc(local.QuotaProfiles, func(p api.QuotaProfile) bool { return p.Key == key })
	if index < 0 {
		return result
	}
	profile := local.QuotaProfiles[index]
	g.usage.mu.Lock()
	g.loadQuotaBindings()
	preferred := g.usage.preferred[key]
	g.usage.mu.Unlock()

	if profile.Provider == "Codex" {
		targets := slices.Clone(local.Machines)
		if i := slices.IndexFunc(targets, func(m fleet.Machine) bool { return m.Machine == preferred }); i > 0 {
			copy(targets[1:i+1], targets[:i])
			targets[0] = local.Machines[i]
		}
		for _, m := range targets {
			if ctx.Err() != nil {
				break
			}
			current, _ := g.fleet.Watch()
			g.usage.mu.Lock()
			account, conflict := quota.BoundAccount(quota.CurrentBindings(current, g.usage.bindings), profile)
			g.usage.mu.Unlock()
			if conflict || current.FleetID != local.FleetID || current.ConfigRevision != local.ConfigRevision {
				break
			}
			target := current.Target(m.Machine)
			if target.Origin == "" {
				continue
			}
			var host api.HostQuota
			if m.Machine == local.Machine {
				host = g.observeQuota(ctx, true, key)
			} else {
				// Give other candidates their share of the fleet read deadline.
				attempt, done := context.WithTimeout(ctx, 5*time.Second)
				host, _ = g.quotaPeers.ReadHostQuota(attempt, target, true, key)
				done()
			}
			current, _ = g.fleet.Watch()
			g.usage.mu.Lock()
			if host.Version == api.QuotaProtocol && m.Machine != local.Machine && g.admitPeerQuota(current, host.Evidence.Binding) {
				g.rememberQuota(ctx, current, host.Evidence)
			}
			route := host.Route
			account, conflict = quota.BoundAccount(quota.CurrentBindings(current, g.usage.bindings), profile)
			if route != nil && !conflict && current.FleetID == local.FleetID &&
				current.ConfigRevision == local.ConfigRevision && route.Machine == m.Machine &&
				route.Seat == account &&
				g.eligibleQuotaRoute(current, key, *route) {
				route.Grants = g.reviewableQuotaGrants(*route, time.Now())
				if len(route.Grants) != 0 {
					g.usage.preferred[key] = m.Machine
					result.Route = route
				}
			}
			g.usage.mu.Unlock()
			if conflict || result.Route != nil {
				break
			}
		}
	}
	g.usage.mu.Lock()
	defer g.usage.mu.Unlock()
	current, _ := g.fleet.Watch()
	if current.FleetID != local.FleetID || current.ConfigRevision != local.ConfigRevision {
		return api.QuotaPreparation{}
	}
	now := time.Now()
	result.View = quota.Project([]api.QuotaProfile{profile}, quota.CurrentBindings(current, g.usage.bindings), g.usage.accounts, now)[0]
	if route := result.Route; route != nil {
		route.Grants = g.reviewableQuotaGrants(*route, now)
		if result.View.State != api.QuotaReady || g.usage.accountsDirty || g.usage.bindingsDirty ||
			!g.eligibleQuotaRoute(current, key, *route) || len(route.Grants) == 0 {
			result.Route = nil
		}
	}
	return result
}

func (g *Gateway) reviewableQuotaGrants(route api.QuotaResetRoute, now time.Time) []api.QuotaGrant {
	record := g.usage.accounts.Codex[route.Seat]
	var grants []api.QuotaGrant
	for _, grant := range route.Grants {
		if (grant.ExpiresAt == nil || grant.ExpiresAt.After(now)) && record.AllowsGrant(route.Order, route.Count, grant) {
			grants = append(grants, grant)
		}
	}
	return grants
}

func (g *Gateway) eligibleQuotaRoute(local fleet.Local, key string, route api.QuotaResetRoute) bool {
	if local.Target(route.Machine).Origin == "" {
		return false
	}
	snapshot := g.usage.bindings[route.Machine]
	if !quota.IsCurrentSnapshot(local, local.Computer(route.Machine), snapshot) {
		return false
	}
	return slices.ContainsFunc(snapshot.Bindings, func(binding api.QuotaBinding) bool {
		return binding.Profile == key && binding.Provider == "Codex" && binding.Scope == route.AccountScope &&
			binding.Account == route.Seat
	})
}

func (g *Gateway) redeemUsage(w http.ResponseWriter, r *http.Request) {
	input, ok := decodeJSON[api.QuotaRedeem](w, r)
	if !ok {
		return
	}
	if !api.ValidUUID(input.RequestID) || !api.ValidSHA256(input.Seat) || !api.ValidSHA256(input.AccountScope) ||
		input.Grant.ID == "" || input.Count == nil || *input.Count <= 0 || input.Order.At.IsZero() ||
		input.Order.Origin != g.machine.String() || !api.ValidSHA256(input.Order.Digest) {
		writeError(w, errorInvalidRequest)
		return
	}
	key := r.PathValue("key")
	failure := apiError{api.Error{Code: "ResetTargetUnavailable", Message: "Review the reset again.", Dispatch: "not_sent"}, http.StatusConflict}
	g.usage.mu.Lock()
	accepted, _ := g.fleet.Watch()
	runtime := g.usage.runtimeRevision
	valid := g.canRedeem(r, accepted, key, input)
	g.usage.mu.Unlock()
	if !valid {
		writeError(w, failure)
		return
	}
	dispatched := false
	result, err := g.quota.Redeem(r.Context(), agentruntime.ProfileKey(key), input, func(observed quota.Usage, nativeMatch bool) (func(), bool) {
		g.usage.mu.Lock()
		local, _ := g.fleet.Watch()
		current := local.FleetID == accepted.FleetID && local.ConfigRevision == accepted.ConfigRevision &&
			local.ConfigRevision == g.usage.appliedRevision && runtime == g.usage.runtimeRevision &&
			runtime == g.sessions.SettingsRevision()
		if current {
			evidence := g.admitLocalQuota(local, []quota.Usage{observed}, true)
			g.rememberQuota(r.Context(), local, evidence)
		}
		if current && !nativeMatch && !observed.BindingAt.Before(g.usage.direct[key].attempt) {
			g.usage.direct[key] = directQuota{attempt: observed.BindingAt}
		}
		if !current || !nativeMatch || !g.canRedeem(r, local, key, input) {
			g.usage.mu.Unlock()
			return nil, false
		}
		dispatched = true
		g.usage.spending[input.Seat] = true
		for key, direct := range g.usage.direct {
			if direct.seat == input.Seat {
				delete(g.usage.direct, key)
			}
		}
		return g.usage.mu.Unlock, true
	})
	if dispatched {
		g.usage.mu.Lock()
		delete(g.usage.spending, input.Seat)
		g.usage.spentAt[input.Seat] = time.Now()
		g.usage.mu.Unlock()
	}
	switch {
	case err == nil:
		result.Version = api.QuotaProtocol
		writeJSON(w, http.StatusOK, result, nil)
	case errors.Is(err, quota.ErrResetTarget):
		writeError(w, failure)
	case errors.Is(err, quota.ErrResetUnknown):
		writeError(w, apiError{api.Error{Code: "ResetOutcomeUnknown", Message: "Reset outcome unknown.", Dispatch: "unknown"}, http.StatusBadGateway})
	default:
		writeError(w, errorInternal)
	}
}

func (g *Gateway) canRedeem(r *http.Request, local fleet.Local, key string, input api.QuotaRedeem) bool {
	if g.quota == nil || g.usage.accountsDirty || g.usage.bindingsDirty || g.usage.spending[input.Seat] ||
		!quotaReviewFresh(input.Order, time.Now()) ||
		input.Grant.ExpiresAt != nil && !input.Grant.ExpiresAt.After(time.Now()) {
		return false
	}
	if _, err := g.fleet.Authenticate(r); err != nil {
		return false
	}
	if local.ConfigRevision != g.usage.appliedRevision || g.usage.runtimeRevision != g.sessions.SettingsRevision() {
		return false
	}
	account, conflict := quota.BoundAccount(quota.CurrentBindings(local, g.usage.bindings), api.QuotaProfile{Key: key, Provider: "Codex"})
	direct := g.usage.direct[key]
	return !conflict && account == input.Seat && direct.seat == input.Seat &&
		direct.scope == input.AccountScope && direct.order.Compare(input.Order) >= 0 && input.Order.Compare(direct.floor) >= 0 &&
		slices.ContainsFunc(direct.grants, input.Grant.Equal) &&
		g.eligibleQuotaRoute(local, key, api.QuotaResetRoute{Machine: local.Machine, AccountScope: input.AccountScope, Seat: input.Seat}) &&
		g.usage.accounts.Codex[input.Seat].AllowsGrant(input.Order, *input.Count, input.Grant)
}

func quotaReviewFresh(order api.QuotaOrder, now time.Time) bool {
	age := now.Sub(order.At)
	return order.Detail && age >= 0 && age < quotaReviewLifetime
}
