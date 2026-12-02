package sessionui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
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
		account = "verified codex seat " + report.Seat
	}
	return quotaAccount(account, report.WorkspaceLabel, report.Plan)
}

func quotaLocalTime(instant time.Time) string {
	return instant.Local().Format("2006-01-02 15:04:05.999999999 -07:00 MST")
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
	if choice.detail != nil && choice.detail.lane.flight != 0 {

		lines = append(lines, "checking usage…")
	}
	rows := m.usageRows()
	if choice.denied {
		lines = append(lines, "access rejected")
	} else if choice.provider == "Claude" {
		lines = m.claudeQuotaText(lines, choice)
	} else {
		lines = m.codexQuotaText(lines, choice, usageRowFor(rows, choice.quotaTarget))
	}
	return append(lines, m.quotaChoiceText(choices, rows)...)
}

func (m *model) codexQuotaText(lines []string, choice quotaChoice, row *usageRow) []string {
	sample := choice.sample
	if r := choice.detail; r != nil && r.detail != nil && quotaIdentity(sample.profile) == quotaIdentity(r.detail.Profile) {
		// Detail can carry account and meter labels absent from a summary.
		if report := r.detail.Profile.Report; report != nil {
			lines = append(lines, codexQuotaAccount(report))
		}
	} else if report := sample.profile.Report; report != nil {
		lines = append(lines, codexQuotaAccount(report))
	}
	balance := "banked resets: unknown"
	if row != nil {
		if row.seat != "" {
			lines = append(lines, "seat "+row.seat)
		}
		if b := row.banked; b.count != nil {
			balance = fmt.Sprintf("banked resets: %d", *b.count)
			if b.stale {
				balance += " · retained / stale · " + quotaAge(b.age)
			}
			if b.source.quotaTarget != choice.quotaTarget {
				balance += " · " + b.source.host + " / " + b.source.label
			}
		}
	}
	lines = append(lines, balance)
	r := choice.detail
	if r != nil && r.problem != "" {
		lines = append(lines, "reset details unavailable here · "+r.problem)
	}
	if choice.sample.profile.ReadState == "no_login" {
		lines = append(lines, "signed out")
	}
	if r != nil && r.detail != nil && !r.grantsInvalid && r.detail.Profile.Report != nil {
		report := r.detail.Profile.Report
		age := r.detail.ObservedAt.Sub(report.ReportedAt) + max(0, m.now.Sub(r.receivedAt))
		if r.failed || age >= usageStaleAfter {
			lines = append(lines, "reset details retained / stale · "+quotaAge(age))
		}
		for _, grant := range report.Grants {
			terms := quotaGrantTerms(grant)
			if selected := m.quotaDetails.grant; selected != nil && selected.Grant.Equal(grant) {
				terms[0] = "[" + terms[0] + "]"
			}
			lines = append(lines, terms[0]+" · "+terms[2])
		}
		if report.BankedCount != nil && *report.BankedCount > len(report.Grants) {
			lines = append(lines, "some reset details unavailable here · see the native codex usage screen")
		}
	} else if row != nil && row.banked.count != nil && *row.banked.count > 0 && (r == nil || r.problem == "") {
		lines = append(lines, "reset details unavailable here · see the native codex usage screen")
	}
	if report := sample.profile.Report; report != nil {
		elapsed := max(0, m.now.Sub(sample.receivedAt))
		age := sample.observedAt.Sub(report.ReportedAt) + elapsed
		fact := "native reading · " + quotaAge(age)
		if choice.stale {
			fact += " · retained / stale"
		}
		lines = append(lines, fact)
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
	} else if r == nil || r.lane.flight == 0 {
		lines = append(lines, "native usage unavailable")
	}
	// Estimate only from a currently attributable local foreground on this
	// machine. No terminal evidence supplies a deadline or a grant.
	peer := m.peers[m.peerIndex(choice.machine)]
	if peer.Error != nil {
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

func (m *model) quotaChoiceText(choices []quotaChoice, rows []usageRow) []string {
	lines := []string{"machine / profile"}
	for _, choice := range choices {
		name := choice.host + " / " + choice.label
		if choice.label != choice.key || choice.host != choice.machine {
			name += " (" + choice.machine + " / " + choice.key + ")"
		}
		if choice.quotaTarget == m.quotaDetails.target {
			name = "› " + name
		}
		if choice.denied {
			name += " · access rejected"
		} else if seat := quotaIdentity(choice.sample.profile); choice.provider == "Codex" && seat != "" {
			if row := usageRowFor(rows, choice.quotaTarget); row != nil {
				first := row.sources[0]
				if first.quotaTarget != choice.quotaTarget {
					name += " · same seat as " + first.host + " / " + first.label
				} else if row.banked.count != nil {
					name += fmt.Sprintf(" · %d banked", *row.banked.count)
				}
			}
		} else if choice.provider == "Codex" {
			switch {
			case choice.sample.profile.ReadState == "no_login":
				name += " · signed out"
			case choice.sample.profile.Report != nil:
				name += " · identity unavailable"
			case choice.balanceFailed || !choice.reachable:
				name += " · usage unavailable"
			default:
				name += " · no reading"
			}
		}
		lines = append(lines, name)
	}
	return lines
}

func (m *model) claudeQuotaText(lines []string, choice quotaChoice) []string {
	d, r := &m.quotaDetails, choice.detail
	if r != nil && r.detail != nil {
		profile := r.detail.Profile
		lines = append(lines, quotaAccount(profile.AccountLabel, profile.WorkspaceLabel, profile.Plan))
	}
	lines = append(lines, "open claude usage settings", claudeUsageSettings)
	if d.handoff != "" {
		lines = append(lines, d.handoff)
	}
	if r == nil || r.detail == nil || r.detail.ClaudeUsage == nil {
		if r == nil || r.lane.flight == 0 {
			lines = append(lines, "account reading unavailable")
		}
		return lines
	}
	reading := r.detail.ClaudeUsage
	label := "claude account reading"
	if r.failed {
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
