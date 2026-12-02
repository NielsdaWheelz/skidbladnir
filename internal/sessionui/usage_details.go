package sessionui

import (
	"os/exec"
	"runtime"
	"slices"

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
	label, host, scope                      string
	sample, summary, balance                usageProfile
	detail                                  *bankRead
	stale, denied, reachable, balanceFailed bool
}

type quotaDetails struct {
	target               quotaTarget
	generation           uint64
	refresh, chooseFirst bool
	handoff              string
	grant                *api.QuotaRedeem
	offset               int
	confirmation         *quotaConfirmation
	pending              bool
}

type quotaConfirmation struct {
	target           quotaTarget
	machine, profile string
	account          string
	input            api.QuotaRedeem
	useFocused       bool
}

type quotaReceipt struct{ account, message string }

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
			choice.reachable = !choice.denied && peer.Error == nil && usage.failure == nil
			if !choice.denied {
				for _, reading := range usage.profiles {
					if reading.profile.Profile == profile {
						choice.summary, choice.sample, choice.balance = reading, reading, reading
						break
					}
				}
				choice.balanceFailed = usage.failure != nil || choice.summary.profile.ReadState == "unavailable"
				choice.stale = choice.balanceFailed
				if r := m.bankReads[choice.quotaTarget]; r != nil && r.scope == choice.scope {
					choice.detail = r
					if measuredBalance(r.balance) {
						choice.balance = r.balance
						choice.balanceFailed = r.balance.failed
					}
					if !r.binding.sample.receivedAt.IsZero() {
						choice.sample = r.binding.sample
						if r.binding.detailed {
							choice.stale = r.failed
						}
					}
				}
				if r := choice.sample.profile.Report; r != nil {
					age := choice.sample.observedAt.Sub(r.ReportedAt) + max(0, m.now.Sub(choice.sample.receivedAt))
					choice.stale = choice.stale || age >= usageStaleAfter
				}
			}
			choices = append(choices, choice)
		}
	}
	return choices
}

func (m *model) openQuotaDetails() tea.Cmd {
	m.fold = fold{kind: foldQuota}
	m.quotaDetails = quotaDetails{generation: m.quotaDetails.generation + 1, refresh: true, chooseFirst: true}
	if target := m.selectedUsageTarget(); quotaTargetIndex(m.quotaChoices(), target) >= 0 {
		m.quotaDetails.target = target
	}
	return nil
}

func (m *model) leaveQuotaDetails() {
	m.quotaDetails = quotaDetails{generation: m.quotaDetails.generation + 1}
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
	if next != d.target {
		*d = quotaDetails{target: next, generation: d.generation + 1, refresh: true, chooseFirst: true}
	}
	return nil
}

func (d *quotaDetails) selectGrant(profile api.ProfileUsage, grant api.QuotaGrant) {
	d.grant = &api.QuotaRedeem{AccountScope: profile.AccountScope, Seat: profile.Report.Seat, Grant: grant}
}

func (m *model) currentQuotaGrant(input api.QuotaRedeem) bool {
	r := m.bankReads[m.quotaDetails.target]
	return r != nil && r.detail != nil && r.scope == input.AccountScope && quotaIdentity(r.detail.Profile) == input.Seat &&
		slices.ContainsFunc(m.selectableQuotaGrants(), func(g api.QuotaGrant) bool { return g.Equal(input.Grant) })
}

func (m *model) selectableQuotaGrants() []api.QuotaGrant {
	d := &m.quotaDetails
	r := m.bankReads[d.target]
	if r == nil || r.detail == nil || r.failed || r.grantsInvalid || r.scope == "" || r.detail.Profile.ReadState != "ok" {
		return nil
	}
	report := r.detail.Profile.Report
	if report == nil || report.Seat == "" || report.BankedCount == nil || *report.BankedCount <= 0 {
		return nil
	}
	row := m.usageRowFor(d.target)
	if row == nil || row.seat != report.Seat || row.banked.count == nil || *row.banked.count != *report.BankedCount {
		return nil
	}
	hostNow := r.detail.ObservedAt.Add(max(0, m.now.Sub(r.receivedAt)))
	if hostNow.Sub(report.ReportedAt) >= usageStaleAfter {
		return nil
	}
	// The wire reader already validated the grant IDs and terms.
	var grants []api.QuotaGrant
	for _, grant := range report.Grants {
		if grant.ExpiresAt == nil || grant.ExpiresAt.After(hostNow) {
			grants = append(grants, grant)
		}
	}
	return grants
}

func (m *model) activateQuotaDetail() tea.Cmd {
	d := &m.quotaDetails
	choices := m.quotaChoices()
	index := quotaTargetIndex(choices, d.target)
	if index < 0 || choices[index].denied {
		return nil
	}
	choice := choices[index]
	if d.target.provider == "Claude" {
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
	if d.grant == nil || !m.currentQuotaGrant(*d.grant) {
		return nil
	}
	input := *d.grant
	input.RequestID = newUUID()
	d.confirmation = &quotaConfirmation{
		target: d.target, machine: choice.host, profile: choice.label,
		account: codexQuotaAccount(choice.detail.detail.Profile.Report), input: input,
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
	if d.target != confirmation.target || !m.currentQuotaGrant(confirmation.input) {
		d.refresh = true
		return nil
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
	d.grant, d.chooseFirst = nil, false
	if r := m.bankReads[confirmation.target]; r != nil {
		r.failed, r.detailBalance.failed = true, true
		if unknown {
			r.wanted, r.attemptPoll = true, m.usagePoll
		}
	}
	m.invalidateAccess(confirmation.target.machine, message.failure)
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
		selected := slices.IndexFunc(grants, func(grant api.QuotaGrant) bool { return d.grant != nil && grant.Equal(d.grant.Grant) })
		if selected >= 0 {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "review reset", keep: true, act: (*model).activateQuotaDetail})
		}
		if len(grants) > 1 || selected < 0 {
			keys = append(keys, key{keys: []string{"tab"}, show: "tab", label: "next reset", rank: 4, act: func(m *model) tea.Cmd {
				d.selectGrant(m.bankReads[d.target].detail.Profile, grants[(selected+1)%len(grants)])
				d.offset = 0
				return nil
			}})
		}
	} else if d.target.provider == "Claude" {
		choices := m.quotaChoices()
		if i := quotaTargetIndex(choices, d.target); i >= 0 && !choices[i].denied {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "open claude usage settings", keep: true, act: (*model).activateQuotaDetail})
		}
	}
	return keys
}
