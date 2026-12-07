package quota

import (
	"cmp"
	"maps"
	"slices"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func BoundAccount(bindings []api.QuotaBinding, profile api.QuotaProfile) (account string, conflict bool) {
	binding, conflict := profileBinding(bindings, profile)
	return binding.Account, conflict
}

// Project renders each accepted declaration once. The caller supplies only
// the current fleet revision's eligible bindings.
func Project(profiles []api.QuotaProfile, bindings []api.QuotaBinding, evidence api.QuotaEvidence, now time.Time) []api.QuotaProfileView {
	rows := make([]api.QuotaProfileView, 0, len(profiles))
	claude := make(map[string]api.ClaudeUsage, len(evidence.Claude))
	for _, reading := range evidence.Claude {
		claude[reading.Account] = reading
	}
	for _, profile := range profiles {
		if profile.Provider != string(agentruntime.ProviderCodex) && profile.Provider != string(agentruntime.ProviderClaude) && profile.Provider != string(agentruntime.ProviderAntigravity) {
			continue
		}
		row := api.QuotaProfileView{QuotaProfile: profile, State: api.QuotaUnavailable}
		binding, conflict := profileBinding(bindings, profile)
		switch {
		case conflict:
			row.State = api.QuotaAccountConflict
		case binding.Account != "":
			row.AccountLabel, row.WorkspaceLabel, row.Plan = binding.AccountLabel, binding.WorkspaceLabel, binding.Plan
			if profile.Provider == string(agentruntime.ProviderClaude) {
				reading := claude[binding.Account]
				if reading.HasReading() {
					row.State = api.QuotaReady
					row.ClaudeUsage = &api.QuotaClaudeView{FiveHour: reading.FiveHour, SevenDay: reading.SevenDay, FableSevenDay: reading.FableSevenDay}
				}
			} else if profile.Provider == string(agentruntime.ProviderAntigravity) {
				if r, ok := evidence.Antigravity[binding.Account]; ok && r.Valid() && len(r.Buckets) > 0 {
					row.State, row.AntigravityUsage = api.QuotaReady, &r
				}
			} else {
				projectCodex(&row, evidence.Codex[binding.Account], now)
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func profileBinding(bindings []api.QuotaBinding, profile api.QuotaProfile) (api.QuotaBinding, bool) {
	var selected api.QuotaBinding
	for _, binding := range bindings {
		if binding.Profile != profile.Key || binding.Provider != profile.Provider || binding.Account == "" {
			continue
		}
		if selected.Account != "" && selected.Account != binding.Account {
			return api.QuotaBinding{}, true
		}
		if selected.Account == "" || cmp.Or(
			binding.ObservedAt.Compare(selected.ObservedAt),
			cmp.Compare(binding.AccountLabel, selected.AccountLabel),
			cmp.Compare(binding.WorkspaceLabel, selected.WorkspaceLabel),
			cmp.Compare(binding.Plan, selected.Plan),
		) > 0 {
			selected = binding
		}
	}
	return selected, false
}

func projectCodex(row *api.QuotaProfileView, record api.CodexEvidence, now time.Time) {
	windows := record.CompactWindows(now)
	row.FiveHour, row.SevenDay, row.WindowsAt = windows.FiveHour, windows.SevenDay, windows.Order.At
	for _, id := range slices.Sorted(maps.Keys(record.Meters)) {
		meter := record.Meters[id]
		// The provider's bucket name describes the allowance, not its observation.
		label := meter.Meter.Label
		if label == "" {
			label = id
		}
		row.Meters = append(row.Meters, api.QuotaMeter{Label: label, Windows: meter.Meter.Windows, MeasuredAt: meter.Order.At})
	}
	if row.FiveHour != nil || row.SevenDay != nil || len(row.Meters) != 0 || record.Count != nil {
		row.State = api.QuotaReady
	}
	if record.Count == nil {
		return
	}
	row.BankedCount, row.CountAt = &record.Count.Value, record.Count.Order.At
	terms := record.Terms
	if terms == nil || terms.Count == nil || *terms.Count != record.Count.Value ||
		!record.AllowsDetail(terms.Order, *terms.Count) || len(terms.Grants) != *terms.Count {
		return
	}
	var next *time.Time
	for _, grant := range terms.Grants {
		if expiry := grant.ExpiresAt; expiry != nil {
			if !expiry.After(now) {
				return
			}
			if next == nil || expiry.Before(*next) {
				next = expiry
			}
		}
	}
	row.ExpiryKnown, row.NextExpiry, row.ExpiryAt = true, next, terms.Order.At
}
