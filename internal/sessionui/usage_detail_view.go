package sessionui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

func quotaAccount(account, workspace, plan string) string {
	var labels []string
	for _, label := range []string{account, workspace, plan} {
		if label != "" && !slices.Contains(labels, label) {
			labels = append(labels, label)
		}
	}
	if len(labels) == 0 {
		return "account details unavailable"
	}
	return strings.Join(labels, " · ")
}

func quotaLocalTime(instant time.Time) string {
	return instant.Local().Format("2006-01-02 15:04:05.999999999 -07:00 MST")
}

func quotaAge(age time.Duration) string {
	if age < time.Minute {
		return "<1m old"
	}
	return displaytext.Countdown(age, time.Time{}) + " old"
}

func quotaDeadline(reset *time.Time, reference time.Time) string {
	if reset == nil {
		return "refill time unavailable"
	}
	when := quotaLocalTime(*reset)
	if !reset.After(reference) {
		return "refill passed · " + when
	}
	return "refills " + when + " · in " + displaytext.Countdown(reset.Sub(reference), reference)
}

func quotaDuration(minutes int) string {
	switch {
	case minutes > 0 && minutes%(24*60) == 0:
		return fmt.Sprintf("%dd", minutes/(24*60))
	case minutes > 0 && minutes%60 == 0:
		return fmt.Sprintf("%dh", minutes/60)
	case minutes > 0:
		return fmt.Sprintf("%dm", minutes)
	default:
		return "unknown window"
	}
}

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
		return []string{d.pending.profile, "using the selected reset…"}
	}
	view := m.quotaProfile(d.key)
	if view == nil {
		return []string{m.usageDeclarationState()}
	}
	heading := m.quotaName(*view) + " · " + view.Provider
	lines := []string{heading}
	if receipt, ok := m.quotaReceipts[quotaReceiptKey{m.usageFleet, d.key}]; ok {
		lines = append(lines, receipt.message+" · "+receipt.account)
	}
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
		if d.handoff != "" {
			lines = append(lines, d.handoff)
		}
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
	if d.unavailable || !d.checking && view.BankedCount != nil && *view.BankedCount > len(grants) {
		lines = append(lines, "reset details unavailable")
	}
	return codexQuotaWindows(lines, view, m.now)
}

// The session report only describes the enrolled account's measured allowance.
func ConversationUsageLines(view api.QuotaProfileView, now time.Time) []string {
	lines := []string{view.Label}
	if view.State != api.QuotaReady {
		return append(lines, "allowance unavailable for this account")
	}
	if view.Provider == "Claude" {
		if view.ClaudeUsage == nil {
			return append(lines, "allowance unavailable for this account")
		}
		return claudeQuotaText(lines, view.ClaudeUsage, now)
	}
	return codexQuotaWindows(lines, view, now)
}

func codexQuotaWindows(lines []string, view api.QuotaProfileView, now time.Time) []string {
	appendWindow := func(label string, used float64, reset *time.Time, at time.Time) {
		text := fmt.Sprintf("%s · %d%% left · %s · %s", label, percentLeft(used), quotaDeadline(reset, now), quotaAge(now.Sub(at)))
		if !slices.Contains(lines, text) {
			lines = append(lines, text)
		}
	}
	if view.FiveHour != nil {
		appendWindow("5h", view.FiveHour.UsedPercent, view.FiveHour.ResetsAt, view.WindowsAt)
	}
	if view.SevenDay != nil {
		appendWindow("7d", view.SevenDay.UsedPercent, view.SevenDay.ResetsAt, view.WindowsAt)
	}
	for _, meter := range view.Meters {
		label := meter.Label
		if label == "codex" {
			label = ""
		} else if label != "" {
			label += " "
		}
		for _, window := range meter.Windows {
			appendWindow(label+quotaDuration(window.DurationMinutes), window.UsedPercent, window.ResetsAt, meter.MeasuredAt)
		}
	}
	return lines
}

func claudeQuotaText(lines []string, reading *api.QuotaClaudeView, now time.Time) []string {
	for _, entry := range []struct {
		label  string
		window api.ClaudeWindow
	}{{"5h", reading.FiveHour}, {"7d", reading.SevenDay}, {"fable 7d", reading.FableSevenDay}} {
		window := entry.window
		if window.Usage == nil && window.Reset == nil {
			continue
		}
		amount, reset := "amount unavailable", "refill time unavailable"
		if window.Usage != nil {
			amount = fmt.Sprintf("%d%% left · %s", percentLeft(window.Usage.UsedPercent), quotaAge(now.Sub(window.Usage.FetchedAt)))
		}
		if window.Reset != nil {
			reset = "refill cleared"
			if window.Reset.ResetsAt != nil {
				reset = quotaDeadline(window.Reset.ResetsAt, now)
			}
			reset += " · " + quotaAge(now.Sub(window.Reset.FetchedAt))
		}
		lines = append(lines, entry.label+" · "+amount+" · "+reset)
	}
	return lines
}

func (m *model) quotaDetailsHeader(width int) []line {
	header := []line{usageTabs("now")}
	if confirm := m.quotaDetails.confirmation; confirm != nil {
		header[0] = line{{text: "usage · confirm reset", bold: true}}
		actions := "[cancel] use this reset"
		if confirm.useFocused {
			actions = "cancel [use this reset]"
		}
		for _, chunk := range wrapped(actions, width) {
			header = append(header, line{{text: chunk, bold: true}})
		}
	}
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
