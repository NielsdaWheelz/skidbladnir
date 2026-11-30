package sessionui

import (
	"context"
	"crypto/rand"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

const claudeUsageSettings = "https://claude.ai/settings/usage"

type quotaTarget struct {
	machine, key, provider string
}

type quotaChoice struct {
	quotaTarget
	label, host, scope string
	sample             usageProfile
	stale, denied      bool
}

type quotaDetails struct {
	target       quotaTarget
	read         context.CancelFunc
	reading      bool
	available    bool
	generation   uint64
	detail       *api.UsageDetail
	receivedAt   time.Time
	stale        bool
	scope        string
	handoff      string
	grant        string
	offset       int
	confirmation *quotaConfirmation
	pending      bool
}

type quotaConfirmation struct {
	target           quotaTarget
	machine, profile string
	account          string
	input            api.QuotaRedeem
	useFocused       bool
}

type quotaReceipt struct{ account, message string }

type quotaReadMsg struct {
	target     quotaTarget
	generation uint64
	detail     api.UsageDetail
	failure    *fleetclient.Failure
}

type quotaRedeemMsg struct {
	confirm quotaConfirmation
	result  api.QuotaRedeemResult
	failure *fleetclient.Failure
}

type quotaHandoffMsg struct {
	target     quotaTarget
	generation uint64
	err        error
}

func quotaTargetIndex(choices []quotaChoice, target quotaTarget) int {
	return slices.IndexFunc(choices, func(choice quotaChoice) bool { return choice.quotaTarget == target })
}

func (m *model) quotaChoices() []quotaChoice {
	var choices []quotaChoice
	for index, peer := range m.peers {
		usage := m.usagePeers[index]
		profiles := peer.Profiles
		if profiles == nil {
			for _, sample := range usage.profiles {
				profiles = append(profiles, sample.profile.Profile)
			}
		}
		for _, profile := range profiles {
			if profile.Provider != "Codex" && profile.Provider != "Claude" {
				continue
			}
			choice := quotaChoice{
				quotaTarget: quotaTarget{peer.Machine, profile.Key, profile.Provider},
				label:       profile.Label, host: peer.Label, scope: profile.AccountScope,
				denied: accessRejected(peer.Error) || accessRejected(usage.failure),
			}
			for _, reading := range usage.profiles {
				report := reading.profile.Report
				if reading.profile.Profile != profile || choice.denied {
					continue
				}
				choice.sample = reading
				if report != nil {
					age := reading.observedAt.Sub(report.ReportedAt) + max(0, m.now.Sub(reading.receivedAt))
					choice.stale = usage.failure != nil || reading.profile.ReadState != "ok" || age >= usageStaleAfter
				}
				break
			}
			choices = append(choices, choice)
		}
	}
	return choices
}

func (m *model) openQuotaDetails() tea.Cmd {
	m.fold = fold{kind: foldQuota}
	m.quotaDetails = quotaDetails{generation: m.quotaDetails.generation + 1}
	choices := m.quotaChoices()
	if row := m.selectedRow(); row != nil {
		current := m.current(row)
		if current.Agent != nil {
			target := quotaTarget{current.Machine, current.Agent.Profile, current.Agent.Provider}
			if quotaTargetIndex(choices, target) >= 0 {
				m.quotaDetails.target = target
			}
		}
	}
	return m.refreshQuotaDetail()
}

func (m *model) leaveQuotaDetails() {
	d := &m.quotaDetails
	if d.read != nil {
		d.read()
	}
	m.quotaDetails = quotaDetails{generation: d.generation + 1}
	m.fold = fold{}
}

func (m *model) moveQuotaTarget(delta int) tea.Cmd {
	d := &m.quotaDetails
	choices := m.quotaChoices()
	at := quotaTargetIndex(choices, d.target)
	if len(choices) == 0 {
		return nil
	}
	next := choices[max(0, min(len(choices)-1, at+delta))].quotaTarget
	if next == d.target {
		return nil
	}
	d.target, d.detail, d.stale = next, nil, false
	d.offset, d.handoff = 0, ""
	return m.refreshQuotaDetail()
}

func (m *model) refreshQuotaDetail() tea.Cmd {
	d := &m.quotaDetails
	if d.read != nil {
		d.read()
	}
	d.generation++
	d.reading = false
	d.read = nil
	d.confirmation = nil
	d.grant = ""
	d.stale = d.detail != nil
	choices := m.quotaChoices()
	if d.target == (quotaTarget{}) && len(choices) != 0 {
		d.target = choices[0].quotaTarget
	}
	target, generation := d.target, d.generation
	index := quotaTargetIndex(choices, target)
	if index < 0 {
		d.detail = nil
		return nil
	}
	d.available, d.scope = !choices[index].denied, choices[index].scope
	ctx, cancel := context.WithCancel(m.ctx)
	d.read, d.reading = cancel, true
	client := m.client
	return func() tea.Msg {
		defer cancel()
		value, failure := client.UsageDetail(ctx, target.machine, target.key)
		return quotaReadMsg{target, generation, value, failure}
	}
}

func (m *model) reconcileQuotaDetail() tea.Cmd {
	d := &m.quotaDetails
	if m.fold.kind != foldQuota || d.pending {
		return nil
	}
	choices := m.quotaChoices()
	index := quotaTargetIndex(choices, d.target)
	if d.target == (quotaTarget{}) && len(choices) != 0 {
		return m.refreshQuotaDetail()
	}
	if index < 0 || choices[index].denied {
		if d.read != nil {
			d.read()
		}
		d.generation++
		d.available, d.reading, d.read, d.detail, d.confirmation = false, false, nil, nil, nil
		return nil
	}
	choice := choices[index]
	changedBinding := d.detail != nil && choice.sample.observedAt.After(d.detail.ObservedAt) &&
		quotaBindingChanged(d.detail.Profile, choice.sample.profile)
	if !d.available || d.scope != choice.scope || changedBinding {
		d.detail = nil
		return m.refreshQuotaDetail()
	}
	return nil
}

func quotaBindingChanged(details api.ProfileUsage, newer fleetclient.ProfileUsage) bool {
	if newer.ReadState == "no_login" {
		return details.ClaudeAccount != ""
	}
	if newer.ReadState != "ok" {
		return false
	}
	if details.ClaudeAccount != "" && newer.ClaudeAccount != "" {
		return details.ClaudeAccount != newer.ClaudeAccount
	}
	return details.Report != nil && details.Report.Seat != "" && newer.Report != nil &&
		newer.Report.Seat != "" && details.Report.Seat != newer.Report.Seat
}

func (m *model) acceptQuotaDetail(message quotaReadMsg) {
	d := &m.quotaDetails
	if m.fold.kind != foldQuota || d.target != message.target || d.generation != message.generation {
		return
	}
	d.read, d.reading = nil, false
	if message.failure != nil {
		if accessRejected(message.failure) {
			d.detail, d.stale, d.available = nil, false, false
			m.invalidateAccess(message.target.machine, message.failure)
		}
		return
	}
	profile := message.detail.Profile
	if profile.Provider != d.target.provider {
		return
	}
	if previous := d.detail; previous != nil {
		sameScope := profile.AccountScope != "" && profile.AccountScope == previous.Profile.AccountScope
		if sameScope && profile.ReadState == "unavailable" {
			return // Keep the previous observation and its stale marker.
		}
		if sameScope && previous.ClaudeUsage != nil && profile.ClaudeAccount == previous.ClaudeUsage.Account {
			record := *previous.ClaudeUsage
			if message.detail.ClaudeUsage != nil {
				record.Merge(*message.detail.ClaudeUsage)
			}
			message.detail.ClaudeUsage = &record
		}
	}
	d.detail, d.receivedAt, d.stale = &message.detail, m.now, false
	if grants := m.selectableQuotaGrants(); len(grants) != 0 {
		d.grant = grants[0].ID
	}
}

func (m *model) selectableQuotaGrants() []api.QuotaGrant {
	d := &m.quotaDetails
	if d.detail == nil || d.reading || d.stale || d.detail.Profile.AccountScope == "" {
		return nil
	}
	report := d.detail.Profile.Report
	elapsed := max(0, m.now.Sub(d.receivedAt))
	if report == nil || report.Seat == "" || report.BankedCount == nil || *report.BankedCount <= 0 {
		return nil
	}
	var grants []api.QuotaGrant
	counts := make(map[string]int)
	for _, grant := range report.Grants {
		counts[grant.ID]++
	}
	for _, grant := range report.Grants {
		if grant.ID != "" && counts[grant.ID] == 1 && grant.Type == "codexRateLimits" &&
			(grant.ExpiresAt == nil || grant.ExpiresAt.After(d.detail.ObservedAt.Add(elapsed))) {
			grants = append(grants, grant)
		}
	}
	return grants
}

func (m *model) activateQuotaDetail() tea.Cmd {
	d := &m.quotaDetails
	if d.target.provider == "Claude" && d.available {
		target, generation := d.target, d.generation
		d.handoff = "opening claude usage settings…"
		return func() tea.Msg {
			opener := "xdg-open"
			if runtime.GOOS == "darwin" {
				opener = "open"
			}
			err := exec.CommandContext(m.ctx, opener, claudeUsageSettings).Run()
			return quotaHandoffMsg{target, generation, err}
		}
	}
	grants := m.selectableQuotaGrants()
	selected := slices.IndexFunc(grants, func(grant api.QuotaGrant) bool { return grant.ID == d.grant })
	if selected < 0 {
		return nil
	}
	var id [16]byte
	rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	report := d.detail.Profile.Report
	choices := m.quotaChoices()
	index := quotaTargetIndex(choices, d.target)
	if index < 0 {
		return nil
	}
	choice := choices[index]
	d.confirmation = &quotaConfirmation{
		target: d.target, machine: choice.host, profile: choice.label, account: codexQuotaAccount(report),
		input: api.QuotaRedeem{
			AccountScope: d.detail.Profile.AccountScope, Seat: report.Seat, Grant: grants[selected],
			RequestID: fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]),
		},
	}
	d.offset = 0
	return nil
}

