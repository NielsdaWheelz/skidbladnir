package sessionui

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/claudeusage"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

type usageMsg struct {
	generation uint64
	profiles   []api.QuotaProfileView
	failure    *fleetclient.Failure
}

type quotaDemand struct {
	key       string
	expiredAt time.Time
}

func (m *model) refreshUsage(demand []quotaDemand) tea.Cmd {
	for _, wanted := range demand {
		if !slices.Contains(m.usageDemand, wanted) {
			m.usageLane.trailing = true
			break
		}
	}
	m.usageDemand = demand
	if !m.observing() || !m.usageLane.trailing && m.now.Before(m.usageNext) {
		return nil
	}
	keys := make([]string, 0, len(demand))
	for _, wanted := range demand {
		keys = append(keys, wanted.key)
	}
	client, cold := m.client, m.usage == nil
	command := m.usageLane.read(m.ctx, m.usageLane.trailing, func(ctx context.Context, generation uint64) tea.Msg {
		profiles, failure := client.ReadProfileUsage(ctx, keys)
		if failure != nil && cold {
			profiles = client.RetainedProfileUsage()
		}
		return usageMsg{generation, profiles, failure}
	})
	if command != nil {
		m.usageNext = m.now.Add(time.Minute)
	}
	return command
}

func (m *model) acceptUsage(message usageMsg) {
	if _, current := m.usageLane.land(message.generation); !current || !m.observing() {
		return
	}
	if message.failure != nil && message.profiles == nil {
		m.usageFailed = true
		return
	}
	m.usage, m.usageFailed = message.profiles, false
	d := &m.quotaDetails
	if ready, ok := d.offer.(offerReady); ok && ready.preparation.Route != nil {
		route := ready.preparation.Route
		view := m.quotaProfile(d.key)
		if view == nil || view.State != api.QuotaReady ||
			view.CountAt.After(route.Order.At) && (view.BankedCount == nil || *view.BankedCount != route.Count) ||
			!sameQuotaAccountLabels(*view, ready.preparation.View) {
			d.offer, d.review = offerNone{}, reviewNone{}
			d.next = time.Time{}
		}
	}
}

const usageStaleAfter = time.Hour

type usageRow struct {
	profile           api.QuotaProfileView
	name, shortName   string
	state             string
	week, fable, five *quotaWindow // the band's
	windows           []pageWindow // the page's
}

type quotaWindow struct {
	left                int // printed percent left; -1 unknown
	until               *time.Duration
	faded               bool
	amountAge, resetAge time.Duration
}

func (w quotaWindow) percent() string {
	if w.left < 0 {
		return "—"
	}
	return strconv.Itoa(w.left) + "%"
}

type pageWindow struct {
	meter  string        // "" for the account's own allowance
	length time.Duration // 0 unknown
	left   balance
	usable int // -1, or the percent another window can fund
	refill refill
	age    time.Duration // of its oldest reading
}

type balance interface{ balance() }
type balanceShare struct{ percent int }    // 0..100
type balanceAmount struct{ value float64 } // a balance without a scale
type balanceUnread struct{}
type balanceDisabled struct{}

func (balanceShare) balance()    {}
func (balanceAmount) balance()   {}
func (balanceUnread) balance()   {}
func (balanceDisabled) balance() {}

type refill interface{ refill() }
type refillAt struct{ until time.Duration } // positive while ahead
type refillNone struct{}                    // the provider says none is pending
type refillUnknown struct{}

func (refillAt) refill()      {}
func (refillNone) refill()    {}
func (refillUnknown) refill() {}

func percentLeft(used float64) int {
	return 100 - int(min(100, used))
}

