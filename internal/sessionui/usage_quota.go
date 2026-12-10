package sessionui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/claudeusage"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
	"github.com/charmbracelet/x/ansi"
)

const claudeUsageSettings = "https://claude.ai/settings/usage"

type offer interface{ offer() }
type offerNone struct{}
type offerReading struct{}
type offerReady struct {
	preparation api.QuotaPreparation
	marked      *api.QuotaGrant
}
type offerFailed struct{}

func (offerNone) offer()    {}
func (offerReading) offer() {}
func (offerReady) offer()   {}
func (offerFailed) offer()  {}

type quotaDetails struct {
	key        string
	generation uint64
	next       time.Time // the earliest the offer is read again
	offer      offer
	pending    *quotaRedemption
}

// at is fresh details for the account key; a reply for the old ones is dropped.
func (d quotaDetails) at(key string) quotaDetails {
	return quotaDetails{key: key, generation: d.generation + 1, offer: offerNone{}}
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

func (m *model) reconcileQuotaDetails() {
	d := &m.quotaDetails
	if m.usage == nil || m.fold.kind != foldUsage || d.pending != nil {
		return
	}
	if m.quotaProfile(d.key) == nil {
		key := ""
		if len(m.usage) != 0 {
			key = m.usage[0].Key
		}
		if key != d.key {
			*d = d.at(key)
		}
		return
	}
	// The mark falls to the first selectable reset before the page is painted,
	// so enter acts only on the reset shown marked. A question freezes it.
	ready, ok := d.offer.(offerReady)
	if !ok || m.bar != nil {
		return
	}
	if grants, _ := m.quotaGrants(); len(grants) > 0 && !slices.ContainsFunc(grants, ready.marked.Equal) {
		ready.marked = &grants[0]
		d.offer = ready
	}
}

func (m *model) prepareQuotaDetails() tea.Cmd {
	d := &m.quotaDetails
	_, reading := d.offer.(offerReading)
	if m.fold.kind != foldUsage || m.fold.usage.spend || !m.observing() || d.pending != nil || m.bar != nil || reading || m.now.Before(d.next) {
		return nil
	}
	profile := m.quotaProfile(d.key)
	if profile == nil || profile.Provider != "Codex" || profile.State != api.QuotaReady || profile.BankedCount == nil || *profile.BankedCount == 0 {
		return nil
	}
	// An offer already held stays shown and spendable while it is read again.
	if _, held := d.offer.(offerReady); !held {
		d.offer = offerReading{}
	}
	d.next = m.now.Add(time.Minute)
	ctx, client, key, generation := m.ctx, m.client, d.key, d.generation
	return func() tea.Msg {
		value, failure := client.PrepareQuotaReset(ctx, key)
		return quotaPrepareMsg{generation, value, failure}
	}
}

func (m *model) acceptQuotaPreparation(message quotaPrepareMsg) {
	d := &m.quotaDetails
	// A question keeps the offer it asked about.
	if m.fold.kind != foldUsage || d.generation != message.generation || d.pending != nil || m.bar != nil {
		return
	}
	if message.failure != nil {
		d.offer = offerFailed{}
		return
	}
	held, _ := d.offer.(offerReady)
	ready := offerReady{preparation: message.value}
	route := message.value.Route
	if route != nil && len(route.Grants) != 0 {
		ready.marked = &route.Grants[0]
		if at := slices.IndexFunc(route.Grants, func(grant api.QuotaGrant) bool { return held.marked != nil && grant.Equal(*held.marked) }); at >= 0 {
			ready.marked = &route.Grants[at]
		}
		for _, grant := range route.Grants {
			if expires := grant.ExpiresAt; expires != nil && expires.After(m.now) && expires.Before(d.next) {
				d.next = *expires
			}
		}
	}
	d.offer = ready
	// Every usage read already asks the host to prepare each codex account; one
	// more reconciles the page only with an account the prepare saw differently.
	if view, prepared := m.quotaProfile(d.key), message.value.View; view == nil || view.State != prepared.State || !sameQuotaAccountLabels(*view, prepared) ||
		route != nil && (view.BankedCount == nil || *view.BankedCount != route.Count) {
		m.usageLane.trailing = true
	}
}

func sameQuotaAccountLabels(a, b api.QuotaProfileView) bool {
	return a.AccountLabel == b.AccountLabel && a.WorkspaceLabel == b.WorkspaceLabel && a.Plan == b.Plan
}

func (m *model) quotaGrants() ([]api.QuotaGrant, string) {
	d := &m.quotaDetails
	ready, ok := d.offer.(offerReady)
	if !ok {
		return nil, ""
	}
	route, prepared := ready.preparation.Route, ready.preparation.View
	view := m.quotaProfile(d.key)
	if route == nil || view == nil || view.State != api.QuotaReady || prepared.State != api.QuotaReady ||
		view.BankedCount == nil || *view.BankedCount != route.Count || !route.Order.Detail ||
		m.now.Before(route.Order.At) || m.now.Sub(route.Order.At) >= usageStaleAfter ||
		!sameQuotaAccountLabels(*view, prepared) || view.ExpiryAt.After(prepared.ExpiryAt) && view.ExpiryAt.After(route.Order.At) {
		return nil, ""
	}
	fleetID, revision := m.client.QuotaConfigRevision()
	if fleetID != m.usageFleet || revision != m.usageRevision || fleetID != ready.preparation.FleetID || revision != ready.preparation.ConfigRevision {
		return nil, ""
	}
	at := m.peerIndex(route.Machine)
	if at < 0 {
		return nil, route.Machine + " is unavailable · wait for it to answer"
	}
	if host := m.peers[at]; accessRejected(host.Error) || host.Error != nil && host.Error.Code == "unavailable" {
		return nil, cmp.Or(host.Label, route.Machine) + " is unavailable · wait for it to answer"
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
	ready, _ := d.offer.(offerReady)
	grants, _ := m.quotaGrants()
	if ready.marked == nil || !slices.ContainsFunc(grants, ready.marked.Equal) {
		return nil
	}
	route, view := ready.preparation.Route, ready.preparation.View
	key, machine := d.key, route.Machine
	profile := identity.Configured(view.Provider, view.Label).Words()
	count := route.Count
	input := api.QuotaRedeem{AccountScope: route.AccountScope, Seat: route.Seat, Count: &count, Order: route.Order, Grant: *ready.marked, RequestID: newUUID()}
	account := quotaAccount(view.AccountLabel, view.WorkspaceLabel, view.Plan)
	expiry := "no expiry"
	if input.Grant.ExpiresAt != nil {
		at := input.Grant.ExpiresAt.Local()
		layout := "Jan 2 15:04"
		if at.Year() != m.now.Local().Year() {
			layout = "Jan 2 2006 15:04"
		}
		expiry = "expires " + strings.ToLower(at.Format(layout))
	}
	banked := fmt.Sprintf("%d banked", count)
	evidence := []string{
		strings.Join([]string{account, cmp.Or(input.Grant.Title, "banked reset"), cmp.Or(input.Grant.Description, "coverage unavailable"), expiry, banked}, " · "),
		account + " · " + expiry + " · " + banked,
		account + " · " + expiry,
		account,
	}
	m.ask(&question{verb: "use",
		check: func(m *model) barFacts {
			grants, why := m.quotaGrants()
			facts := barFacts{subject: "a banked reset for " + profile, evidence: evidence, why: why}
			current, _ := d.offer.(offerReady)
			shown := current.preparation.Route
			if d.key != key || shown != route || route.Machine != machine || route.AccountScope != input.AccountScope ||
				route.Seat != input.Seat || route.Count != count || route.Order.Compare(input.Order) != 0 ||
				why == "" && !slices.ContainsFunc(grants, input.Grant.Equal) ||
				input.Grant.ExpiresAt != nil && !input.Grant.ExpiresAt.After(m.now) {
				facts.ended = statusFailure{"reset offer for " + profile + " changed · review it again"}
			}
			return facts
		},
		perform: func(m *model) tea.Cmd {
			redeem := &quotaRedemption{profile: profile, machine: machine, operation: m.status.beginWork("using a reset for " + profile + "…")}
			d.pending, d.offer = redeem, offerNone{}
			ctx, client := m.ctx, m.client
			return func() tea.Msg {
				result, failure := client.RedeemQuota(ctx, machine, key, input)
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

func (m *model) quotaKeyTable() []key {
	d := &m.quotaDetails
	var keys []key
	if grants, _ := m.quotaGrants(); len(grants) > 0 {
		ready := d.offer.(offerReady)
		marked := slices.IndexFunc(grants, ready.marked.Equal)
		if marked >= 0 {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "use a banked reset…", rank: 1, act: func(m *model) tea.Cmd {
				m.fold.usage.scrolled = [2]int{}
				return m.activateQuotaDetail()
			}})
		}
		if len(grants) > 1 {
			keys = append(keys, key{keys: []string{"tab"}, keepsResult: true, show: "tab", label: "next banked reset", rank: 2, act: func(m *model) tea.Cmd {
				ready.marked = &grants[(marked+1)%len(grants)]
				d.offer, m.fold.usage.scrolled = ready, [2]int{}
				return nil
			}})
		}
	} else if profile := m.quotaProfile(d.key); profile != nil && profile.Provider == "Claude" {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "open claude usage settings", rank: 1, act: (*model).activateQuotaDetail})
	}
	return keys
}

// quotaBlocks draws only selectable resets, so enter acts on what is shown.
func (m *model) quotaBlocks(width int) []usageBlock {
	if m.usage == nil {
		return nil
	}
	o := m.quotaDetails.offer
	if ready, ok := o.(offerReady); ok {
		o = offerFailed{}
		if grants, _ := m.quotaGrants(); len(grants) > 0 {
			route := *ready.preparation.Route
			route.Grants = grants
			ready.preparation.Route = &route
			o = ready
		}
	}
	return quotaLines(m.usageRows(), m.quotaDetails.key, o, width, m.ground.raise == nil, m.now)
}

// quotaLines paints the quota view: the legend, then a block per account,
// fleet order. The cursor's block adds what enter would act on.
func quotaLines(rows []usageRow, cursor string, o offer, width int, plain bool, now time.Time) []usageBlock {
	if len(rows) == 0 {
		return []usageBlock{{lines: []line{{{text: "no quota profiles", role: mutedRole, italic: true}}}}}
	}
	g := newQuotaGrid(rows, width)
	heavy := "━"
	if plain {
		heavy = "═"
	}
	lead := span{text: strings.Repeat(" ", g.indent+g.label)}
	left := line{lead, {text: heavy}, {text: " quota left", role: quietRole}}
	stem := line{{text: "┴"}, {text: " time left", role: quietRole}}
	legend := []line{left, append(line{lead}, stem...)}
	if width >= 40 {
		legend = []line{append(append(left, span{text: " "}), stem...)}
	}
	if g.wide {
		gap := g.indent + g.label + g.gauge + 8 - legend[0].width()
		legend[0] = append(legend[0], span{text: strings.Repeat(" ", max(1, gap)) + "refills  at", role: quietRole})
	}
	blocks := []usageBlock{{lines: legend}}
	for _, row := range rows {
		selected, view := row.profile.Key == cursor, row.profile
		var age time.Duration
		for _, w := range row.windows {
			age = max(age, w.age)
		}
		lines := g.name(row, selected, age, now)
		if row.state == "" {
			own := slices.IndexFunc(row.windows, func(w pageWindow) bool { return w.meter != "" })
			if own < 0 {
				own = len(row.windows)
			}
			if len(row.windows) == 0 {
				lines = append(lines, line{{text: strings.Repeat(" ", g.indent+g.label)}, {text: "—", role: quietRole}})
			}
			for _, w := range row.windows[:own] {
				lines = append(lines, g.row(w, plain, now)...)
			}
			if view.Provider == "Codex" {
				lines = appendUsagePacked(lines, bankedParts(view, age, now), width, g.pad)
				if selected && view.BankedCount != nil && *view.BankedCount > 0 {
					lines = append(lines, g.resets(o, now)...)
				}
			}
			meter := ""
			for _, w := range row.windows[own:] {
				if w.meter != meter {
					meter = w.meter
					heading := g.pad
					if !g.wide {
						heading += " "
					}
					lines = append(lines, line{{text: ansi.Truncate(heading+displaytext.SingleLine(meter), width, "…"), role: quietRole}})
				}
				lines = append(lines, g.row(w, plain, now)...)
			}
		}
		if selected && view.Provider == "Claude" {
			host, path, _ := strings.Cut(strings.TrimPrefix(claudeUsageSettings, "https://"), "/")
			if g.indent+2+len(claudeUsageSettings) <= width {
				lines = append(lines, line{{text: g.pad}, {text: "›", role: goldRole}, {text: " " + claudeUsageSettings}})
			} else {
				lines = append(lines, line{{text: g.pad}, {text: "›", role: goldRole}, {text: " https://" + host + "/"}}, line{{text: g.pad + "  " + path}})
			}
		}
		blocks = append(blocks, usageBlock{lines: lines, cursor: selected})
	}
	return blocks
}

// quotaGrid is the quota view's columns at one width. Every row of the page
// shares them, so every gauge starts in one column.
type quotaGrid struct {
	width, indent, label, gauge int
	pad                         string
	wide                        bool
}

func newQuotaGrid(rows []usageRow, width int) quotaGrid {
	g := quotaGrid{width: width, indent: 2, label: 6, gauge: 24, wide: width >= 62}
	inner := 2 // a named meter's rows indent inside the wide label cell
	switch {
	case g.wide:
	case width >= 40:
		g.label, g.gauge, inner = 3, min(24, width-17), 0
	default:
		g.indent, g.label, g.gauge, inner = 0, 3, min(24, width-15), 0
	}
	// A longer label widens the cell on every row and the gauge gives up the
	// difference, so the gauges keep one column.
	need := 0
	for _, row := range rows {
		for _, w := range row.windows {
			if w.length == 0 {
				continue
			}
			n := len(quotaDuration(int(w.length/time.Minute))) + 1
			if w.meter != "" {
				n += inner
			}
			need = max(need, n)
		}
	}
	if need > g.label {
		g.gauge -= need - g.label
		g.label = need
	}
	g.gauge = max(1, g.gauge)
	g.pad = strings.Repeat(" ", g.indent)
	return g
}

// name is the account's name line: its name, `used up`, as much identity as
// fits and its age at the right edge of min(width, 78). A part that does not
// fit after the name starts the next line, so the name is cut only when it
// alone is wider than the line; the cursor's block puts the identity the line
// cannot hold on lines of its own.
func (g quotaGrid) name(row usageRow, selected bool, age time.Duration, now time.Time) []line {
	right := min(g.width, 78)
	lines := []line{{{text: ansi.Truncate(row.name, right, "…"), bold: true}}}
	follow := func(part span) {
		if last := &lines[len(lines)-1]; last.width()+2+ansi.StringWidth(part.text) <= right {
			*last = append(*last, span{text: "  "}, part)
		} else {
			lines = append(lines, line{{text: g.pad}, part})
		}
	}
	if row.state != "" {
		follow(span{text: row.state, role: mutedRole, italic: true})
		return lines
	}
	var latest time.Duration
	for _, w := range row.windows {
		if at, ok := w.refill.(refillAt); ok && w.meter == "" && w.left == (balanceShare{0}) && at.until > latest {
			latest = at.until
		}
	}
	switch {
	case latest > 0 && g.wide:
		follow(span{text: "used up until " + refillClock(now.Add(latest), now)})
	case latest > 0:
		follow(span{text: "used up"})
	}
	name := lines[len(lines)-1]
	var stamp span
	switch {
	case len(row.windows) == 0:
	case age >= usageStaleAfter:
		stamp = span{text: claudeusage.StaleAge(age) + " old", role: mutedRole, italic: true}
	case g.wide:
		stamp = span{text: quotaAge(age), role: quietRole}
	}
	room := right - name.width()
	inline := stamp.text != "" && name.width()+2+ansi.StringWidth(stamp.text) <= right
	if inline {
		room -= 2 + ansi.StringWidth(stamp.text)
	}
	var parts []string
	for _, part := range []string{row.profile.Plan, row.profile.AccountLabel, row.profile.WorkspaceLabel} {
		if part = displaytext.SingleLine(part); part != "" && !slices.Contains(parts, part) {
			parts = append(parts, part)
		}
	}
	kept := 0
	for kept < len(parts) {
		cells := 2 + ansi.StringWidth(strings.Join(parts[:kept+1], " · "))
		if kept+1 < len(parts) && !selected {
			cells += 2
		}
		if cells > room {
			break
		}
		kept++
	}
	if kept > 0 {
		identity := "  " + strings.Join(parts[:kept], " · ")
		if kept < len(parts) && !selected {
			identity += " …"
		}
		name = append(name, span{text: identity, role: quietRole})
	}
	lines[len(lines)-1] = name
	switch {
	case inline:
		lines[len(lines)-1] = append(name, span{text: strings.Repeat(" ", right-name.width()-ansi.StringWidth(stamp.text))}, stamp)
	case stamp.text != "":
		lines = append(lines, line{{text: strings.Repeat(" ", max(0, right-ansi.StringWidth(stamp.text)))}, stamp})
	}
	if selected && kept < len(parts) {
		var rest [][]span
		for _, part := range parts[kept:] {
			rest = append(rest, usageWords(part, quietRole))
		}
		lines = appendUsagePacked(lines, rest, g.width, g.pad)
	}
	return lines
}

// row is one window: label, gauge, percent and refill, then its usable note,
// which takes a line of its own where it does not fit after the row.
func (g quotaGrid) row(w pageWindow, plain bool, now time.Time) []line {
	label := ""
	if w.length > 0 {
		label = quotaDuration(int(w.length / time.Minute))
		if w.meter != "" && g.wide {
			label = "  " + label
		}
	}
	quiet := w.age >= usageStaleAfter
	var until time.Duration
	if at, ok := w.refill.(refillAt); ok {
		until, quiet = max(0, at.until), quiet || at.until <= 0
	}
	ink := inkRole
	if quiet {
		ink = quietRole
	}
	left, percent, percentRole := -1, "—", quietRole
	switch b := w.left.(type) {
	case balanceShare:
		left, percent, percentRole = b.percent, strconv.Itoa(b.percent)+"%", ink
	case balanceAmount:
		percent, percentRole = usageSignificant(b.value), ink
	case balanceDisabled:
		percent = "disabled"
	}
	track, _, _ := gaugeCells(left, w.usable, until, w.length, g.gauge, plain, ink)
	// `disabled` overhangs its blank track.
	track = track[:max(0, len(track)-max(0, ansi.StringWidth(percent)-5))]
	row := append(line{{text: g.pad + cell(label, g.label), role: quietRole}}, track...)
	row = append(row, span{text: fmt.Sprintf("%5s", percent), role: percentRole})

	countdown, clock, countdownRole := "", "", quietRole
	switch r := w.refill.(type) {
	case refillAt:
		countdown = displaytext.Countdown(r.until, now)
		switch {
		case r.until > 0:
			clock = refillClock(now.Add(r.until), now)
			if left == 0 && !quiet {
				countdownRole = inkRole
			}
		case !g.wide:
			countdown = "passed"
		}
	case refillUnknown:
		countdown = "—"
	}
	if w.left == (balanceDisabled{}) {
		countdown, clock = "", ""
	}
	cells := 6
	if g.wide {
		cells = 7
	}
	if ansi.StringWidth(countdown) > cells {
		countdown, _, _ = strings.Cut(countdown, " ")
	}
	if g.wide {
		row = append(row, span{text: "   "}, span{text: cell(countdown, 7), role: countdownRole}, span{text: "  "}, span{text: cell(clock, 9), role: quietRole})
	} else {
		row = append(row, span{text: " "}, span{text: cell(countdown, 6), role: countdownRole})
	}
	if w.usable < 0 {
		return []line{row}
	}
	usable := strconv.Itoa(w.usable) + "%"
	if g.wide && row.width()+2+len(usable)+len(" usable") <= g.width {
		return []line{append(row, span{text: "  " + usable}, span{text: " usable", role: quietRole})}
	}
	return []line{row, {{text: strings.Repeat(" ", g.indent+g.label+g.gauge) + fmt.Sprintf("%5s", usable)}, {text: " usable", role: quietRole}}}
}

func (g quotaGrid) resets(o offer, now time.Time) []line {
	hanging := func(mark span, parts [][]span) []line {
		lines := appendUsagePacked(nil, parts, g.width, g.pad+"  ")
		lines[0] = append(line{{text: g.pad}, mark, {text: " "}}, lines[0][1:]...)
		return lines
	}
	switch o := o.(type) {
	case offerReading:
		return hanging(span{text: "›", role: quietRole}, [][]span{usageWords("reading reset details…", quietRole)})
	case offerReady:
		var lines []line
		for _, grant := range o.preparation.Route.Grants {
			marked := grant.Equal(*o.marked)
			mark, style := span{text: " "}, quietRole
			if marked {
				mark, style = span{text: "›", role: goldRole}, inkRole
			}
			parts := [][]span{usageWords(cmp.Or(grant.Title, "banked reset"), style)}
			if marked {
				parts = append(parts, usageWords(cmp.Or(grant.Description, "coverage unavailable"), style))
			}
			expiry := usageWords("no expiry", style)
			if grant.ExpiresAt != nil {
				expiry = []span{{text: "expires", role: style}, {text: usageDate(*grant.ExpiresAt, now.Local(), true), role: style}}
			}
			lines = append(lines, hanging(mark, append(parts, expiry))...)
		}
		return lines
	case offerFailed:
		return appendUsagePacked(nil, [][]span{usageWords("reset details unavailable", quietRole)}, g.width, g.pad)
	}
	return nil
}

// bankedParts is a codex account's banked line, in parts: none at a count of
// 0. Its age shows only where its reading is staler than the account's.
func bankedParts(view api.QuotaProfileView, account time.Duration, now time.Time) [][]span {
	if view.BankedCount == nil {
		return [][]span{usageWords("banked resets unknown", quietRole)}
	}
	count := *view.BankedCount
	if count == 0 {
		return nil
	}
	noun := "resets"
	if count == 1 {
		noun = "reset"
	}
	parts := [][]span{{{text: strconv.Itoa(count)}, {text: "banked", role: quietRole}, {text: noun, role: quietRole}}}
	age := now.Sub(view.CountAt)
	switch {
	case !view.ExpiryKnown || view.NextExpiry != nil && !view.NextExpiry.After(now):
		parts = append(parts, usageWords("expiry not read yet", quietRole))
	case view.NextExpiry == nil:
		parts, age = append(parts, usageWords("no expiry", quietRole)), max(age, now.Sub(view.ExpiryAt))
	default:
		parts = append(parts, []span{{text: "next", role: quietRole}, {text: "expires", role: quietRole}, {text: usageDate(*view.NextExpiry, now.Local(), false), role: quietRole}})
		age = max(age, now.Sub(view.ExpiryAt))
	}
	if stale := claudeusage.StaleAge(age); stale != "" && age > account && stale != claudeusage.StaleAge(account) {
		parts = append(parts, []span{{text: stale, role: mutedRole, italic: true}, {text: "old", role: mutedRole, italic: true}})
	}
	return parts
}

func refillClock(instant, now time.Time) string {
	instant, now = instant.Local(), now.Local()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	switch {
	case instant.Before(today.AddDate(0, 0, 1)):
		return instant.Format("15:04")
	case instant.Before(today.AddDate(0, 0, 7)):
		return strings.ToLower(instant.Format("Mon 15:04"))
	default:
		return strings.ToLower(instant.Format("Jan 2"))
	}
}
