package sessionui

import (
	"fmt"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func quotaGrantTitle(g api.QuotaGrant) string {
	if g.Title == "" {
		return "banked reset"
	}
	return g.Title
}

func quotaGrantTerms(g api.QuotaGrant) []string {
	coverage := g.Description
	if coverage == "" {
		coverage = "coverage unavailable"
	}
	expiry := "no expiry"
	if g.ExpiresAt != nil {
		expiry = "expires " + quotaLocalTime(*g.ExpiresAt)
	}
	return []string{quotaGrantTitle(g), coverage, expiry}
}

func (m *model) quotaText() []string {
	d := &m.quotaDetails
	if confirmation := d.confirmation; confirmation != nil {
		heading := fmt.Sprintf("%s · %d banked resets", confirmation.profile, *confirmation.input.Count)
		return append([]string{heading, confirmation.account}, quotaGrantTerms(confirmation.input.Grant)...)
	}
	if d.pending != nil {
		return []string{d.pending.profile}
	}
	view := m.quotaProfile(d.key)
	if view == nil {
		return []string{m.usageDeclarationState()}
	}
	heading := m.quotaName(*view) + " · " + view.Provider
	lines := []string{heading}

	if d.checking {
		lines = append(lines, "checking usage…")
	}
	if state := quotaState(view.State); state != "" {
		lines = append(lines, state)
	} else {
		lines = append(lines, quotaAccount(view.AccountLabel, view.WorkspaceLabel, view.Plan))
	}
	if view.Provider == "Antigravity" {
		if reading := view.AntigravityUsage; reading != nil && view.State == api.QuotaReady {
			for _, bucket := range reading.Buckets {
				balance := "amount unavailable"
				switch {
				case bucket.Disabled != nil && *bucket.Disabled:
					balance = "disabled"
				case bucket.RemainingFraction != nil:
					balance = fmt.Sprintf("%.1f%% remaining", 100**bucket.RemainingFraction)
				case bucket.RemainingAmount != nil:
					balance = fmt.Sprintf("%g remaining", *bucket.RemainingAmount)
				}
				label := fmt.Sprintf("%s · %s · %s", bucket.ID, balance, quotaAge(m.now.Sub(bucket.ObservedAt)))
				if bucket.ResetsAt != nil {
					label += " · resets " + bucket.ResetsAt.Local().Format("Jan 2 15:04 MST")
				}
				lines = append(lines, label)
			}
		}
		return lines
	}
	if view.Provider == "Claude" {
		lines = append(lines, "open claude usage settings", claudeUsageSettings)
		if reading := view.ClaudeUsage; reading != nil && view.State == api.QuotaReady {
			lines = claudeQuotaText(lines, reading, m.now)
		}
		return lines
	}
	if view.State == api.QuotaAccountConflict {
		return lines
	}
	return m.codexQuotaText(lines, *view)
}

func (m *model) codexQuotaText(lines []string, view api.QuotaProfileView) []string {
	d := &m.quotaDetails
	balance := "banked resets: unknown"
	if view.BankedCount != nil {
		balance = fmt.Sprintf("banked resets: %d · %s", *view.BankedCount, quotaAge(m.now.Sub(view.CountAt)))
	}
	lines = append(lines, balance)
	if view.BankedCount != nil && *view.BankedCount > 0 {
		expiry := "next expiry unknown"
		switch {
		case view.ExpiryKnown && view.NextExpiry == nil:
			expiry = "no expiry · " + quotaAge(m.now.Sub(view.ExpiryAt))
		case view.ExpiryKnown && view.NextExpiry.After(m.now):
			expiry = "next expiry " + quotaLocalTime(*view.NextExpiry) + " · " + quotaAge(m.now.Sub(view.ExpiryAt))
		}
		lines = append(lines, expiry)
	}
	grants := m.selectableQuotaGrants()
	for _, grant := range grants {
		terms := quotaGrantTerms(grant)
		if d.grant != nil && d.grant.Equal(grant) {
			terms[0] = "[" + terms[0] + "]"
		}
		lines = append(lines, terms[0]+" · "+terms[2])
	}
	if !d.unavailable && !d.checking && view.BankedCount != nil && *view.BankedCount > len(grants) {
		lines = append(lines, "reset details unavailable")
	}
	return codexQuotaWindows(lines, view, m.now)
}

func (m *model) quotaDetailsHeader(width int) []line {
	header := []line{usageTabs("now")}
	return header
}

func (m *model) quotaWindow(capacity, width int) ([]line, textWindow) {
	header := m.quotaDetailsHeader(width)
	return header, textWindow{rows: wrappedParagraphs(m.quotaText(), width), room: max(0, capacity-len(header))}
}

func (m *model) scrollQuotaDetails(delta int) {
	frame := m.chrome()
	width := max(0, frame.rowWidth-rowNameStart)
	_, window := m.quotaWindow(m.fold.capacity(frame.body), width)
	m.quotaDetails.offset = max(0, min(window.last(), m.quotaDetails.offset+delta))
}