func (m *model) submitQuotaConfirmation() tea.Cmd {
	d := &m.quotaDetails
	frame := m.chrome()
	if d.confirmation.useFocused && len(m.quotaDetailsHeader(max(0, frame.rowWidth-rowNameStart))) >= m.fold.capacity(frame.body) {
		m.fail("grow the window to see this confirmation")
		return nil
	}
	confirmation := *d.confirmation
	d.confirmation = nil
	d.offset = 0
	if !confirmation.useFocused {
		return nil
	}
	if !slices.ContainsFunc(m.selectableQuotaGrants(), func(grant api.QuotaGrant) bool { return grant.ID == confirmation.input.Grant.ID }) {
		return m.refreshQuotaDetail()
	}
	d.pending = true
	ctx, client := m.ctx, m.client
	return func() tea.Msg {
		result, failure := client.RedeemQuota(ctx, confirmation.target.machine, confirmation.target.key, confirmation.input)
		return quotaRedeemMsg{confirmation, result, failure}
	}
}

func (m *model) acceptQuotaRedemption(message quotaRedeemMsg) tea.Cmd {
	confirmation := message.confirm
	if m.quotaReceipts == nil {
		m.quotaReceipts = make(map[quotaTarget]quotaReceipt)
	}
	receipt := quotaReceipt{account: confirmation.profile + " · " + confirmation.machine + " · " + confirmation.account, message: message.result.Message}
	unknown := message.failure != nil && message.failure.Dispatch != "not_sent"
	switch {
	case unknown:
		receipt.message = "outcome unknown · refresh to inspect the latest readings"
	case message.failure != nil:
		receipt.message = "nothing was sent · review fresh details"
		if message.failure.Message != "" {
			receipt.message = "nothing was sent · " + message.failure.Message + " · review fresh details"
		}

	}
	m.quotaReceipts[confirmation.target] = receipt
	d := &m.quotaDetails
	d.pending = false
	d.stale = d.detail != nil
	if message.failure != nil && accessRejected(message.failure) {
		d.detail, d.stale = nil, false
		m.invalidateAccess(confirmation.target.machine, message.failure)
	}
	if m.fold.kind == foldQuota && d.target == confirmation.target && !unknown {
		return m.refreshQuotaDetail()
	}
	return nil
}

