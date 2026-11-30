package sessionui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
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

func codexQuotaAccount(report *api.QuotaReport) string {
	account := report.AccountLabel
	if account == "" && report.Seat != "" {
		account = "verified codex seat " + report.Seat[:min(12, len(report.Seat))]
	}
	return quotaAccount(account, report.WorkspaceLabel, report.Plan)
}

func quotaLocalTime(instant time.Time) string {
	return instant.Local().Format("2006-01-02 15:04:05.999999999 -07:00")
}

func quotaAge(age time.Duration) string {
	if age < time.Minute {
		return "<1m old"
	}
	return countdown(age, time.Time{}) + " old"
}

func quotaDeadline(reset *time.Time, reference time.Time) string {
	if reset == nil {
		return "refill time unavailable"
	}
	when := quotaLocalTime(*reset)
	if !reset.After(reference) {
		return "refill passed · " + when
	}
	return "refills " + when + " · in " + countdown(reset.Sub(reference), reference)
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

func quotaReportAhead(sample usageProfile, now time.Time) bool {
	report := sample.profile.Report
	elapsed := max(0, now.Sub(sample.receivedAt))
	for _, meter := range report.Meters {
		for _, window := range meter.Windows {
			if window.ResetsAt == nil || window.ResetsAt.Sub(sample.observedAt) > elapsed {
				return true
			}
		}
	}
	return usageWindowAvailable(report.FiveHour, sample.observedAt, elapsed) ||
		usageWindowAvailable(report.SevenDay, sample.observedAt, elapsed)
}

func quotaSeatWinners(choices []quotaChoice, now time.Time) map[string]quotaChoice {
	winners := make(map[string]quotaChoice)
	for _, candidate := range choices {
		report := candidate.sample.profile.Report
		if report == nil || report.Seat == "" {
			continue
		}
		old, known := winners[report.Seat]
		if known {
			ahead, oldAhead := quotaReportAhead(candidate.sample, now), quotaReportAhead(old.sample, now)
			switch {
			case ahead != oldAhead:
				if !ahead {
					continue
				}
			case ahead && candidate.stale != old.stale:
				if candidate.stale {
					continue
				}
			default:
				if !usageLater(candidate.sample.receivedAt, candidate.machine, old.sample.receivedAt, old.machine) {
					continue
				}
			}
		}
		winners[report.Seat] = candidate
	}
	return winners
}

func (m *model) quotaText() []string {
	d := &m.quotaDetails
	choices := m.quotaChoices()
	index := quotaTargetIndex(choices, d.target)
	if index < 0 {
		if d.target != (quotaTarget{}) {
			lines := []string{"selected machine or profile is unavailable"}
			if receipt, ok := m.quotaReceipts[d.target]; ok {
				lines = append(lines, receipt.message+" · "+receipt.account)
			}
			return lines
		}
		return []string{m.usageDeclarationState()}
	}
	choice := choices[index]
	lines := []string{choice.label + " · " + choice.host + " · " + choice.provider}
	if d.pending {
		return append(lines, "using the selected reset…")
	}
	if confirmation := d.confirmation; confirmation != nil {
		lines = []string{confirmation.profile + " · " + confirmation.machine, confirmation.account}
		return append(lines, quotaGrantTerms(confirmation.input.Grant)...)
	}

	if receipt, ok := m.quotaReceipts[d.target]; ok {
		lines = append(lines, receipt.message+" · "+receipt.account)
	}
	if d.reading {
		lines = append(lines, "checking usage…")
	}
	if d.target.provider == "Claude" {
		lines = m.claudeQuotaText(lines)
	} else {
		lines = m.codexQuotaText(lines, &choices[index])
	}
	return append(lines, m.quotaChoiceText(choices)...)
}

func (m *model) codexQuotaText(lines []string, choice *quotaChoice) []string {
	d := &m.quotaDetails
	scoped := d.detail == nil || d.detail.Profile.AccountScope != "" && d.detail.Profile.AccountScope == choice.scope
	if !scoped {
		choice.sample = usageProfile{}
	}
	sample, retained := choice.sample, true
	if d.detail != nil && d.detail.Profile.Report != nil {
		report := d.detail.Profile.Report
		sample = usageProfile{
			profile:    fleetclient.ProfileUsage{Report: report},
			observedAt: d.detail.ObservedAt, receivedAt: d.receivedAt,
		}
		retained = d.stale
		if !d.stale {
			choice.sample, choice.stale = sample, false
		}
	}
	if report := sample.profile.Report; report != nil {
		lines = append(lines, codexQuotaAccount(report))
		elapsed := max(0, m.now.Sub(sample.receivedAt))
		age := sample.observedAt.Sub(report.ReportedAt) + elapsed
		fact := "native reading · " + quotaAge(age)
		if retained || age >= usageStaleAfter {
			fact += " · retained / stale"
		}
		lines = append(lines, fact)
		switch {
		case report.BankedCount == nil:
			lines = append(lines, "banked resets: unknown")
		case *report.BankedCount == 0:
			lines = append(lines, "banked resets: 0")
		default:
			lines = append(lines, fmt.Sprintf("banked resets: %d", *report.BankedCount))
			grants := m.selectableQuotaGrants()
			if len(grants) == 0 {
				if report.Grants == nil {
					lines = append(lines, "reset details unavailable here · see the native codex usage screen")
				} else {
					lines = append(lines, "no selectable reset here · see the native codex usage screen")
				}
				lines = append(lines, "https://chatgpt.com/codex/settings/usage")
			} else {
				for _, grant := range grants {
					title := quotaGrantTitle(grant)
					if grant.ID == d.grant {
						title = "[" + title + "]"
					}
					lines = append(lines, title)
				}
				if *report.BankedCount > len(grants) {
					lines = append(lines, "some banked resets have no selectable details here")
				}
			}
		}
		reference := sample.observedAt.Add(elapsed)
		appendWindow := func(label string, used float64, reset *time.Time) {
			lines = append(lines, fmt.Sprintf("%s · %d%% left · %s", label, percentLeft(used), quotaDeadline(reset, reference)))
		}
		for _, meter := range report.Meters {
			label := meter.Label
			if label == "" {
				label = meter.ID
			}
			for _, window := range meter.Windows {
				appendWindow(label+" "+quotaDuration(window.DurationMinutes), window.UsedPercent, window.ResetsAt)
			}
		}
		if len(report.Meters) == 0 {
			if report.FiveHour != nil {
				appendWindow("5h", report.FiveHour.UsedPercent, report.FiveHour.ResetsAt)
			}
			if report.SevenDay != nil {
				appendWindow("7d", report.SevenDay.UsedPercent, report.SevenDay.ResetsAt)
			}
		}
		if len(report.Meters) != 0 || report.FiveHour != nil || report.SevenDay != nil {
			return lines
		}
	} else if !d.reading {
		lines = append(lines, "native usage unavailable")
	}
	// Estimate only from a currently attributable local foreground on this
	// machine. No terminal evidence supplies a deadline or a grant.
	peer := m.peers[m.peerIndex(choice.machine)]
	if peer.Error != nil || !scoped {
		return lines
	}
	usage := codexTerminalSample(peer, choice.key, choice.provider)
	if usage == nil || usage.FiveHour == nil && usage.SevenDay == nil {
		return lines
	}
	lines = append(lines, "estimated from terminal · "+quotaAge(m.now.Sub(peer.ReceivedAt)))
	if window := usage.FiveHour; window != nil {
		lines = append(lines, fmt.Sprintf("5h · ~%d%% left · refill time unavailable", percentLeft(window.UsedPercent)))
	}
	if window := usage.SevenDay; window != nil {
		lines = append(lines, fmt.Sprintf("7d · ~%d%% left · refill time unavailable", percentLeft(window.UsedPercent)))
	}
	return lines
}

func (m *model) quotaChoiceText(choices []quotaChoice) []string {
	lines := []string{"machine / profile"}
	winners := quotaSeatWinners(choices, m.now)
	for _, choice := range choices {
		name := choice.host + " / " + choice.label
		if choice.quotaTarget == m.quotaDetails.target {
			name = "› " + name
		}
		if report := choice.sample.profile.Report; report != nil {
			if report.Seat == "" {
				name += " · identity unavailable"
			} else if winner := winners[report.Seat]; winner.quotaTarget != choice.quotaTarget {
				name += " · same seat as " + winner.host + " / " + winner.label
			} else if report.BankedCount != nil {
				name += fmt.Sprintf(" · %d banked", *report.BankedCount)
			}
		}
		lines = append(lines, name)
	}
	return lines
}

func (m *model) claudeQuotaText(lines []string) []string {
	d := &m.quotaDetails
	if d.detail != nil {
		profile := d.detail.Profile
		lines = append(lines, quotaAccount(profile.AccountLabel, profile.WorkspaceLabel, profile.Plan))
	}
	lines = append(lines, "open claude usage settings", claudeUsageSettings)
	if d.handoff != "" {
		lines = append(lines, d.handoff)
	}
	if d.detail == nil || d.detail.ClaudeUsage == nil {
		if !d.reading {
			lines = append(lines, "account reading unavailable")
		}
		return lines
	}
	reading := d.detail.ClaudeUsage
	label := "claude account reading"
	if d.stale {
		label += " · retained / stale"
	}
	lines = append(lines, label)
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
			amount = fmt.Sprintf("%d%% left · %s", percentLeft(window.Usage.UsedPercent), quotaAge(m.now.Sub(window.Usage.FetchedAt)))
		}
		if window.Reset != nil {
			reset = "refill cleared"
			if window.Reset.ResetsAt != nil {
				reset = quotaDeadline(window.Reset.ResetsAt, m.now)
			}
			reset += " · " + quotaAge(m.now.Sub(window.Reset.FetchedAt))
		}
		lines = append(lines, entry.label+" · "+amount+" · "+reset)
	}
	return lines
}

func (m *model) wrappedQuotaText(width int) []line {
	var lines []line
	for _, text := range m.quotaText() {
		for _, chunk := range wrapped(text, width) {
			lines = append(lines, line{{text: chunk}})
		}
	}
	return lines
}

func (m *model) quotaDetailsHeader(width int) []line {
	header := []line{{{text: "usage details", bold: true}}}
	if confirm := m.quotaDetails.confirmation; confirm != nil {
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

func (m *model) quotaDetailLines(capacity, width int) []line {
	header := m.quotaDetailsHeader(width)
	room := max(0, capacity-len(header))
	lines := m.wrappedQuotaText(width)
	start := min(m.quotaDetails.offset, max(0, len(lines)-room))
	return append(header, lines[start:min(len(lines), start+room)]...)
}

func (m *model) scrollQuotaDetails(delta int) {
	frame := m.chrome()
	width := max(0, frame.rowWidth-rowNameStart)
	room := max(0, m.fold.capacity(frame.body)-len(m.quotaDetailsHeader(width)))
	end := max(0, len(m.wrappedQuotaText(width))-room)
	m.quotaDetails.offset = max(0, min(end, m.quotaDetails.offset+delta))
}
