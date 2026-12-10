package sessionui

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/claudeusage"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

const claudeUsageSettings = "https://claude.ai/settings/usage"

type usagePage struct {
	spend, showKeys bool
	offset          int
	// The body size pgup or pgdown last scrolled at. At that size the page
	// stays where they left it; at any other, and after a key that acts on the
	// cursor's block, the block is kept in view.
	scrolled [2]int
}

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

// The package review is imported here, so the question's union takes the quota prefix.
type quotaReview interface{ quotaReview() }
type reviewNone struct{}
type reviewAsking struct{ quotaConfirmation }
type reviewSending struct{ quotaConfirmation }

func (reviewNone) quotaReview()    {}
func (reviewAsking) quotaReview()  {}
func (reviewSending) quotaReview() {}

type quotaDetails struct {
	key        string
	generation uint64
	next       time.Time // the earliest the offer is read again
	offer      offer
	review     quotaReview
}

// at is fresh details for the account key; a reply for the old ones is dropped.
func (d quotaDetails) at(key string) quotaDetails {
	return quotaDetails{key: key, generation: d.generation + 1, offer: offerNone{}, review: reviewNone{}}
}

type quotaConfirmation struct {
	id               quotaReceiptKey
	machine, account string
	input            api.QuotaRedeem
	operation        statusOperation
}

type quotaReceiptKey struct{ fleet, profile string }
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

func (m *model) openUsage() tea.Cmd {
	m.fold = fold{kind: foldUsage}
	m.quotaDetails = m.quotaDetails.at(m.selectedUsageKey())
	m.usageLane.trailing = true
	m.reconcileQuotaDetails()
	return nil
}

func (m *model) closeUsage() {
	if v := m.fold.usageHistory; v != nil && v.cancel != nil {
		v.cancel()
	}
	m.quotaDetails = m.quotaDetails.at("")
	m.fold = fold{}
}

// stepUsageView shows spend or quota. Spend reads when first entered after
// shift-u; a later step keeps what it read.
func (m *model) stepUsageView(spend bool) tea.Cmd {
	if m.fold.usage.spend == spend {
		return nil
	}
	m.fold.usage = usagePage{spend: spend}
	if spend && m.fold.usageHistory == nil {
		if m.usageHistory == nil {
			m.usageHistory = &usageHistoryView{days: 30}
		}
		m.fold.usageHistory = m.usageHistory
		// A fold whose page was closed under it does not return with the page.
		m.usageHistory.price = priceClosed{}
		return m.loadUsageHistory()
	}
	return nil
}