func (m *model) usageRows() []usageRow {
	rows := make([]usageRow, 0, len(m.usage))
	shortNames := make(map[string]bool)
	for _, view := range m.usage {
		name := m.quotaName(view)
		short := ansi.Truncate(name, usageName, "…")
		base := short
		for n := 2; shortNames[short]; n++ {
			suffix := "#" + strconv.Itoa(n)
			short = ansi.Truncate(base, usageName-len(suffix), "…") + suffix
		}
		shortNames[short] = true
		row := usageRow{profile: view, name: name, shortName: short, state: quotaState(view.State), windows: pageWindows(view, m.now)}
		if reading := view.ClaudeUsage; reading != nil {
			row.week = claudeWindow(reading.SevenDay, m.now)
			row.fable = claudeWindow(reading.FableSevenDay, m.now)
			row.five = claudeWindow(reading.FiveHour, m.now)
		}
		if view.Provider == "Codex" {
			window := func(quota *api.QuotaWindow) *quotaWindow {
				if quota == nil {
					return nil
				}
				age := m.now.Sub(view.WindowsAt)
				projected := &quotaWindow{left: percentLeft(quota.UsedPercent), faded: age >= usageStaleAfter, amountAge: age}
				if quota.ResetsAt != nil {
					until := quota.ResetsAt.Sub(m.now)
					projected.until, projected.faded = &until, projected.faded || until <= 0
				}
				return projected
			}
			row.five, row.week = window(view.FiveHour), window(view.SevenDay)
		}
		rows = append(rows, row)
	}
	return rows
}

// pageWindows lists a ready profile's windows: its own, shortest first, then
// each named meter's.
func pageWindows(view api.QuotaProfileView, now time.Time) []pageWindow {
	if view.State != api.QuotaReady {
		return nil
	}
	refillAfter := func(reset *time.Time) refill {
		if reset == nil {
			return refillUnknown{}
		}
		return refillAt{reset.Sub(now)}
	}
	var windows []pageWindow
	switch view.Provider {
	case "Codex":
		for _, own := range []struct {
			length time.Duration
			window *api.QuotaWindow
		}{{5 * time.Hour, view.FiveHour}, {7 * 24 * time.Hour, view.SevenDay}} {
			if own.window != nil {
				windows = append(windows, pageWindow{length: own.length, left: balanceShare{percentLeft(own.window.UsedPercent)},
					usable: -1, refill: refillAfter(own.window.ResetsAt), age: now.Sub(view.WindowsAt)})
			}
		}
		own := windows
		for _, meter := range view.Meters {
			var named []pageWindow
			for _, window := range meter.Windows {
				named = append(named, pageWindow{meter: meter.Label, length: time.Duration(window.DurationMinutes) * time.Minute,
					left: balanceShare{percentLeft(window.UsedPercent)}, usable: -1, refill: refillAfter(window.ResetsAt), age: now.Sub(meter.MeasuredAt)})
			}
			slices.SortStableFunc(named, func(a, b pageWindow) int { return cmp.Compare(a.length, b.length) })
			// The native meter usually restates the own windows; it shows only where it differs.
			if meter.Label == "codex" && !slices.ContainsFunc(named, func(window pageWindow) bool {
				return !slices.ContainsFunc(own, func(o pageWindow) bool {
					return o.length == window.length && o.left == window.left && o.refill == window.refill
				})
			}) {
				continue
			}
			windows = append(windows, named...)
		}
	case "Claude":
		reading := view.ClaudeUsage
		if reading == nil {
			return nil
		}
		usable := -1
		if week, fable := reading.SevenDay.Usage, reading.FableSevenDay.Usage; week != nil && fable != nil &&
			percentLeft(fable.UsedPercent) > 2*percentLeft(week.UsedPercent) {
			usable = 2 * percentLeft(week.UsedPercent)
		}
		for _, entry := range []struct {
			meter  string
			length time.Duration
			window api.ClaudeWindow
			usable int
		}{{"", 5 * time.Hour, reading.FiveHour, -1}, {"", 7 * 24 * time.Hour, reading.SevenDay, -1}, {"fable", 7 * 24 * time.Hour, reading.FableSevenDay, usable}} {
			usage, reset := entry.window.Usage, entry.window.Reset
			if usage == nil && reset == nil {
				continue
			}
			window := pageWindow{meter: entry.meter, length: entry.length, left: balanceUnread{}, usable: entry.usable, refill: refillUnknown{}}
			if usage != nil {
				window.left, window.age = balanceShare{percentLeft(usage.UsedPercent)}, now.Sub(usage.FetchedAt)
			}
			if reset != nil {
				window.refill, window.age = refillNone{}, max(window.age, now.Sub(reset.FetchedAt))
				if reset.ResetsAt != nil {
					window.refill = refillAt{reset.ResetsAt.Sub(now)}
				}
			}
			windows = append(windows, window)
		}
	case "Antigravity":
		if view.AntigravityUsage == nil {
			return nil
		}
		for _, bucket := range view.AntigravityUsage.Buckets {
			window := pageWindow{meter: bucket.ID, left: balanceUnread{}, usable: -1, refill: refillAfter(bucket.ResetsAt), age: now.Sub(bucket.ObservedAt)}
			switch {
			case bucket.Disabled != nil && *bucket.Disabled:
				window.left = balanceDisabled{}
			case bucket.RemainingFraction != nil:
				window.left = balanceShare{int(math.Round(100 * *bucket.RemainingFraction))}
			case bucket.RemainingAmount != nil:
				window.left = balanceAmount{*bucket.RemainingAmount}
			}
			windows = append(windows, window)
		}
	}
	return windows
}

