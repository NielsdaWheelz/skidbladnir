package sessionui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
)

const pageTitle, pageBody = 1, 3 // stage rows 2 and 4

type pageContent struct {
	title, empty string
	rows         []line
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
	m.status.inspection = nil
	if m.rail.client != nil {
		m.width = compositor.RailColumns
	}
	return retired
}

func (m *model) leavePage(p *page, returnKeys bool) tea.Cmd {
	if m.page() != p {
		return nil
	}
	m.cancelPointer()
	m.bar, m.tenant = nil, nil
	if m.rail.client != nil {
		m.width = m.rail.state.Columns
	}
	cmd := m.restoreTenant(p.previous, returnKeys && p.stageKeys)
	if m.chat() != nil && (!returnKeys || !p.stageKeys) {
		m.listKeys = true
	}
	return cmd
}

func pagePosition(cursor, top, count, room int) (int, int) {
	room = max(1, room)
	cursor = min(max(0, cursor), max(0, count-1))
	top = min(max(0, top), max(0, count-room))
	return cursor, min(cursor, max(top, cursor-room+1))
}

func pageFrame(content pageContent, cursor, top, width, height int) []line {
	rows := make([]line, max(0, height))
	cursor, top = pagePosition(cursor, top, len(content.rows), height-pageBody)
	if height > pageTitle {
		count := fmt.Sprintf("%d of %d", min(cursor+1, len(content.rows)), len(content.rows))
		rows[pageTitle] = barClip(line{{text: " " + content.title, bold: true}, {text: "  " + count, role: quietRole}}, width)
	}
	if height > pageBody && len(content.rows) == 0 {
		rows[pageBody] = barClip(line{{text: " " + content.empty, role: quietRole}}, width)
	}
	for i := top; i < min(len(content.rows), top+max(0, height-pageBody)); i++ {
		mark := span{text: "  "}
		if i == cursor {
			mark = span{text: "› ", role: goldRole, bold: true}
		}
		rows[pageBody+i-top] = barClip(append(line{mark}, content.rows[i]...), width)
	}
	return rows
}

func (p *page) move(m *model, delta int) {
	_, _, _, height := m.stage()
	p.cursor, p.top = pagePosition(p.cursor+delta, p.top, len(p.content().rows), height-pageBody)
}

func (p *page) bindings(m *model) []key {
	move := func(delta int) func(*model) tea.Cmd {
		return func(m *model) tea.Cmd { p.move(m, delta); return nil }
	}
	return append(p.keys(m, p),
		key{keys: []string{"up"}, show: "↑↓", label: "move", keepsResult: true, act: move(-1)},
		key{keys: []string{"down"}, keepsResult: true, act: move(1)},
		key{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd {
			if _, parkedCreate := p.place.(*worktreesPlace); parkedCreate {
				return m.returnWorktreePage(p, "")
			}
			return m.leavePage(p, true)
		}},
	)
}