func (m *model) quotaDetailKeys() []key {
	d := &m.quotaDetails
	if d.pending {
		return nil
	}
	if d.confirmation != nil {
		return []key{
			{keys: []string{"esc"}, show: "esc", label: "cancel", keep: true, act: func(m *model) tea.Cmd { d.confirmation = nil; d.offset = 0; return nil }},
			{keys: []string{"left", "shift+tab"}, show: "←", label: "cancel", act: func(m *model) tea.Cmd { d.confirmation.useFocused = false; return nil }},
			{keys: []string{"right", "tab"}, show: "→", label: "use this reset", act: func(m *model) tea.Cmd { d.confirmation.useFocused = true; return nil }},
			{keys: []string{"enter"}, show: "enter", label: "activate", keep: true, act: (*model).submitQuotaConfirmation},
			{keys: []string{"up"}, act: func(m *model) tea.Cmd { m.scrollQuotaDetails(-1); return nil }},
			{keys: []string{"down"}, act: func(m *model) tea.Cmd { m.scrollQuotaDetails(1); return nil }},
			{keys: []string{"ctrl+r"}, act: (*model).refreshManually},
		}
	}
	keys := []key{
		{keys: []string{"esc", "U"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd { m.leaveQuotaDetails(); return nil }},
		{keys: []string{"left"}, show: "←→", label: "profile", keep: true, act: func(m *model) tea.Cmd { return m.moveQuotaTarget(-1) }},
		{keys: []string{"right"}, act: func(m *model) tea.Cmd { return m.moveQuotaTarget(1) }},
		{keys: []string{"up"}, show: "↑↓", label: "scroll", rank: 2, act: func(m *model) tea.Cmd { m.scrollQuotaDetails(-1); return nil }},
		{keys: []string{"down"}, act: func(m *model) tea.Cmd { m.scrollQuotaDetails(1); return nil }},
		{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh", rank: 3, act: (*model).refreshManually},
	}
	grants := m.selectableQuotaGrants()
	if len(grants) > 0 {
		selected := slices.IndexFunc(grants, func(grant api.QuotaGrant) bool { return grant.ID == d.grant })
		if selected >= 0 {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "review reset", keep: true, act: (*model).activateQuotaDetail})
		}
		if len(grants) > 1 || selected < 0 {
			keys = append(keys, key{keys: []string{"tab"}, show: "tab", label: "next reset", rank: 4, act: func(m *model) tea.Cmd {
				d.grant = grants[(selected+1)%len(grants)].ID
				d.offset = 0
				return nil
			}})
		}
	} else if d.target.provider == "Claude" && d.available {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "open claude usage settings", keep: true, act: (*model).activateQuotaDetail})
	}
	return keys
}