func (m *model) quotaName(view api.QuotaProfileView) string {
	label := displaytext.SingleLine(view.Label)
	if label == "" || slices.ContainsFunc(m.usage, func(other api.QuotaProfileView) bool {
		return other.Key != view.Key && (other.Key == label || displaytext.SingleLine(other.Label) == label)
	}) {
		return displaytext.SingleLine(view.Key)
	}
	return label
}

func quotaState(state string) string {
	switch state {
	case api.QuotaReady:
		return ""
	case api.QuotaAccountConflict:
		return "account conflict"
	default:
		return "unavailable"
	}
}

func usageRowFor(rows []usageRow, key string) *usageRow {
	for i := range rows {
		if rows[i].profile.Key == key {
			return &rows[i]
		}
	}
	return nil
}

func (m *model) usageDeclarationState() string {
	switch {
	case m.usage != nil:
		return "no quota profiles"
	default:
		return ""
	}
}

func (m *model) selectedUsageKey() string {
	row := m.selectedRow()
	if row == nil {
		return ""
	}
	current := row.Current()
	agent := current.Agent
	if agent == nil {
		return ""
	}
	if agent.Profile != "" {
		return agent.Profile
	}
	if current.Kind == "local" && agent.Provider != "Antigravity" {
		if launched := m.quotaProfile(row.Session.LaunchProfile); launched != nil && launched.Provider == agent.Provider {
			return launched.Key
		}
	}
	return ""
}

func (m *model) weeklyQuota(room int, keepLine bool) line {
	if room <= 0 {
		return nil
	}
	rows := m.usageRows()
	if len(rows) == 0 {
		if state := m.usageDeclarationState(); state != "" && ansi.StringWidth(state) <= room {
			return line{{text: state}}
		}
		return nil
	}
	focused := usageRowFor(rows, m.selectedUsageKey())
	all := line{{text: "7d quota left"}}
	var selected line
	for i := range rows {
		row := &rows[i]
		name, amount := span{text: row.name}, span{text: "—", role: quietRole}
		if row.week != nil {
			amount = percentCell(row.week, 0)
			if row.week.faded {
				name.role = quietRole
			}
		}
		item := line{name, {text: " "}, amount}
		one := line{name, {text: " 7d ", role: name.role}, amount}
		switch {
		case row.state != "":
			item = append(item, span{text: " "}, span{text: row.state, role: mutedRole, italic: true})
			one = line{name, {text: " · 7d quota "}, {text: row.state, role: mutedRole, italic: true}}
		case row.week != nil && row.week.left >= 0:
			one = append(one, span{text: " left", role: name.role})
			if age := claudeusage.StaleAge(row.week.amountAge); age != "" {
				label := span{text: " (" + age + " old)", role: quietRole}
				item = append(item, label)
				one = append(one, label)
				if one.width() > room {
					one = line{{text: "7d "}, amount, {text: " left", role: name.role}, label}
				}
			}
		}
		all = append(append(all, span{text: "  "}), item...)
		if row == focused {
			if one.width() > room && one[0].text == row.name {
				one[0].text = row.shortName
			}
			selected = one
		}
	}
	if all.width() <= room {
		return all
	}
	if selected != nil && selected.width() <= room {
		return selected
	}
	if keepLine {
		return line{{text: ansi.Truncate("7d quota · shift-u", room, "…"), role: quietRole}}
	}
	return nil
}

