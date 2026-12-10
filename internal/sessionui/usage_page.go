package sessionui

import (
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

type usagePlace struct {
	m                             *model
	spend, spendEntered, showKeys bool
}

func (m *model) usagePlace() *usagePlace {
	if p := m.page(); p != nil {
		u, _ := p.place.(*usagePlace)
		return u
	}
	return nil
}

func (m *model) openUsage() tea.Cmd {
	u := &usagePlace{m: m}
	p := &page{place: u}
	key := m.selectedUsageKey()
	cmd := m.openPage(p)
	if m.page() == p {
		m.quotaDetails = m.quotaDetails.at(key)
		m.usageLane.trailing = true
		m.reconcileQuotaDetails()
		u.focus(p)
	}
	return cmd
}

// A read may finish while the other tab is shown.
func (m *model) pageSpend() *spendView {
	if u := m.usagePlace(); u != nil && u.spendEntered {
		return m.spend
	}
	return nil
}

func (m *model) closeUsage() {
	if v := m.pageSpend(); v != nil && v.cancel != nil {
		v.cancel()
	}
	m.quotaDetails = m.quotaDetails.at("")
}

func (m *model) stepUsageView(spend bool) tea.Cmd {
	u := m.usagePlace()
	if u == nil || u.spend == spend {
		return nil
	}
	u.spend, u.showKeys = spend, false
	p := m.page()
	p.top, p.cursor, p.scrolled = 0, 0, false
	if spend && !u.spendEntered {
		u.spendEntered = true
		if m.spend == nil {
			m.spend = &spendView{days: 30}
		}
		m.spend.price = priceClosed{}
		return m.loadSpend()
	}
	u.focus(p)
	return nil
}

func (u *usagePlace) blocks() []usageBlock {
	_, width := u.m.usageSize()
	if u.spend {
		return spendLines(*u.m.spend, width)
	}
	return u.m.quotaBlocks(width)
}

func (u *usagePlace) content() pageContent {
	c := pageContent{title: "usage · quota", empty: "reading quota…"}
	if u.spend {
		c.title, c.empty = "usage · spend", "reading spend…"
		if _, width := u.m.usageSize(); width >= 68 {
			c.title += " · as of " + u.m.spend.asOf.Format("15:04")
		}
	}
	if u.showKeys {
		for _, entry := range visibleBindings(u.m.usageKeyTable()) {
			c.rows = append(c.rows, appendHint(nil, entry))
		}
		return c
	}
	c.more = make(map[int][]line)
	for _, b := range u.blocks() {
		if len(b.lines) == 0 {
			c.rows = append(c.rows, nil)
			continue
		}
		c.more[len(c.rows)] = b.lines[1:]
		if b.focus > 0 {
			if c.focus == nil {
				c.focus = make(map[int]int)
			}
			c.focus[len(c.rows)] = b.focus
		}
		c.rows = append(c.rows, b.lines[0])
	}
	return c
}

func (u *usagePlace) focus(p *page) {
	if u.showKeys {
		return
	}
	if i := slices.IndexFunc(u.blocks(), func(b usageBlock) bool { return b.cursor }); i >= 0 {
		p.cursor = i
	}
}

func (m *model) moveUsageCursor(delta int) {
	u := m.usagePlace()
	if u.spend {
		rows, at := m.spendRows()
		if len(rows) == 0 {
			return
		}
		m.spend.cursor = rows[max(0, min(len(rows)-1, at+delta))].row
	} else {
		if len(m.usage) == 0 {
			return
		}
		at := slices.IndexFunc(m.usage, func(profile api.QuotaProfileView) bool { return profile.Key == m.quotaDetails.key })
		key := m.usage[max(0, min(len(m.usage)-1, at+delta))].Key
		if key != m.quotaDetails.key {
			m.quotaDetails = m.quotaDetails.at(key)
		}
	}
	u.focus(m.page())
	m.page().top, m.page().scrolled = u.content().lineAt(m.page().cursor), false
}

func (u *usagePlace) keys(m *model, p *page) []key {
	if u.spend {
		if _, closed := m.spend.price.(priceClosed); !closed {
			return m.priceKeys()
		}
	}
	toggle := func(*model) tea.Cmd {
		u.showKeys = !u.showKeys
		p.top, p.cursor, p.scrolled = 0, 0, false
		u.focus(p)
		return nil
	}
	keyList := key{keys: []string{"?"}, show: "?", label: "keys", rank: 9, act: toggle}
	if u.showKeys {
		return []key{keyList}
	}
	return append(m.usageKeyTable(), keyList,
		key{keys: []string{"U", "q"}, act: func(m *model) tea.Cmd { return m.leavePage(p, true) }})
}

func (m *model) usageKeyTable() []key {
	var keys []key
	refresh := (*model).refreshManually
	if m.usagePlace().spend {
		keys, _ = m.spendKeyTable()
		refresh = (*model).loadSpend
	} else {
		keys = m.quotaKeyTable()
	}
	return append(keys,
		key{keys: []string{"left"}, keepsResult: true, show: "←→", label: "quota/spend", rank: 3, act: func(m *model) tea.Cmd { return m.stepUsageView(false) }},
		key{keys: []string{"right"}, keepsResult: true, act: func(m *model) tea.Cmd { return m.stepUsageView(true) }},
		key{keys: []string{"up", "k"}, keepsResult: true, act: func(m *model) tea.Cmd { m.moveUsageCursor(-1); return nil }},
		key{keys: []string{"down", "j"}, keepsResult: true, act: func(m *model) tea.Cmd { m.moveUsageCursor(1); return nil }},
		key{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh", rank: 8, act: refresh})
}

func (m *model) usageSize() (capacity, width int) {
	_, _, w, h := m.stage()
	return max(0, h-pageBody), max(1, w-2)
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