func (m *model) reconcileQuotaDetails() {
	d := &m.quotaDetails
	if _, sending := d.review.(reviewSending); m.usage == nil || m.fold.kind != foldUsage || sending {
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
	if _, idle := d.review.(reviewNone); !ok || !idle {
		return
	}
	if grants := m.selectableQuotaGrants(); len(grants) > 0 && !slices.ContainsFunc(grants, ready.marked.Equal) {
		ready.marked = &grants[0]
		d.offer = ready
	}
}

func (m *model) moveUsageCursor(delta int) {
	capacity, width := m.usageSize()
	_, start, _, _ := m.usageView(capacity, width)
	if m.fold.usage.spend {
		rows, at := m.spendRows()
		next := rows[max(0, min(len(rows)-1, at+delta))]
		if next == rows[at] {
			return
		}
		m.fold.usageHistory.cursor = next
	} else {
		at := slices.IndexFunc(m.usage, func(profile api.QuotaProfileView) bool { return profile.Key == m.quotaDetails.key })
		next := m.usage[max(0, min(len(m.usage)-1, at+delta))].Key
		if next == m.quotaDetails.key {
			return
		}
		m.quotaDetails = m.quotaDetails.at(next)
	}
	_, _, top, _ := m.usageView(capacity, width)
	// Kept no lower than the block's top, the page shows its name line however
	// far the block grows once its offer is read.
	m.fold.usage.offset, m.fold.usage.scrolled = min(start, top), [2]int{}
}

func (m *model) scrollUsage(direction int) {
	capacity, width := m.usageSize()
	_, start, _, _ := m.usageView(capacity, width)
	m.fold.usage.offset, m.fold.usage.scrolled = start+direction*max(1, (capacity-1)/2), [2]int{capacity, width}
}

func (m *model) prepareQuotaDetails() tea.Cmd {
	d := &m.quotaDetails
	_, idle := d.review.(reviewNone)
	_, reading := d.offer.(offerReading)
	if m.fold.kind != foldUsage || m.fold.usage.spend || !m.observing() || !idle || reading || m.now.Before(d.next) {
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
	if _, idle := d.review.(reviewNone); m.fold.kind != foldUsage || d.generation != message.generation || !idle {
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

func (m *model) selectableQuotaGrants() []api.QuotaGrant {
	d := &m.quotaDetails
	ready, ok := d.offer.(offerReady)
	if !ok {
		return nil
	}
	route, prepared := ready.preparation.Route, ready.preparation.View
	view := m.quotaProfile(d.key)
	if route == nil || view == nil || view.State != api.QuotaReady || prepared.State != api.QuotaReady ||
		view.BankedCount == nil || *view.BankedCount != route.Count || !route.Order.Detail ||
		m.now.Before(route.Order.At) || m.now.Sub(route.Order.At) >= usageStaleAfter ||
		!sameQuotaAccountLabels(*view, prepared) {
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
		operation, ctx := m.status.begin(), m.ctx
		return func() tea.Msg {
			return quotaHandoffMsg{operation, openDesktopURL(ctx, claudeUsageSettings)}
		}
	}
	ready, _ := d.offer.(offerReady)
	if ready.marked == nil || !slices.ContainsFunc(m.selectableQuotaGrants(), ready.marked.Equal) {
		return nil
	}
	route, view := ready.preparation.Route, ready.preparation.View
	count := route.Count
	d.review = reviewAsking{quotaConfirmation{operation: m.status.begin(),
		id: quotaReceiptKey{m.usageFleet, d.key}, machine: route.Machine,
		account: quotaAccount(view.AccountLabel, view.WorkspaceLabel, view.Plan),
		input:   api.QuotaRedeem{AccountScope: route.AccountScope, Seat: route.Seat, Count: &count, Order: route.Order, Grant: *ready.marked, RequestID: newUUID()},
	}}
	return nil
}

func (m *model) submitQuotaConfirmation() tea.Cmd {
	d := &m.quotaDetails
	if !m.statusCanConfirm() {
		return nil
	}
	confirmation := d.review.(reviewAsking).quotaConfirmation
	d.review = reviewNone{}
	var route *api.QuotaResetRoute
	if ready, ok := d.offer.(offerReady); ok {
		route = ready.preparation.Route
	}
	if confirmation.id != (quotaReceiptKey{m.usageFleet, d.key}) || route == nil || route.Order.Compare(confirmation.input.Order) != 0 ||
		route.Machine != confirmation.machine || route.AccountScope != confirmation.input.AccountScope || route.Seat != confirmation.input.Seat ||
		route.Count != *confirmation.input.Count ||
		!slices.ContainsFunc(m.selectableQuotaGrants(), confirmation.input.Grant.Equal) {
		d.next = time.Time{}
		d.offer = offerNone{}
		m.status.finish(confirmation.operation, statusFailure{"reset offer changed"})
		return nil
	}
	d.review, d.offer = reviewSending{confirmation}, offerNone{}
	ctx, client := m.ctx, m.client
	return func() tea.Msg {
		result, failure := client.RedeemQuota(ctx, confirmation.machine, confirmation.id.profile, confirmation.input)
		return quotaRedeemMsg{confirmation, result, failure}
	}
}

func (m *model) acceptQuotaRedemption(message quotaRedeemMsg) {
	confirmation := message.confirm
	if sending, ok := m.quotaDetails.review.(reviewSending); !ok || sending.input.RequestID != confirmation.input.RequestID {
		return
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
	if message.failure != nil {
		m.status.finish(confirmation.operation, statusFailure{text + " · " + confirmation.account})
	} else {
		m.status.finish(confirmation.operation, statusReceipt{text + " · " + confirmation.account})
	}
	m.quotaDetails.review = reviewNone{}
	m.quotaDetails.next = time.Time{}
	m.usageLane.trailing = true
	m.invalidateAccess(confirmation.machine, message.failure)
}

func (m *model) usageKeys() []key {
	table := m.quotaKeyTable
	if m.fold.usage.spend {
		if _, closed := m.fold.usageHistory.price.(priceClosed); !closed {
			return m.priceKeys()
		}
		table = m.spendKeyTable
	} else {
		d := &m.quotaDetails
		switch d.review.(type) {
		case reviewSending:
			return nil
		case reviewAsking:
			return []key{
				{keys: []string{"n", "esc"}, show: "n", label: "cancel", keep: true, act: func(m *model) tea.Cmd { d.review = reviewNone{}; return nil }},
				{keys: []string{"y"}, show: "y", label: "use reset", keep: true, act: (*model).submitQuotaConfirmation},
				{keys: []string{"ctrl+r"}, act: (*model).refreshManually},
			}
		}
	}
	toggle := func(m *model) tea.Cmd { m.fold.usage.showKeys = !m.fold.usage.showKeys; return nil }
	closing := func(m *model) tea.Cmd { m.closeUsage(); return nil }
	if m.fold.usage.showKeys {
		return []key{
			{keys: []string{"esc", "?"}, show: "esc", label: "back", keep: true, act: toggle},
			{keys: []string{"left"}, keepsResult: true, act: func(m *model) tea.Cmd { return m.stepUsageView(false) }},
			{keys: []string{"right"}, keepsResult: true, act: func(m *model) tea.Cmd { return m.stepUsageView(true) }},
			{keys: []string{"U", "q"}, act: closing},
		}
	}
	return append(table(),
		key{keys: []string{"?"}, show: "?", label: "keys", keep: true, act: toggle},
		key{keys: []string{"esc", "U", "q"}, show: "esc", label: "close", keep: true, act: closing})
}

// quotaKeyTable is the quota view's acting keys in the order of their hints
// and of the ? list, which leaves out ? and esc.
func (m *model) quotaKeyTable() []key {
	d := &m.quotaDetails
	var keys []key
	if grants := m.selectableQuotaGrants(); len(grants) > 0 {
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
	keys = append(keys,
		key{keys: []string{"left"}, keepsResult: true, show: "←→", label: "step view", rank: 3, act: func(m *model) tea.Cmd { return m.stepUsageView(false) }},
		key{keys: []string{"right"}, keepsResult: true, act: func(m *model) tea.Cmd { return m.stepUsageView(true) }})
	if len(m.usage) > 1 {
		keys = append(keys,
			key{keys: []string{"up", "k"}, keepsResult: true, show: "↑↓ jk", label: "account", rank: 4, act: func(m *model) tea.Cmd { m.moveUsageCursor(-1); return nil }},
			key{keys: []string{"down", "j"}, keepsResult: true, act: func(m *model) tea.Cmd { m.moveUsageCursor(1); return nil }})
	}
	return append(keys,
		key{keys: []string{"pgup"}, keepsResult: true, show: "pgup pgdown", label: "scroll", act: func(m *model) tea.Cmd { m.scrollUsage(-1); return nil }},
		key{keys: []string{"pgdown"}, keepsResult: true, act: func(m *model) tea.Cmd { m.scrollUsage(1); return nil }},
		key{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh", rank: 5, act: (*model).refreshManually})
}

func (m *model) usageSize() (capacity, width int) {
	f := m.chrome()
	return m.fold.capacity(f.body), max(0, f.rowWidth-rowNameStart)
}

func (m *model) usageLines(capacity, width int) (lines []line, raised []bool) {
	v, spend := m.fold.usageHistory, m.fold.usage.spend
	var content []line
	var start, top, end int
	if m.fold.usage.showKeys {
		table := m.quotaKeyTable
		if spend {
			table = m.spendKeyTable
		}
		content = []line{nil}
		for _, entry := range visibleBindings(table()) {
			indent := ansi.StringWidth(entry.show) + 1
			for i, text := range wrapped(entry.label, max(1, width-indent)) {
				if i == 0 {
					content = append(content, appendHint(nil, key{show: entry.show, label: text}))
				} else {
					content = append(content, line{{text: strings.Repeat(" ", indent) + text, role: quietRole}})
				}
			}
		}
	} else {
		content, start, top, end = m.usageView(capacity, width)
	}
	asOf := ""
	if spend && width >= 68 {
		asOf = "as of " + v.asOf.Format("15:04")
	}
	lines = []line{usageTitle(spend, asOf, width)}
	from, to := usageShownRange(start, len(content), capacity-1)
	raised = make([]bool, 1, capacity)
	if from > 0 {
		lines, raised = append(lines, line{{text: fmt.Sprintf("↑ %d more", from), role: quietRole}}), append(raised, false)
	}
	for i := from; i < to; i++ {
		lines, raised = append(lines, content[i]), append(raised, i >= top && i < end)
	}
	if to < len(content) {
		lines, raised = append(lines, line{{text: fmt.Sprintf("↓ %d more", len(content)-to), role: quietRole}}), append(raised, false)
	}
	return lines, raised
}

// usageView is the shown view under its title, its blocks a blank line apart
// and a spend row under its section, the line it starts at in a fold of
// capacity lines, and the cursor's block as the lines [top, end). The quota
// view draws only the selectable resets.
func (m *model) usageView(capacity, width int) (content []line, start, top, end int) {
	var blocks []usageBlock
	if m.fold.usage.spend {
		blocks = spendLines(*m.fold.usageHistory, width)
	} else {
		o := m.quotaDetails.offer
		if ready, ok := o.(offerReady); ok {
			o = offerFailed{}
			if grants := m.selectableQuotaGrants(); len(grants) > 0 {
				route := *ready.preparation.Route
				route.Grants = grants
				ready.preparation.Route = &route
				o = ready
			}
		}
		var rows []usageRow
		if m.usage != nil {
			rows = m.usageRows()
		}
		blocks = quotaLines(rows, m.quotaDetails.key, o, width, m.ground.raise == nil, m.now)
	}
	var focus int
	for _, b := range blocks {
		if len(content) > 0 && b.row == "" {
			content = append(content, nil)
		}
		if b.cursor {
			top, focus = len(content), len(content)+b.focus
		}
		content = append(content, b.lines...)
		if b.cursor {
			end = len(content)
		}
	}
	if m.fold.usage.scrolled == [2]int{capacity, width} {
		return content, usagePageStart(m.fold.usage.offset, len(content), capacity-1, 0, 0), top, end
	}
	start = usagePageStart(m.fold.usage.offset, len(content), capacity-1, top, end)
	// A key into the price fold shows its effect however short the body (rule 7).
	if focus > top {
		start = usagePageStart(start, len(content), capacity-1, focus, focus+1)
	}
	return content, start, top, end
}

// usagePageStart is the first content line a page of total lines shows in room
// lines, near offset, keeping the block [top, end) in view: whole when it
// fits, else from its top down.
func usagePageStart(offset, total, room, top, end int) int {
	if total <= room {
		return 0
	}
	last := total - room + 1
	start := min(max(offset, 0), last)
	if top == end {
		return start
	}
	// The first start that shows the block's last line: from the top the `↓ n
	// more` mark takes a line, below it the `↑ n more` mark too.
	lowest := 0
	if end > room-1 {
		lowest = min(last, end-room+2)
	}
	return min(max(start, min(lowest, top)), max(lowest, top))
}

func usageShownRange(start, total, room int) (from, to int) {
	if total <= room {
		return 0, total
	}
	to = start + room
	if start > 0 {
		to--
	}
	if to < total {
		to--
	} else {
		to = total
	}
	return start, max(start, to)
}

// usageTitle names the page's views, the shown one marked and the other a
// pointer target; right ends at the right edge of min(width, 78).
func usageTitle(spend bool, right string, width int) line {
	title := line{{text: "usage", bold: true}}
	for _, name := range []string{"quota", "spend"} {
		title = append(title, span{text: "   "})
		if (name == "spend") == spend {
			title = append(title, span{text: "‹", role: goldRole}, span{text: name, bold: true}, span{text: "›", role: goldRole})
			continue
		}
		other := line{{text: name, role: quietRole}}
		other.mark(pointerTarget{kind: pointerUsageTab, value: name})
		title = append(title, other...)
	}
	if right != "" {
		title = append(title, span{text: strings.Repeat(" ", max(2, min(width, 78)-title.width()-ansi.StringWidth(right)))}, span{text: right, role: quietRole})
	}
	return title
}

type usageBlock struct {
	lines  []line
	cursor bool
	row    string // a spend row's id; a row continues its section
	focus  int    // the cursor block's line a short body keeps in view, 0 none
}

// quotaLines paints the quota view: the legend, then a block per account,
// fleet order. rows is nil before the first read. The cursor's block adds
// what enter would act on.
func quotaLines(rows []usageRow, cursor string, o offer, width int, plain bool, now time.Time) []usageBlock {
	if rows == nil {
		return nil
	}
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
				for _, l := range usagePacked(bankedParts(view, age, now), width-g.indent) {
					lines = append(lines, append(line{{text: g.pad}}, l...))
				}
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
	for _, part := range []string{strings.ToLower(row.profile.Provider), row.profile.Plan, row.profile.AccountLabel, row.profile.WorkspaceLabel} {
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
		for _, l := range usagePacked(rest, g.width-g.indent) {
			lines = append(lines, append(line{{text: g.pad}}, l...))
		}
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
		var lines []line
		for i, l := range usagePacked(parts, g.width-g.indent-2) {
			lead := line{{text: g.pad + "  "}}
			if i == 0 {
				lead = line{{text: g.pad}, mark, {text: " "}}
			}
			lines = append(lines, append(lead, l...))
		}
		return lines
	}
	switch o := o.(type) {
	case offerReading:
		return hanging(span{text: "›", role: quietRole}, [][]span{usageWords("reading reset details…", quietRole)})
	case offerReady:
		var lines []line
		for _, grant := range o.preparation.Route.Grants {
			expiry := usageWords("no expiry", inkRole)
			if grant.ExpiresAt != nil {
				expiry = []span{{text: "expires"}, {text: usageDate(*grant.ExpiresAt, now.Local(), true)}}
			}
			if grant.Equal(*o.marked) {
				lines = append(lines, hanging(span{text: "›", role: goldRole},
					[][]span{usageWords(quotaGrantTitle(grant), inkRole), usageWords(cmp.Or(grant.Description, "coverage unavailable"), inkRole), expiry})...)
				continue
			}
			for i := range expiry {
				expiry[i].role = quietRole
			}
			lines = append(lines, hanging(span{text: " "}, [][]span{usageWords(quotaGrantTitle(grant), quietRole), expiry})...)
		}
		return lines
	case offerFailed:
		var lines []line
		for _, l := range usagePacked([][]span{usageWords("reset details unavailable", quietRole)}, g.width-g.indent) {
			lines = append(lines, append(line{{text: g.pad}}, l...))
		}
		return lines
	}
	return nil
}

func quotaGrantTitle(g api.QuotaGrant) string {
	if g.Title == "" {
		return "banked reset"
	}
	return g.Title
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

// usagePacked breaks parts, each a run of words, into lines at most width
// cells wide: a part follows " · " while it fits, else starts a line, and a
// part wider than a line breaks between its words. A gap takes the style of
// the word before it.
func usagePacked(parts [][]span, width int) []line {
	var lines []line
	var current line
	join := func(gap string, word span) {
		space := current[len(current)-1]
		space.text = gap
		current = append(current, space, word)
	}
	for _, part := range parts {
		cells := len(part) - 1
		for _, word := range part {
			cells += ansi.StringWidth(word.text)
		}
		if len(current) > 0 && current.width()+3+cells <= width {
			join(" · ", part[0])
			for _, word := range part[1:] {
				join(" ", word)
			}
			continue
		}
		if len(current) > 0 {
			lines, current = append(lines, current), nil
		}
		for _, word := range part {
			if len(current) > 0 && current.width()+1+ansi.StringWidth(word.text) <= width {
				join(" ", word)
				continue
			}
			if len(current) > 0 {
				lines = append(lines, current)
			}
			word.text = ansi.Truncate(word.text, max(1, width), "…")
			current = line{word}
		}
	}
	if len(current) > 0 {
		lines = append(lines, current)
	}
	return lines
}

// usageWords is text as words for the terminal. Labels come from hosts, so a
// control character only separates words.
func usageWords(text string, style role) []span {
	var out []span
	for _, word := range strings.Fields(displaytext.SingleLine(text)) {
		out = append(out, span{text: word, role: style})
	}
	return out
}

// usageDate is a date in now's zone; the year joins a date outside now's.
func usageDate(instant, now time.Time, clock bool) string {
	instant = instant.In(now.Location())
	layout := "Jan 2"
	if instant.Year() != now.Year() {
		layout += " 2006"
	}
	if clock {
		layout += " 15:04"
	}
	return strings.ToLower(instant.Format(layout))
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

func usageSignificant(value float64) string {
	if value > 0 {
		// Rounded first, a carry moves up a unit: 999,996 reads 1.00M.
		scale := math.Pow(10, math.Floor(math.Log10(value))-2)
		value = math.Round(value/scale) * scale
	}
	unit := ""
	for _, u := range []struct {
		size float64
		name string
	}{{1e12, "T"}, {1e9, "B"}, {1e6, "M"}, {1e3, "K"}} {
		if value >= u.size {
			value, unit = value/u.size, u.name
			break
		}
	}
	decimals := 2
	switch {
	case value >= 100:
		decimals = 0
	case value >= 10:
		decimals = 1
	}
	return strconv.FormatFloat(value, 'f', decimals, 64) + unit
}