// Preserve the original minimum grid width. Where space is tight the weekly
// gauge yields cells for the banked count; the expiry column only uses extra room.
const (
	usageName      = 11
	usageGauge     = 24
	usagePercent   = 5
	usageFable     = 7
	usageCountdown = 7
	usageMinLines  = 3
	usageBanked    = len("banked")
	usageExpiry    = len("next expiry")
	usageWidth     = usageName + 2 + usageGauge + 1 + usagePercent + 2 + usageCountdown + 3 + usagePercent + 2 + usageCountdown
)

// usageGrid includes the Fable column and its gap when a Claude profile is known.
func usageGrid(rows []usageRow) int {
	for _, row := range rows {
		if row.profile.Provider == "Claude" {
			return usageWidth + usageFable + 2
		}
	}
	return usageWidth
}

func (m *model) usageBand(limit, width int) ([]line, []quotaDemand) {
	if limit < usageMinLines || width < usageWidth {
		return nil, nil
	}
	rows := m.usageRows()
	grid := usageGrid(rows)
	if width < grid {
		return nil, nil
	}
	fableColumn := grid > usageWidth
	head := line{{text: cell("usage", usageName) + "  ", role: quietRole, bold: true}}
	if len(rows) == 0 {
		return []line{append(head, span{text: m.usageDeclarationState(), role: mutedRole, italic: true})}, nil
	}
	focused := usageRowFor(rows, m.selectedUsageKey())
	cut := 0
	if len(rows)+1 > limit {
		cut = len(rows) - (limit - 2)
		rows = rows[:limit-2]
	}
	bankedWidth, expiryWidth, gauge := 0, usageExpiry, usageGauge
	for _, row := range rows {
		if row.profile.Provider != "Codex" {
			continue
		}
		count, expiry, _ := compactBankedText(row.profile, m.now)
		bankedWidth = max(usageBanked, bankedWidth, len(count))
		expiryWidth = max(expiryWidth, len(expiry))
	}
	// The date needs both its ordinary opening width and enough space for
	// the actual values after a retained count or date acquired an age.
	minDate := grid - usageGauge + 1 + bankedWidth + 1 + expiryWidth + 2
	expiryColumn := bankedWidth > 0 && width >= max(grid+usageBanked+1+usageExpiry+2, minDate)
	resetWidth := usageCountdown
	if bankedWidth > 0 {
		room := width - grid + usageGauge - bankedWidth - 1
		if expiryColumn {
			room -= expiryWidth + 2
		}
		if room < 1 {
			// Very large counts retain every digit. Shorten the two refill
			// cells equally when even a single gauge cell would not fit.
			reduction := (2 - room) / 2
			resetWidth -= reduction
			room += 2 * reduction
		}
		gauge = min(usageGauge, room)
	}
	baseWidth := grid - usageGauge + gauge - 2*(usageCountdown-resetWidth)
	heavy := "━"
	if m.ground.raise == nil {
		heavy = "═"
	}
	// Titles align as their columns' cells do; a sample is one cell.
	head = append(head, span{text: cell("", gauge)}, span{text: " "},
		span{text: fmt.Sprintf("%*s", usagePercent-len(" 7d"), heavy)}, span{text: " 7d", role: quietRole}, span{text: "  "})
	if fableColumn {
		head = append(head, span{text: " ", under: ansi.UnderlineSingle, underRole: goldRole},
			span{text: " fable", role: quietRole}, span{text: "  "})
	}
	// The weekly head takes one cell from the gap after its column.
	head = append(head, span{text: "┴"}, span{text: cell(" refill", resetWidth), role: quietRole}, span{text: "  "},
		span{text: fmt.Sprintf("%*s", usagePercent, "5h"), role: quietRole}, span{text: "  "}, span{text: cell("refill", resetWidth), role: quietRole})
	if bankedWidth > 0 {
		head = append(head, span{text: fmt.Sprintf(" %*s", bankedWidth, "banked"), role: quietRole})
		if expiryColumn {
			head = append(head, span{text: "  " + cell("next expiry", expiryWidth), role: quietRole})
		}
	}
	lines := []line{head}
	frame := -1
	if !m.reveal.IsZero() {
		frame = int(m.now.Sub(m.reveal) / revealFrame)
	}
	for i := range rows {
		row := &rows[i]
		name := span{text: cell(row.shortName, usageName) + "  ", bold: row == focused}
		some, unfaded := false, false
		for _, window := range []*quotaWindow{row.week, row.fable, row.five} {
			if window != nil {
				some, unfaded = true, unfaded || !window.faded
			}
		}
		var entry line
		switch {
		case row.state != "":
			entry = line{name, {text: row.state, role: mutedRole, italic: true}}
		case !some:
			entry = line{name, {text: "—", role: quietRole}}
		default:
			if !unfaded {
				name.role = quietRole
			}
			entry = append(line{name}, m.weekGauge(*row, frame, gauge)...)
			entry = append(entry, span{text: " "}, percentCell(row.week, usagePercent), span{text: "  "})
			if fableColumn {
				entry = append(entry, percentCell(row.fable, usageFable), span{text: "  "})
			}
			entry = append(entry, m.countdownCell(row.week, resetWidth), span{text: "   "},
				percentCell(row.five, usagePercent), span{text: "  "}, m.countdownCell(row.five, resetWidth))
		}
		if bankedWidth > 0 {
			entry = append(entry, span{text: cell("", baseWidth-entry.width())})
			count, expiry, ink := "", "", quietRole
			if row.profile.Provider == "Codex" {
				count, expiry, ink = compactBankedText(row.profile, m.now)
			}
			entry = append(entry, span{text: fmt.Sprintf(" %*s", bankedWidth, count), role: ink})
			if expiryColumn {
				entry = append(entry, span{text: "  " + cell(expiry, expiryWidth), role: quietRole})
			}
		}
		lines = append(lines, entry)
	}
	if cut > 0 {
		lines = append(lines, line{{text: fmt.Sprintf("… %d more usage rows in a taller window", cut), role: quietRole}})
	}
	if !expiryColumn {
		return lines, nil
	}
	return lines, quotaDemands(rows, m.now)
}

