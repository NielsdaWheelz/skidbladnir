package sessionui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

const claudeUsageSettings = "https://claude.ai/settings/usage"

type quotaDetails struct {
	key         string
	generation  uint64
	next        time.Time
	checking    bool
	unavailable bool
	preparation api.QuotaPreparation
	grant       *api.QuotaGrant
	pending     *quotaRedemption
	offset      int
}

type quotaRedemption struct {
	profile, machine string
	operation        statusOperation
}

type quotaPrepareMsg struct {
	generation uint64
	value      api.QuotaPreparation
	failure    *fleetclient.Failure
}

type quotaRedeemMsg struct {
	redemption *quotaRedemption
	result     api.QuotaRedeemResult
	failure    *fleetclient.Failure
}

type quotaHandoffMsg struct {
	operation statusOperation
	err       error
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
	case tab == "history" && m.fold.kind == foldQuota && m.quotaDetails.pending == nil:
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
	if m.fold.kind != foldQuota || !m.observing() || d.pending != nil || m.bar != nil || d.checking || m.now.Before(d.next) {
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

func (m *model) quotaGrants() ([]api.QuotaGrant, string) {
	d := &m.quotaDetails
	route, review := d.preparation.Route, d.preparation.View
	view := m.quotaProfile(d.key)
	if route == nil || d.checking || d.unavailable || view == nil || view.State != api.QuotaReady || review.State != api.QuotaReady ||
		view.BankedCount == nil || *view.BankedCount != route.Count || !route.Order.Detail ||
		m.now.Before(route.Order.At) || m.now.Sub(route.Order.At) >= usageStaleAfter ||
		!sameQuotaAccountLabels(*view, review) || view.ExpiryAt.After(review.ExpiryAt) && view.ExpiryAt.After(route.Order.At) {
		return nil, ""
	}
	fleetID, revision := m.client.QuotaConfigRevision()
	if fleetID != d.preparation.FleetID || revision != d.preparation.ConfigRevision || fleetID != m.usageFleet || revision != m.usageRevision {
		return nil, ""
	}
	at := m.peerIndex(route.Machine)
	if at < 0 {
		return nil, route.Machine + " is unavailable · wait for it to answer"
	}
	if host := m.peers[at]; !host.OK || accessRejected(host.Error) {
		return nil, host.Label + " is unavailable · wait for it to answer"
	}
	var grants []api.QuotaGrant
	for _, grant := range route.Grants {
		if grant.ExpiresAt == nil || grant.ExpiresAt.After(m.now) {
			grants = append(grants, grant)
		}
	}
	return grants, ""
}

func (m *model) activateQuotaDetail() tea.Cmd {
	d := &m.quotaDetails
	if profile := m.quotaProfile(d.key); profile != nil && profile.Provider == "Claude" {
		operation, ctx := m.status.begin(), m.ctx
		return func() tea.Msg {
			return quotaHandoffMsg{operation, openDesktopURL(ctx, claudeUsageSettings)}
		}
	}
	grants, _ := m.quotaGrants()
	if d.grant == nil || !slices.ContainsFunc(grants, d.grant.Equal) {
		return nil
	}
	route, view := d.preparation.Route, d.preparation.View
	key, profile := d.key, m.quotaName(view)
	count := route.Count
	input := api.QuotaRedeem{AccountScope: route.AccountScope, Seat: route.Seat, Count: &count, Order: route.Order, Grant: *d.grant, RequestID: newUUID()}

	account := quotaAccount(view.AccountLabel, view.WorkspaceLabel, view.Plan)
	expiry := quotaGrantExpiry(input.Grant, func(at time.Time) string {
		layout := "Jan 2 15:04"
		if at.Local().Year() != m.now.Local().Year() {
			layout = "Jan 2 2006 15:04"
		}
		return strings.ToLower(at.Local().Format(layout))
	})
	banked := fmt.Sprintf("%d banked", count)
	evidence := []string{
		strings.Join([]string{account, quotaGrantTitle(input.Grant), cmp.Or(input.Grant.Description, "coverage unavailable"), expiry, banked}, " · "),
		account + " · " + expiry + " · " + banked,
		account + " · " + expiry,
		account,
	}
	m.ask(&question{verb: "use",
		check: func(m *model) barFacts {
			grants, why := m.quotaGrants()
			facts := barFacts{subject: "a banked reset for " + profile, evidence: evidence, why: why}
			// Preparation is suspended while asking. Replacing the route retires its offer.
			if m.fold.kind != foldQuota || d.key != key || d.preparation.Route != route || why == "" && !slices.ContainsFunc(grants, input.Grant.Equal) ||
				input.Grant.ExpiresAt != nil && !input.Grant.ExpiresAt.After(m.now) ||
				m.quotaName(*m.quotaProfile(key)) != profile {
				facts.ended = statusFailure{"reset offer for " + profile + " changed · review it again"}
			}
			return facts
		},
		perform: func(m *model) tea.Cmd {
			redeem := &quotaRedemption{profile: profile, machine: route.Machine, operation: m.status.beginWork("using a reset for " + profile + "…")}
			d.pending = redeem
			d.preparation, d.grant = api.QuotaPreparation{}, nil
			ctx, client := m.ctx, m.client
			return func() tea.Msg {
				result, failure := client.RedeemQuota(ctx, redeem.machine, key, input)
				return quotaRedeemMsg{redeem, result, failure}
			}
		},
	})
	return nil
}

func (m *model) acceptQuotaRedemption(message quotaRedeemMsg) {
	r := message.redemption
	if r != m.quotaDetails.pending {
		return
	}
	var result statusResult = statusUnconfirmed{"reset outcome unknown for " + r.profile + " · check the banked count before retrying"}
	if failure := message.failure; failure != nil {
		if failure.Dispatch == "not_sent" {
			result = statusFailure{"nothing was sent for " + r.profile + " · try again"}
		}
	} else {
		switch message.result.Outcome {
		case "reset", "alreadyRedeemed":
			result = statusReceipt{"reset used for " + r.profile}
		case "noCredit":
			result = statusFailure{"no banked reset left for " + r.profile}
		case "nothingToReset":
			result = statusFailure{"nothing to reset for " + r.profile}
		}
	}
	m.status.finish(r.operation, result)
	m.quotaDetails.pending = nil
	m.quotaDetails.next = time.Time{}
	m.usageLane.trailing = true
	m.invalidateAccess(r.machine, message.failure)
}

func (m *model) quotaDetailKeys() []key {
	d := &m.quotaDetails
	if d.pending != nil {
		return nil
	}
	keys := []key{
		{keys: []string{"h"}, show: "h", label: "history", rank: 1, act: func(m *model) tea.Cmd { return m.openUsageTab("history") }},
		{keys: []string{"esc", "U"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd { m.leaveQuotaDetails(); return nil }},
		{keys: []string{"left"}, keepsResult: true, show: "←→", label: "profile", keep: true, act: func(m *model) tea.Cmd { return m.moveQuotaProfile(-1) }},
		{keys: []string{"right"}, keepsResult: true, act: func(m *model) tea.Cmd { return m.moveQuotaProfile(1) }},
		{keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "scroll", rank: 2, act: func(m *model) tea.Cmd { m.scrollQuotaDetails(-1); return nil }},
		{keys: []string{"down"}, keepsResult: true, act: func(m *model) tea.Cmd { m.scrollQuotaDetails(1); return nil }},
		{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh", rank: 3, act: (*model).refreshManually},
	}
	grants, _ := m.quotaGrants()
	if len(grants) > 0 {
		selected := slices.IndexFunc(grants, func(grant api.QuotaGrant) bool { return d.grant != nil && grant.Equal(*d.grant) })
		if selected >= 0 {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "use reset…", keep: true, act: (*model).activateQuotaDetail})
		}
		if len(grants) > 1 || selected < 0 {
			keys = append(keys, key{keys: []string{"tab"}, keepsResult: true, show: "tab", label: "next reset", rank: 4, act: func(m *model) tea.Cmd {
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
