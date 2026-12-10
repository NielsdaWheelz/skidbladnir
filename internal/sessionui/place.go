package sessionui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/charmbracelet/x/ansi"
)

const pageTitle, pageBody = 1, 3 // stage rows 2 and 4

type pageContent struct {
	title, empty string
	lead         line
	rows         []line
	more         map[int][]line // continuation lines, not additional cursor stops
	focus        map[int]int    // focused field within a row's continuation
}

func pageTextRows(text []string) []line {
	rows := make([]line, 0, len(text))
	for _, part := range text {
		rows = append(rows, line{{text: part}})
	}
	return rows
}

func pageReadStep(key string, room int) int {
	switch key {
	case "up":
		return -1
	case "down":
		return 1
	case "pgup":
		return -max(1, room)
	case "pgdown":
		return max(1, room)
	}
	return 0
}

type place interface {
	content() pageContent
	keys(*model, *page) []key
}

type page struct {
	place
	previous    tenant
	stageKeys   bool
	cursor, top int
	scrolled    bool
}

func (*page) tenantKey() shownKey { return shownKey{} }

func (m *model) page() *page {
	p, _ := m.tenant.(*page)
	return p
}

func (m *model) openPage(p *page) tea.Cmd {
	if m.parked != nil {
		return nil
	}
	p.previous, p.stageKeys = m.tenant, m.keysOwner() == keysTenant
	if old := m.page(); old != nil {
		p.previous, p.stageKeys = old.previous, old.stageKeys
		if m.usagePlace() != nil {
			m.closeUsage()
		}
	}
	var retired tea.Cmd
	if v := m.nativeVisit(); v != nil {
		if !v.presented {
			p.previous, p.stageKeys = v.previous, v.previousStageKeys
		}
		if err := m.rail.client.Table(v.id); err != nil {
			m.fail("could not detach from " + v.subject() + ".")
			return nil
		}
		// The page, not the departing visit, now owns the way back.
		back, prior := v.returnTo, v.previous
		v.returnTo, v.previous = nil, nil
		retired = m.readRail(nil)
		v.returnTo, v.previous = back, prior
		if m.rail.err != nil || m.nativeVisit() != nil {
			m.fail("could not detach from " + v.subject() + ".")
			return retired
		}
	}
	m.hideReader()
	m.cancelPointer()
	m.bar, m.home, m.tenant = nil, nil, p
	if m.rail.client != nil {
		m.width = compositor.RailColumns
	}
	return retired
}

func (m *model) clearPage(p *page) bool {
	if m.page() != p {
		return false
	}
	if m.usagePlace() != nil {
		m.closeUsage()
	}
	m.cancelPointer()
	m.bar, m.tenant = nil, nil
	if m.rail.client != nil {
		m.width = m.rail.state.Columns
	}
	return true
}

func (m *model) leavePage(p *page, returnKeys bool) tea.Cmd {
	if !m.clearPage(p) {
		return nil
	}
	cmd := m.restoreTenant(p.previous, returnKeys && p.stageKeys)
	if m.chat() != nil && (!returnKeys || !p.stageKeys) {
		m.listKeys = true
	}
	return cmd
}

func (c pageContent) lineAt(row int) int {
	at := row
	for i, lines := range c.more {
		if i < row {
			at += len(lines)
		}
	}
	return at
}

func (c pageContent) body() int {
	if c.lead != nil {
		return pageBody + 1
	}
	return pageBody
}

func pageTop(c pageContent, top, room int) int {
	return min(max(0, top), max(0, c.lineAt(len(c.rows))-max(1, room)))
}

func pagePosition(c pageContent, cursor, top, room int) (int, int) {
	room = max(1, room+pageBody-c.body())
	cursor = min(max(0, cursor), max(0, len(c.rows)-1))
	at := c.lineAt(cursor)
	offset, field := c.focus[cursor]
	first, last := at+offset, at+offset
	if extra := len(c.more[cursor]); !field && extra < room {
		last += extra
	}
	return cursor, min(first, max(pageTop(c, top, room), last-room+1))
}

func pageHeading(title string, cursor, total, width int) line {
	count := fmt.Sprintf("%d of %d", min(cursor+1, total), total)
	title = ansi.Truncate(title, max(0, width-3-len(count)), "…")
	return barClip(line{{text: " " + title, bold: true}, {text: "  " + count, role: quietRole}}, width)
}

// pageFrame paints clamped coordinates into a stage or reading column.
func pageFrame(content pageContent, cursor, top, width, height int) []line {
	rows := make([]line, max(0, height))
	if height > pageTitle {
		rows[pageTitle] = pageHeading(content.title, cursor, len(content.rows), width)
	}
	body := content.body()
	if height > pageBody && content.lead != nil {
		rows[pageBody] = barClip(append(line{{text: " "}}, content.lead...), width)
	}
	if height > body && len(content.rows) == 0 && content.empty != "" {
		rows[body] = barClip(line{{text: " " + content.empty, role: quietRole}}, width)
	}
	y := body - top
	put := func(mark span, row line) {
		if y >= body && y < height {
			rows[y] = barClip(append(line{mark}, row...), width)
		}
		y++
	}
	for i, row := range content.rows {
		if y >= height {
			break
		}
		mark := func(offset int) span {
			if i == cursor && content.focus[i] == offset {
				return span{text: "› ", role: goldRole, bold: true}
			}
			return span{text: "  "}
		}
		put(mark(0), row)
		for j, part := range content.more[i] {
			put(mark(j+1), part)
		}
	}
	return rows
}

func (p *page) move(m *model, delta int) {
	_, _, _, height := m.stage()
	p.scrolled = false
	p.cursor, p.top = pagePosition(p.content(), p.cursor+delta, p.top, height-pageBody)
}

func (p *page) position(c pageContent, height int) (int, int) {
	if p.scrolled {
		return min(max(0, p.cursor), max(0, len(c.rows)-1)), pageTop(c, p.top, height-c.body())
	}
	return pagePosition(c, p.cursor, p.top, height-pageBody)
}

func (p *page) bindings(m *model) []key {
	move := func(delta int) func(*model) tea.Cmd {
		return func(m *model) tea.Cmd { p.move(m, delta); return nil }
	}
	scroll := func(dir int) func(*model) tea.Cmd {
		return func(m *model) tea.Cmd {
			_, _, _, height := m.stage()
			c := p.content()
			if len(c.more) == 0 {
				p.move(m, dir*max(1, height-pageBody-1))
				return nil
			}
			_, top := p.position(c, height)
			p.top, p.scrolled = top+dir*max(1, height-pageBody-1), true
			_, p.top = p.position(c, height)
			return nil
		}
	}
	return append(p.keys(m, p),
		key{keys: []string{"up"}, show: "↑↓", label: "move", keepsResult: true, act: move(-1)},
		key{keys: []string{"down"}, keepsResult: true, act: move(1)},
		key{keys: []string{"pgup"}, keepsResult: true, act: scroll(-1)},
		key{keys: []string{"pgdown"}, keepsResult: true, act: scroll(1)},
		key{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd {
			if _, parkedCreate := p.place.(*worktreesPlace); parkedCreate {
				return m.returnWorktreePage(p, "")
			}
			return m.leavePage(p, true)
		}},
	)
}