func quotaDemands(rows []usageRow, now time.Time) []quotaDemand {
	var wanted []quotaDemand
	for _, row := range rows {
		if row.profile.Provider != "Codex" || row.profile.State == api.QuotaAccountConflict {
			continue
		}
		demand := quotaDemand{key: row.profile.Key}
		if expires := row.profile.NextExpiry; expires != nil && !expires.After(now) {
			demand.expiredAt = *expires
		}
		wanted = append(wanted, demand)
	}
	return wanted
}

func compactBankedText(view api.QuotaProfileView, now time.Time) (count, expiry string, ink role) {
	ink = quietRole
	if view.BankedCount == nil {
		return "?", "?", ink
	}
	count = strconv.Itoa(*view.BankedCount)
	if age := claudeusage.StaleAge(now.Sub(view.CountAt)); age != "" {
		count += " (" + age + " old)"
	} else {
		ink = inkRole
	}
	switch {
	case *view.BankedCount == 0:
	case !view.ExpiryKnown || view.NextExpiry != nil && !view.NextExpiry.After(now):
		expiry = "?"
	case view.NextExpiry == nil:
		expiry = "no expiry"
	default:
		expiry = view.NextExpiry.Local().Format("2006-01-02")
	}
	if age := claudeusage.StaleAge(now.Sub(view.ExpiryAt)); age != "" && expiry != "" && expiry != "?" {
		expiry += " (" + age + " old)"
	}
	return count, expiry, ink
}

func percentCell(window *quotaWindow, width int) span {
	if window == nil {
		return span{text: cell("", width)}
	}
	role := inkRole
	if window.faded || window.left < 0 {
		role = quietRole
	}
	return span{text: fmt.Sprintf("%*s", width, window.percent()), role: role}
}

func (m *model) countdownCell(window *quotaWindow, width int) span {
	text, role := "", quietRole
	if window != nil && window.until != nil {
		text = displaytext.Countdown(*window.until, m.now)
		if window.left == 0 && !window.faded {
			role = inkRole
		}
	}
	return span{text: cell(text, width), role: role}
}

