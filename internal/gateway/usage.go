package gateway

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/quota"
)

const quotaDetailCadence = 5 * time.Second
const quotaReviewLifetime = time.Hour

// Every read, including the passive peer pull, uses the same admission lock.
type quotaState struct {
	mu                                   sync.Mutex
	appliedRevision, runtimeRevision     uint64
	loaded, bindingsDirty, accountsDirty bool
	bindings                             map[string]api.QuotaSnapshot
	accounts                             api.QuotaEvidence
	direct                               map[string]directQuota
	preferred                            map[string]string
	spending                             map[string]bool
	spentAt                              map[string]time.Time
}

type directQuota struct {
	scope, seat string
	order       api.QuotaOrder
	floor       api.QuotaOrder
	count       int
	grants      []api.QuotaGrant
	attempt     time.Time
}

func (g *Gateway) AdoptQuotaSettings(local fleet.Local) {
	g.usage.mu.Lock()
	defer g.usage.mu.Unlock()
	if g.usage.appliedRevision != local.AppliedRevision {
		clear(g.usage.direct)
		clear(g.usage.preferred)
	}
	g.usage.appliedRevision = local.AppliedRevision
	g.usage.runtimeRevision = g.sessions.SettingsRevision()
}

func (g *Gateway) RunQuota(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for ctx.Err() == nil {
		g.collectQuota(ctx, false)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (g *Gateway) readProfileUsage(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	for key := range query {
		if key != "detail" {
			writeError(w, errorInvalidRequest)
			return
		}
	}
	ctx := r.Context()
	g.collectQuota(ctx, true)
	seen := make(map[string]bool)
	var reads sync.WaitGroup
	for _, key := range query["detail"] {
		local, _ := g.fleet.Watch()
		g.usage.mu.Lock()
		account, conflict := quota.BoundAccount(quota.CurrentBindings(local, g.usage.bindings), api.QuotaProfile{Key: key, Provider: "Codex"})
		g.usage.mu.Unlock()
		if account == "" || conflict || seen[account] {
			continue
		}
		seen[account] = true
		reads.Go(func() { g.prepareQuota(ctx, key) })
	}
	reads.Wait()
	writeJSON(w, http.StatusOK, g.currentProfileUsage(), &errorInternal)
}

func (g *Gateway) currentProfileUsage() api.QuotaProfiles {
	g.usage.mu.Lock()
	defer g.usage.mu.Unlock()
	local, _ := g.fleet.Watch()
	profiles := quota.Project(local.QuotaProfiles, quota.CurrentBindings(local, g.usage.bindings), g.usage.accounts, time.Now())
	return api.QuotaProfiles{Version: api.QuotaProtocol, FleetID: local.FleetID, ConfigRevision: local.ConfigRevision, Profiles: profiles}
}

// The fleet binds allowance readings to configured profiles. A running thread can
// outlive a reassignment of its profile name to another account.
func (g *Gateway) conversationLimits(ctx context.Context, target api.ReviewTarget) *api.QuotaProfileView {
	key := agentruntime.ProfileKey(target.Profile)
	revision := g.sessions.SettingsRevision()
	configured, ok := g.sessions.Profile(key)
	if !ok || string(configured.Provider) != target.Foreground.Provider || agentruntime.ConfiguredAccountScope(configured) != target.Account {
		return nil
	}
	g.observeQuota(ctx, true, target.Profile)
	report := g.currentProfileUsage()
	if g.sessions.SettingsRevision() != revision {
		return nil
	}
	for _, profile := range report.Profiles {
		if profile.Key == target.Profile && profile.Provider == target.Foreground.Provider {
			return &profile
		}
	}
	return nil
}

func (g *Gateway) prepareReset(w http.ResponseWriter, r *http.Request) {
	result := g.prepareQuota(r.Context(), r.PathValue("key"))
	if result.View.Key == "" {
		writeError(w, errorProfileUnknown)
		return
	}
	writeJSON(w, http.StatusOK, result, &errorInternal)
}

// The host endpoints expose one observer. They never invoke the fleet reader.
func (g *Gateway) readHostQuota(w http.ResponseWriter, r *http.Request) {
	member, err := g.fleet.Authenticate(r)
	if err != nil || member.Kind != "computer" {
		writeError(w, errorUnauthenticated)
		return
	}
	active := r.URL.Path != api.QuotaEvidencePath
	writeJSON(w, http.StatusOK, g.observeQuota(r.Context(), active, r.PathValue("key")), &errorInternal)
}

func (g *Gateway) observeQuota(ctx context.Context, active bool, key string) api.HostQuota {
	g.usage.mu.Lock()
	local, _ := g.fleet.Watch()
	applied, runtime := g.usage.appliedRevision, g.usage.runtimeRevision
	g.loadQuotaBindings()
	if active && key != "" && g.sessions != nil && local.ConfigRevision == applied && runtime == g.sessions.SettingsRevision() {
		direct := g.usage.direct[key]
		now := time.Now()
		if direct.seat != "" && now.Sub(direct.order.At) < quotaDetailCadence &&
			!slices.ContainsFunc(direct.grants, func(grant api.QuotaGrant) bool {
				return grant.ExpiresAt != nil && !grant.ExpiresAt.After(now)
			}) {
			reply := g.hostQuota(local, key, true)
			g.usage.mu.Unlock()
			return reply
		}
	}
	g.usage.mu.Unlock()

	var observed quota.Observation
	var err error
	if active && g.quota != nil && local.ConfigRevision == applied {
		if key == "" {
			observed, err = g.quota.Observe(ctx)
		} else {
			observed, err = g.quota.Detail(ctx, agentruntime.ProfileKey(key))
		}
	}
	if err != nil && ctx.Err() == nil {
		g.logger.Warn("Quota.ObservationFailed", "reason", err)
	}

	g.usage.mu.Lock()
	defer g.usage.mu.Unlock()
	current, _ := g.fleet.Watch()
	var incoming api.QuotaEvidence
	valid := err == nil && observed.SettingsRevision != 0 && observed.SettingsRevision == runtime &&
		local.FleetID == current.FleetID && local.ConfigRevision == current.ConfigRevision &&
		applied == g.usage.appliedRevision && runtime == g.sessions.SettingsRevision()
	if valid {
		incoming = g.admitLocalQuota(current, observed.Profiles, key != "")
	}
	g.rememberQuota(ctx, current, incoming)
	return g.hostQuota(current, key, valid && key != "")
}

// A binding snapshot is authored by its own gateway. Only native observations
// for the currently applied profile scope can update its entries.
func (g *Gateway) admitLocalQuota(local fleet.Local, observations []quota.Usage, detail bool) api.QuotaEvidence {
	saved := g.usage.bindings[local.Machine]
	if !quota.IsCurrentSnapshot(local, local.DeviceID, saved) {
		saved = api.QuotaSnapshot{Machine: local.Machine, DeviceID: local.DeviceID, FleetID: local.FleetID, ConfigRevision: local.ConfigRevision}
	}
	saved.Bindings = slices.Clone(saved.Bindings)
	var incoming api.QuotaEvidence
	for _, usage := range observations {
		profile, present := g.sessions.Profile(usage.Profile.Key)
		if !present || profile != usage.Profile {
			continue
		}
		scope, err := quota.ProfileScope(profile)
		if scope != usage.Scope {
			continue
		}
		key := string(profile.Key)
		index := slices.IndexFunc(saved.Bindings, func(b api.QuotaBinding) bool { return b.Profile == key })
		var previous api.QuotaBinding
		if index >= 0 {
			previous = saved.Bindings[index]
		}
		binding := api.QuotaBinding{Profile: key, Provider: profile.Provider.String(), Scope: scope, ObservedAt: usage.BindingAt, Principal: usage.Principal}
		var order api.QuotaOrder
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			binding = previous
		case usage.BindingState == quota.BindingVerified:
			if report := usage.Report; report != nil {
				binding.Account = report.Seat
				binding.AccountLabel, binding.WorkspaceLabel, binding.Plan = report.AccountLabel, report.WorkspaceLabel, report.Plan
				if binding.Account != "" {
					order = quota.NewOrder(report, detail, local.Machine)
					record := incoming.Codex[binding.Account]
					record.Observe(order, report)
					if incoming.Codex == nil {
						incoming.Codex = make(map[string]api.CodexEvidence)
					}
					incoming.Codex[binding.Account] = record
				}
			} else if profile.Provider == agentruntime.ProviderAntigravity {
				binding.Account = usage.Principal
				binding.Plan = usage.Antigravity.Plan
				if incoming.Antigravity == nil {
					incoming.Antigravity = make(map[string]api.AntigravityUsage)
				}
				incoming.Antigravity[binding.Account] = usage.Antigravity.Reading
			} else if profile.Provider == agentruntime.ProviderClaude {
				binding.Account = usage.Claude.Reading.Account
				binding.AccountLabel, binding.WorkspaceLabel, binding.Plan = usage.Claude.AccountLabel, usage.Claude.WorkspaceLabel, usage.Claude.Plan
				if binding.Account != "" {
					incoming.Claude = append(incoming.Claude, usage.Claude.Reading)
				}
			}
		case usage.BindingState == quota.BindingInconclusive && scope == previous.Scope &&
			(usage.Principal == "" || usage.Principal == previous.Principal):
			binding = previous
		}
		direct := g.usage.direct[key]
		if detail && usage.BindingAt.After(direct.attempt) {
			next := directQuota{attempt: usage.BindingAt}
			if report := usage.Report; report != nil && report.BankedCount != nil && binding.Account != "" &&
				binding.Account == report.Seat && !g.usage.spending[binding.Account] &&
				order.At.After(g.usage.spentAt[binding.Account]) && !previous.ObservedAt.After(usage.BindingAt) {
				floor := order
				if direct.seat == binding.Account && direct.scope == scope && direct.count == *report.BankedCount {
					floor = direct.floor
				}
				next = directQuota{scope: scope, seat: binding.Account, order: order, floor: floor, count: *report.BankedCount, grants: report.Grants, attempt: usage.BindingAt}
			}
			g.usage.direct[key] = next
		}
		if !binding.ObservedAt.After(previous.ObservedAt) {
			continue
		}
		if direct := g.usage.direct[key]; direct.seat != "" && (direct.scope != binding.Scope || direct.seat != binding.Account) {
			g.usage.direct[key] = directQuota{attempt: usage.BindingAt}
		}
		if index < 0 {
			saved.Bindings = append(saved.Bindings, binding)
		} else {
			saved.Bindings[index] = binding
		}
		g.usage.bindingsDirty = true
	}
	g.usage.bindings[local.Machine] = saved
	return incoming
}

func (g *Gateway) hostQuota(local fleet.Local, key string, withRoute bool) api.HostQuota {
	var evidence api.QuotaEvidence
	if !g.usage.accountsDirty {
		evidence = g.usage.accounts
	}
	if !g.usage.bindingsDirty {
		evidence.Binding = g.usage.bindings[local.Machine]
	}
	if !quota.IsCurrentSnapshot(local, local.DeviceID, evidence.Binding) {
		evidence.Binding = api.QuotaSnapshot{Machine: local.Machine, DeviceID: local.DeviceID, FleetID: local.FleetID, ConfigRevision: g.usage.appliedRevision}
	}
	result := api.HostQuota{Version: api.QuotaProtocol, Evidence: evidence}
	if !withRoute || g.usage.accountsDirty || g.usage.bindingsDirty {
		return result
	}
	direct := g.usage.direct[key]
	now := time.Now()
	if !quotaReviewFresh(direct.order, now) || g.usage.spending[direct.seat] {
		return result
	}
	route := api.QuotaResetRoute{Machine: local.Machine, AccountScope: direct.scope, Seat: direct.seat, Count: direct.count, Order: direct.order, Grants: direct.grants}
	route.Grants = g.reviewableQuotaGrants(route, now)
	if len(route.Grants) != 0 {
		result.Route = &route
	}
	return result
}

func (g *Gateway) loadQuotaBindings() {
	if g.usage.loaded {
		return
	}
	bindings, err := quota.LoadBindings(g.stateDir)
	if err != nil {
		g.logger.Warn("Quota.BindingLoadFailed", "reason", err)
	}
	if g.usage.bindings == nil {
		g.usage.bindings = make(map[string]api.QuotaSnapshot)
	}
	if err == nil {
		for host, snapshot := range bindings {
			if _, exists := g.usage.bindings[host]; !exists {
				g.usage.bindings[host] = snapshot
			}
		}
		g.usage.loaded = true
	}
	if g.usage.direct == nil {
		g.usage.direct = make(map[string]directQuota)
		g.usage.preferred = make(map[string]string)
		g.usage.spending = make(map[string]bool)
		g.usage.spentAt = make(map[string]time.Time)
	}
}

func (g *Gateway) rememberQuota(ctx context.Context, local fleet.Local, evidence api.QuotaEvidence) {
	bindings := quota.CurrentBindings(local, g.usage.bindings)
	now := time.Now().UTC()
	for key, direct := range g.usage.direct {
		if direct.seat == "" {
			continue
		}
		if _, conflict := quota.BoundAccount(bindings, api.QuotaProfile{Key: key, Provider: "Codex"}); conflict {
			g.usage.direct[key] = directQuota{attempt: now}
		}
	}
	g.usage.accounts.MergeAccounts(evidence)
	merged, err := quota.RememberAccounts(ctx, g.stateDir, g.usage.accounts)
	g.usage.accountsDirty = err != nil
	if err != nil {
		g.logger.Warn("Quota.AccountSaveFailed", "reason", err)
	}
	g.usage.accounts = merged
	if g.usage.bindingsDirty {
		if err := quota.SaveBindings(ctx, g.stateDir, g.usage.bindings); err != nil {
			g.logger.Warn("Quota.BindingSaveFailed", "reason", err)
		} else {
			g.usage.bindingsDirty = false
		}
	}
}

func (g *Gateway) collectQuota(parent context.Context, active bool) {
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	local, _ := g.fleet.Watch()
	var reads sync.WaitGroup
	observed := make([]api.HostQuota, len(local.Machines))
	for index, machine := range local.Machines {
		if machine.Machine == local.Machine {
			reads.Go(func() { g.observeQuota(ctx, active, "") })
		} else if target := local.Route(machine); target.Origin != "" {
			reads.Go(func() { observed[index], _ = g.peers.ReadHostQuota(ctx, target, active, "") })
		}
	}
	reads.Wait()
	g.usage.mu.Lock()
	defer g.usage.mu.Unlock()
	g.loadQuotaBindings()
	current, _ := g.fleet.Watch()
	var incoming api.QuotaEvidence
	for _, host := range observed {
		if host.Version == api.QuotaProtocol && g.admitPeerQuota(current, host.Evidence.Binding) {
			incoming.MergeAccounts(host.Evidence)
		}
	}
	g.rememberQuota(parent, current, incoming)
}

// An authenticated peer can relay account facts, but only its own bindings.
func (g *Gateway) admitPeerQuota(local fleet.Local, incoming api.QuotaSnapshot) bool {
	device := local.Computer(incoming.Machine)
	if incoming.FleetID != local.FleetID || incoming.Machine == local.Machine || device == "" || incoming.DeviceID != device {
		return false
	}
	if incoming.ConfigRevision != local.ConfigRevision {
		return true // dated account facts survive configuration edits
	}
	saved := g.usage.bindings[incoming.Machine]
	if !quota.IsCurrentSnapshot(local, device, saved) {
		saved = api.QuotaSnapshot{Machine: incoming.Machine, DeviceID: device, FleetID: local.FleetID, ConfigRevision: local.ConfigRevision}
	}
	saved.Bindings = slices.Clone(saved.Bindings)
	for _, binding := range incoming.Bindings {
		if !slices.ContainsFunc(local.QuotaProfiles, func(profile api.QuotaProfile) bool {
			return profile.Key == binding.Profile && profile.Provider == binding.Provider
		}) || binding.ObservedAt.IsZero() || binding.Scope == "" && binding.Account != "" {
			continue
		}
		index := slices.IndexFunc(saved.Bindings, func(b api.QuotaBinding) bool { return b.Profile == binding.Profile })
		if index < 0 {
			saved.Bindings = append(saved.Bindings, binding)
			g.usage.bindingsDirty = true
		} else if binding.ObservedAt.After(saved.Bindings[index].ObservedAt) {
			saved.Bindings[index] = binding
			g.usage.bindingsDirty = true
		}
	}
	g.usage.bindings[incoming.Machine] = saved
	return true
}
