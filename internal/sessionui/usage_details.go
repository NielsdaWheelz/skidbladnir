package sessionui

import (
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

const claudeUsageSettings = "https://claude.ai/settings/usage"

type quotaDetails struct {
	key          string
	generation   uint64
	next         time.Time
	checking     bool
	unavailable  bool
	preparation  api.QuotaPreparation
	grant        *api.QuotaGrant
	confirmation *quotaConfirmation
	pending      *quotaConfirmation
	offset       int
	handoff      string
}

type quotaConfirmation struct {
	id                        quotaReceiptKey
	profile, machine, account string
	input                     api.QuotaRedeem
	useFocused                bool
}

type quotaReceiptKey struct{ fleet, profile string }
type quotaReceipt struct{ account, message string }

type quotaPrepareMsg struct {
	generation uint64
	value      api.QuotaPreparation
	failure    *fleetclient.Failure
}

type quotaRedeemMsg struct {
	confirm quotaConfirmation
	result  api.QuotaRedeemResult
	failure *fleetclient.Failure
}

type quotaHandoffMsg struct {
	generation uint64
	err        error
}

func (m *model) quotaProfile(key string) *api.QuotaProfileView {
	for i := range m.usage {
		if m.usage[i].Key == key {
			return &m.usage[i]
		}
	}
	return nil
}

func (m *model) openQuotaDetails() tea.Cmd {
	m.fold = fold{kind: foldQuota}
	m.quotaDetails = quotaDetails{key: m.selectedUsageKey(), generation: m.quotaDetails.generation + 1}
	m.usageLane.trailing = true
	m.reconcileQuotaProfile()
	return nil
}

func (m *model) leaveQuotaDetails() {
	m.quotaDetails = quotaDetails{generation: m.quotaDetails.generation + 1}
	m.fold = fold{}
}

func (m *model) openUsageTab(tab string) tea.Cmd {
	switch {
	case tab == "history" && m.fold.kind == foldQuota && m.quotaDetails.confirmation == nil && m.quotaDetails.pending == nil:
		m.leaveQuotaDetails()
		return m.openUsageHistory()
	case tab == "now" && m.fold.kind == foldUsageHistory && m.fold.usageHistory.picking == nil && m.fold.usageHistory.priceScreen == "":
		if cancel := m.fold.usageHistory.cancel; cancel != nil {
			cancel()
		}
		return m.openQuotaDetails()
	}
	return nil
}

func usageTabs(active string) line {
	out := line{{text: "usage   ", bold: true}}
	for _, name := range []string{"now", "history"} {
		label := line{{text: name, bold: name == active, role: goldRole}}
		if name != active {
			label[0].role = quietRole
			label.mark(pointerTarget{kind: pointerUsageTab, value: name})
		}
		out = append(out, label...)
		out = append(out, span{text: "   "})
	}
	return out
}

func (m *model) reconcileQuotaProfile() {
	d := &m.quotaDetails
	if m.usage == nil || m.fold.kind != foldQuota || d.pending != nil || m.quotaProfile(d.key) != nil {
		return
	}
	key := ""
	if len(m.usage) != 0 {
		key = m.usage[0].Key
	}
	if key != d.key {
		*d = quotaDetails{key: key, generation: d.generation + 1}
	}
}

func (m *model) moveQuotaProfile(delta int) tea.Cmd {
	d := &m.quotaDetails
	if len(m.usage) == 0 {
		return nil
	}
	at := slices.IndexFunc(m.usage, func(profile api.QuotaProfileView) bool { return profile.Key == d.key })
	next := m.usage[max(0, min(len(m.usage)-1, at+delta))].Key
	if next != d.key {
		*d = quotaDetails{key: next, generation: d.generation + 1}
	}
	return nil
}

func (m *model) prepareQuotaDetails() tea.Cmd {
	d := &m.quotaDetails
	if m.fold.kind != foldQuota || !m.observing() || d.pending != nil || d.confirmation != nil || d.checking || m.now.Before(d.next) {
		return nil
	}
	profile := m.quotaProfile(d.key)
	if profile == nil || profile.Provider != "Codex" || profile.State == api.QuotaAccountConflict {
		return nil
	}
	d.checking, d.next = true, m.now.Add(time.Minute)
	ctx, client, key, generation := m.ctx, m.client, d.key, d.generation
	return func() tea.Msg {
		value, failure := client.PrepareQuotaReset(ctx, key)
		return quotaPrepareMsg{generation, value, failure}
	}
}

func (m *model) acceptQuotaPreparation(message quotaPrepareMsg) {
	d := &m.quotaDetails
	if m.fold.kind != foldQuota || d.generation != message.generation {
		return
	}
	d.checking = false
	d.preparation = message.value
	d.unavailable = message.failure != nil
	if route := message.value.Route; route != nil && len(route.Grants) != 0 {
		if d.grant == nil || !slices.ContainsFunc(route.Grants, func(grant api.QuotaGrant) bool { return grant.Equal(*d.grant) }) {
			d.grant = &route.Grants[0]
		}
		for _, grant := range route.Grants {
			if expires := grant.ExpiresAt; expires != nil && expires.After(m.now) && expires.Before(d.next) {
				d.next = *expires
			}
		}
	} else {
		d.grant = nil
	}
	if message.failure == nil {
		m.usageLane.trailing = true
	}
}

func sameQuotaAccountLabels(a, b api.QuotaProfileView) bool {
	return a.AccountLabel == b.AccountLabel && a.WorkspaceLabel == b.WorkspaceLabel && a.Plan == b.Plan
}

func (m *model) selectableQuotaGrants() []api.QuotaGrant {
	d := &m.quotaDetails
	route, review := d.preparation.Route, d.preparation.View
	view := m.quotaProfile(d.key)
	if route == nil || d.checking || d.unavailable || view == nil || view.State != api.QuotaReady || review.State != api.QuotaReady ||
		view.BankedCount == nil || *view.BankedCount != route.Count || !route.Order.Detail ||
		m.now.Before(route.Order.At) || m.now.Sub(route.Order.At) >= usageStaleAfter ||
		!sameQuotaAccountLabels(*view, review) {
		return nil
	}
	fleetID, revision := m.client.QuotaConfigRevision()
	if fleetID != m.usageFleet || revision != m.usageRevision {
		return nil
	}
	at := m.peerIndex(route.Machine)
	if at < 0 || accessRejected(m.peers[at].Error) {
		return nil
	}
	var grants []api.QuotaGrant
	for _, grant := range route.Grants {
		if grant.ExpiresAt == nil || grant.ExpiresAt.After(m.now) {
			grants = append(grants, grant)
		}
	}
	return grants
}

func (m *model) activateQuotaDetail() tea.Cmd {
	d := &m.quotaDetails
	if profile := m.quotaProfile(d.key); profile != nil && profile.Provider == "Claude" {
		generation, ctx := d.generation, m.ctx
		d.handoff = "opening claude usage settings…"
		return func() tea.Msg {
			return quotaHandoffMsg{generation, openDesktopURL(ctx, claudeUsageSettings)}
		}
	}
	if d.grant == nil || !slices.ContainsFunc(m.selectableQuotaGrants(), d.grant.Equal) {
		return nil
	}
	route, view := d.preparation.Route, d.preparation.View
	count := route.Count
	d.confirmation = &quotaConfirmation{
		id: quotaReceiptKey{m.usageFleet, d.key}, profile: m.quotaName(view), machine: route.Machine,
		account: quotaAccount(view.AccountLabel, view.WorkspaceLabel, view.Plan),
		input:   api.QuotaRedeem{AccountScope: route.AccountScope, Seat: route.Seat, Count: &count, Order: route.Order, Grant: *d.grant, RequestID: newUUID()},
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
	d.confirmation, d.offset = nil, 0
	if !confirmation.useFocused {
		return nil
	}
	route := d.preparation.Route
	if confirmation.id != (quotaReceiptKey{m.usageFleet, d.key}) || route == nil || route.Order.Compare(confirmation.input.Order) != 0 ||
		route.Machine != confirmation.machine || route.AccountScope != confirmation.input.AccountScope || route.Seat != confirmation.input.Seat ||
		route.Count != *confirmation.input.Count ||
		!slices.ContainsFunc(m.selectableQuotaGrants(), confirmation.input.Grant.Equal) {
		d.next = time.Time{}
		d.preparation, d.grant = api.QuotaPreparation{}, nil
		return nil
	}
	d.pending = &confirmation
	d.preparation, d.grant = api.QuotaPreparation{}, nil
	ctx, client := m.ctx, m.client
	return func() tea.Msg {
		result, failure := client.RedeemQuota(ctx, confirmation.machine, confirmation.id.profile, confirmation.input)
		return quotaRedeemMsg{confirmation, result, failure}
	}
}

func (m *model) acceptQuotaRedemption(message quotaRedeemMsg) {
	confirmation := message.confirm
	if m.quotaReceipts == nil {
		m.quotaReceipts = make(map[quotaReceiptKey]quotaReceipt)
	}
	text := "reset outcome unknown"
	if failure := message.failure; failure != nil {
		if failure.Dispatch == "not_sent" {
			text = "nothing was sent · review fresh details"
		}
	} else {
		switch message.result.Outcome {
		case "reset", "alreadyRedeemed":
			text = "reset confirmed"
		case "noCredit":
			text = "no banked reset available"
		case "nothingToReset":
			text = "no allowance eligible for reset"
		}
	}
	m.quotaReceipts[confirmation.id] = quotaReceipt{account: confirmation.account, message: text}
	m.quotaDetails.pending = nil
	m.quotaDetails.next = time.Time{}
	m.usageLane.trailing = true
	m.invalidateAccess(confirmation.machine, message.failure)
}

func (m *model) quotaDetailKeys() []key {
	d := &m.quotaDetails
	if d.pending != nil {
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
		{keys: []string{"h"}, show: "h", label: "history", rank: 1, act: func(m *model) tea.Cmd { return m.openUsageTab("history") }},
		{keys: []string{"esc", "U"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd { m.leaveQuotaDetails(); return nil }},
		{keys: []string{"left"}, show: "←→", label: "profile", keep: true, act: func(m *model) tea.Cmd { return m.moveQuotaProfile(-1) }},
		{keys: []string{"right"}, act: func(m *model) tea.Cmd { return m.moveQuotaProfile(1) }},
		{keys: []string{"up"}, show: "↑↓", label: "scroll", rank: 2, act: func(m *model) tea.Cmd { m.scrollQuotaDetails(-1); return nil }},
		{keys: []string{"down"}, act: func(m *model) tea.Cmd { m.scrollQuotaDetails(1); return nil }},
		{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh", rank: 3, act: (*model).refreshManually},
	}
	keys = append(keys, key{keys: []string{"h"}, show: "h", label: "usage history", rank: 1, act: (*model).openUsageHistory})
	grants := m.selectableQuotaGrants()
	if len(grants) > 0 {
		selected := slices.IndexFunc(grants, func(grant api.QuotaGrant) bool { return d.grant != nil && grant.Equal(*d.grant) })
		if selected >= 0 {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "review reset", keep: true, act: (*model).activateQuotaDetail})
		}
		if len(grants) > 1 || selected < 0 {
			keys = append(keys, key{keys: []string{"tab"}, show: "tab", label: "next reset", rank: 4, act: func(m *model) tea.Cmd {
				d.grant = &grants[(selected+1)%len(grants)]
				d.offset = 0
				return nil
			}})
		}
	} else if profile := m.quotaProfile(d.key); profile != nil && profile.Provider == "Claude" {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "open claude usage settings", keep: true, act: (*model).activateQuotaDetail})
	}
	return keys
}
