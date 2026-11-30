package sessionui

import "time"

type bankedUsage struct {
	count         *int
	varies, stale bool
	expiryKnown   bool // true with nil nextExpiry when all grants explicitly have no expiry
	nextExpiry    *time.Time
	source        quotaChoice
}

// Compact rows are keyed by configured profile name. Only a native seat can
// establish that two physical profiles share the same balance.
func compactBanked(choices []quotaChoice, reads map[quotaTarget]*bankRead, now time.Time) map[string]bankedUsage {
	type bindings struct {
		first              quotaChoice
		seat               string
		physical           int
		unresolved, varies bool
	}
	groups := make(map[string]bindings)
	var verified []quotaChoice
	for _, choice := range choices {
		group := groups[choice.key]
		if group.physical == 0 {
			group.first = choice
		}
		group.physical++
		report := choice.sample.profile.Report
		switch {
		case choice.provider != "Codex" || choice.denied || report == nil || report.Seat == "":
			group.unresolved = true
		default:
			if group.seat != "" && group.seat != report.Seat {
				group.varies = true
			}
			group.seat = report.Seat
			verified = append(verified, choice)
		}
		groups[choice.key] = group
	}
	balances := quotaSeatWinners(verified, now)
	// A source can report a known seat even though its compact row combines
	// several seats. Enrich only a row whose visible balance and seat agree.
	var eligible []quotaChoice
	for _, choice := range verified {
		group := groups[choice.key]
		if group.varies || group.unresolved || choice.stale || choice.scope == "" {
			continue
		}
		report := choice.sample.profile.Report
		balance := balances[report.Seat].sample.profile.Report.BankedCount
		if balance != nil && *balance > 0 && report.BankedCount != nil && *report.BankedCount == *balance {
			eligible = append(eligible, choice)
		}
	}
	sources := quotaSeatWinners(eligible, now)
	rows := make(map[string]bankedUsage, len(groups))
	for key, group := range groups {
		if group.varies {
			rows[key] = bankedUsage{varies: true}
			continue
		}
		if group.unresolved && group.physical > 1 {
			continue
		}
		choice := group.first
		if group.seat != "" {
			choice = balances[group.seat]
		}
		report := choice.sample.profile.Report
		if choice.denied || choice.provider != "Codex" || report == nil || report.BankedCount == nil {
			continue
		}
		row := bankedUsage{count: report.BankedCount, stale: choice.stale}
		if source, ok := sources[group.seat]; ok && !row.stale {
			row.source = source
			row.nextExpiry, row.expiryKnown = bankedExpiry(source, choice.sample.receivedAt, reads[source.quotaTarget], now)
		}
		rows[key] = row
	}
	return rows
}

// The detail must belong to this summary generation on the addressed host.
// Across hosts only local receipt instants are comparable.
func bankedExpiry(source quotaChoice, balanceReceipt time.Time, read *bankRead, now time.Time) (*time.Time, bool) {
	if read == nil || read.summary != source.sample || read.receivedAt.Before(balanceReceipt) {
		return nil, false
	}
	detail := read.detail
	profile := detail.Profile
	report, summary := profile.Report, source.sample.profile.Report
	if profile.AccountScope != source.scope || report == nil || report.Seat != summary.Seat {
		return nil, false
	}
	if report.BankedCount == nil || *report.BankedCount != *summary.BankedCount || len(report.Grants) != *report.BankedCount {
		return nil, false
	}
	if detail.ObservedAt.Before(source.sample.observedAt) || report.ReportedAt.Before(summary.ReportedAt) {
		return nil, false
	}
	hostNow := detail.ObservedAt.Add(max(0, now.Sub(read.receivedAt)))
	if hostNow.Sub(report.ReportedAt) >= usageStaleAfter {
		return nil, false
	}
	// The gateway already filters out unrecognized, duplicate and ineligible grants.
	var next *time.Time
	for _, grant := range report.Grants {
		if expiry := grant.ExpiresAt; expiry != nil {
			if !expiry.After(hostNow) {
				return nil, false
			}
			if next == nil || expiry.Before(*next) {
				next = expiry
			}
		}
	}
	return next, true
}