// Empty and full are reserved for exactly 0 and 100 percent.
func scaled(left, cells int) int {
	n := (left*cells + 50) / 100
	if left > 0 && left < 100 {
		n = min(max(n, 1), cells-1)
	}
	return n
}

func (m *model) weekGauge(row usageRow, frame, gaugeWidth int) line {
	var oldest time.Duration
	for _, window := range []*quotaWindow{row.week, row.five} {
		if window != nil {
			oldest = max(oldest, window.amountAge, window.resetAge)
		}
	}
	if row.fable != nil {
		oldest = max(oldest, row.fable.amountAge)
	}
	if age := claudeusage.StaleAge(oldest); age != "" {
		label := "oldest sample " + age + " ago"
		if len(label) > gaugeWidth {
			label = age + " old"
		}
		return line{{text: cell(label, gaugeWidth), role: quietRole}}
	}
	left, until, generalRole := -1, time.Duration(0), inkRole
	if week := row.week; week != nil {
		left = week.left
		if week.until != nil {
			until = *week.until
		}
		if week.faded {
			generalRole = quietRole
		}
	}
	track, touched, stem := gaugeCells(left, -1, until, 7*24*time.Hour, gaugeWidth, m.ground.raise == nil, generalRole)
	known := left >= 0

	fable, funded, fableRole := 0, 0, goldRole
	if row.fable != nil && row.fable.left >= 0 {
		fable = scaled(row.fable.left, gaugeWidth)
		funded = fable
		if known && row.fable.left > 2*left {
			// Keep at least one dotted cell when rounding erases the excess.
			funded = min(scaled(2*left, gaugeWidth), fable-1)
		}
		if row.fable.faded {
			fableRole = quietRole
		}
	}

	chomper := -1
	if known && frame >= 0 {
		chomper = gaugeWidth - 1 - frame/2
	}
	var gauge line
	for index, part := range track {
		switch {
		case index == chomper && index >= touched:
			part.text, part.role = "◕", goldRole
			if frame%2 == 1 && index > touched {
				part.text = "●"
			}
		case index != stem && index >= touched && index < chomper:
			part.text, part.role = "╍", quietRole
		}
		part.underRole = fableRole
		switch {
		case index < funded:
			part.under = ansi.UnderlineSingle
		case index < fable:
			part.under = ansi.UnderlineDotted
		}
		if last := len(gauge) - 1; last >= 0 && gauge[last].role == part.role && gauge[last].under == part.under {
			gauge[last].text += part.text
		} else {
			gauge = append(gauge, part)
		}
	}
	return gauge
}

// gaugeCells returns one span per cell so the band can lay its reveal and
// underline over them.
func gaugeCells(left, usable int, until, length time.Duration, cells int, plain bool, ink role) (track []span, touched, stem int) {
	heavy, heavyStem, scale := "━", "┷", 2*cells
	if plain {
		heavy, heavyStem, scale = "═", "╧", cells
	}
	halves := func(percent int) int { return scaled(percent, scale) * 2 * cells / scale }
	whole := 0
	if left >= 0 {
		h := halves(left)
		whole, touched = h/2, (h+1)/2
	}
	if usable >= 0 {
		// Keep at least one dashed cell when rounding erases the excess.
		whole = min(halves(usable)/2, touched-1)
	}
	stem = -1
	if until > 0 && length > 0 {
		// For until > 0, (until − 1) / cell is ⌈until / cell⌉ − 1.
		stem = min(int((until-1)/(length/time.Duration(cells))), cells-1)
	}
	for index := range cells {
		glyph, stemGlyph, role := "─", "┴", quietRole
		switch {
		case left < 0:
			glyph = " "
		case index < whole:
			glyph, stemGlyph, role = heavy, heavyStem, ink
		case index < touched && usable >= 0:
			glyph = "╌"
		case index < touched:
			glyph, stemGlyph, role = "╾", "┵", ink
		}
		if index == stem {
			glyph, role = stemGlyph, ink
		}
		track = append(track, span{text: glyph, role: role})
	}
	return track, touched, stem
}
