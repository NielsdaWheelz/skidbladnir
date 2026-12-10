package sessionui

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

type usagePage struct {
	spend, showKeys bool
	spendEntered    bool
	offset          int
	// The body size [capacity, width] at the last pgup or pgdown. At that
	// size the page stays put. It follows the cursor after a resize, a view
	// step, or a key that acts on the cursor's block.
	scrolled [2]int
}

func (m *model) openUsage() tea.Cmd {
	m.fold = fold{kind: foldUsage}
	m.quotaDetails = m.quotaDetails.at(m.selectedUsageKey())
	m.usageLane.trailing = true
	m.reconcileQuotaDetails()
	return nil
}

// Replies still belong to this page while it shows quota after a spend visit.
func (m *model) pageSpend() *spendView {
	if m.fold.usage.spendEntered {
		return m.spend
	}
	return nil
}

func (m *model) closeUsage() {
	if v := m.pageSpend(); v != nil && v.cancel != nil {
		v.cancel()
	}
	m.quotaDetails = m.quotaDetails.at("")
	m.fold = fold{}
}

// stepUsageView reads spend on its first visit after shift-u. Later steps keep that read.
func (m *model) stepUsageView(spend bool) tea.Cmd {
	if m.fold.usage.spend == spend {
		return nil
	}
	entered := m.fold.usage.spendEntered
	m.fold.usage = usagePage{spend: spend, spendEntered: entered || spend}
	if spend && !entered {
		if m.spend == nil {
			m.spend = &spendView{days: 30}
		}
		// A price fold whose page was closed under it does not return.
		m.spend.price = priceClosed{}
		return m.loadSpend()
	}
	return nil
}

func (m *model) moveUsageCursor(delta int) {
	capacity, width := m.usageSize()
	_, start, _, _ := m.usageView(capacity, width)
	if m.fold.usage.spend {
		rows, at := m.spendRows()
		next := rows[max(0, min(len(rows)-1, at+delta))].row
		if next == rows[at].row {
			return
		}
		m.spend.cursor = next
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

func (m *model) usageKeys() []key {
	if m.fold.usage.spend {
		if _, closed := m.spend.price.(priceClosed); !closed {
			return m.priceKeys()
		}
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
	return append(m.usageKeyTable(),
		key{keys: []string{"?"}, show: "?", label: "keys", keep: true, act: toggle},
		key{keys: []string{"esc", "U", "q"}, show: "esc", label: "close", keep: true, act: closing})
}

// Keep table order for the ? list. The footer sorts separately by rank.
func (m *model) usageKeyTable() []key {
	var (
		keys    []key
		canMove bool
		label   string
		rank    int
		refresh func(*model) tea.Cmd
	)
	if m.fold.usage.spend {
		keys, canMove = m.spendKeyTable()
		label, rank, refresh = "row", 7, (*model).loadSpend
	} else {
		keys, canMove = m.quotaKeyTable(), len(m.usage) > 1
		label, rank, refresh = "account", 3, (*model).refreshManually
	}
	keys = append(keys,
		key{keys: []string{"left"}, keepsResult: true, show: "←→", label: "step view", rank: rank, act: func(m *model) tea.Cmd { return m.stepUsageView(false) }},
		key{keys: []string{"right"}, keepsResult: true, act: func(m *model) tea.Cmd { return m.stepUsageView(true) }})
	if canMove {
		keys = append(keys,
			key{keys: []string{"up", "k"}, keepsResult: true, show: "↑↓ jk", label: label, rank: rank + 1, act: func(m *model) tea.Cmd { m.moveUsageCursor(-1); return nil }},
			key{keys: []string{"down", "j"}, keepsResult: true, act: func(m *model) tea.Cmd { m.moveUsageCursor(1); return nil }})
	}
	return append(keys,
		key{keys: []string{"pgup"}, keepsResult: true, show: "pgup pgdown", label: "scroll", act: func(m *model) tea.Cmd { m.scrollUsage(-1); return nil }},
		key{keys: []string{"pgdown"}, keepsResult: true, act: func(m *model) tea.Cmd { m.scrollUsage(1); return nil }},
		key{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh", rank: rank + 2, act: refresh})
}

func (m *model) usageSize() (capacity, width int) {
	f := m.chrome()
	return m.fold.capacity(f.body), max(0, f.rowWidth-rowNameStart)
}

func (m *model) usageLines(capacity, width int) (lines []line, raised []bool) {
	spend := m.fold.usage.spend
	var content []line
	var start, top, end int
	if m.fold.usage.showKeys {
		content = []line{nil}
		for _, entry := range visibleBindings(m.usageKeyTable()) {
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
		asOf = "as of " + m.spend.asOf.Format("15:04")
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
// capacity lines, and the cursor's block as the lines [top, end).
func (m *model) usageView(capacity, width int) (content []line, start, top, end int) {
	var blocks []usageBlock
	if m.fold.usage.spend {
		blocks = spendLines(*m.spend, width)
	} else {
		blocks = m.quotaBlocks(width)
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
	row    string       // a spend row's id; a row continues its section
	price  *priceTarget // a spend model row's price target
	focus  int          // the cursor block's line a short body keeps in view, 0 none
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
		// A host's label can be only whitespace.
		if len(part) == 0 {
			continue
		}
		cells := len(part) - 1
		for _, word := range part {
			cells += ansi.StringWidth(word.text)
		}
		if len(current) > 0 && current.width()+3+cells <= width {
			join(" · ", part[0])
			part = part[1:]
		} else if len(current) > 0 {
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

func appendUsagePacked(lines []line, parts [][]span, width int, pad string) []line {
	for _, l := range usagePacked(parts, width-len(pad)) {
		lines = append(lines, append(line{{text: pad}}, l...))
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
