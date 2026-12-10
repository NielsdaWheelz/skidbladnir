package sessionui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

type stagePress struct {
	shown                    shownKey
	reader                   *passageView
	left, top, width, height int
	pointer                  func(tea.MouseMsg) tea.Cmd
}

func (p *stagePress) cancel() {
	p.reader.drag, p.reader.composerDrag = false, false
	p.reader.pointerPress = passageHit{}
	p.reader.pressedRead = readingButton{}
}

// A released input lease cannot finish a press in the next visit.
func (m *model) cancelPointer() {
	if press := m.chatPress; press != nil {
		press.cancel()
	}
	m.chatPress, m.chatMouse, m.chromePress = nil, nil, false
	m.fieldDrag = nil
	m.touch = touch{}
	if p := m.chat(); p != nil {
		if drawer := p.terminalDrawer; drawer != nil && drawer.mode == "drag" {
			drawer.mode = "live"
		}
		if diff := p.diff; diff != nil {
			diff.drag = false
			if diff.quote != nil {
				diff.quote.drag = false
			}
		}
	}
}

func (m *model) framePointer(chrome paintedBrowser, stage stagePress, input tea.MouseMsg) tea.Cmd {
	if m.height < minimumHeight || m.closeInput != nil || m.parkClose != nil {
		return nil
	}
	m.chatMouse, m.discardMouse = nil, false
	mouse := input.Mouse()
	m.paintedPointer = chrome.at(mouse.X, mouse.Y)
	route := m.chatPress
	inside := stage.reader != nil && mouse.X >= stage.left && mouse.X < stage.left+stage.width &&
		mouse.Y >= stage.top && mouse.Y < stage.top+stage.height && !chrome.selection.contains(mouse.X, mouse.Y)
	switch input.(type) {
	case tea.MouseWheelMsg:
		// A resize can move the list under a wheel before the next frame flushes.
		// Both frames must give this physical cell to the same surface.
		p := m.chat()
		left, top, _, _ := m.stage()
		current := p != nil && m.inStage(mouse.X, mouse.Y) && !m.narrowSelections(p).contains(mouse.X, mouse.Y)
		if inside != current || inside && (left != stage.left || top != stage.top) {
			m.discardMouse = true
			return nil
		}
	case tea.MouseClickMsg:
		if mouse.Button == tea.MouseLeft {
			if route != nil {
				route.cancel()
				m.chatPress, route = nil, nil
			}
			m.chromePress = !inside
			if inside {
				m.chatPress, route = &stage, &stage
			}
		}
	case tea.MouseReleaseMsg:
		if mouse.Button == tea.MouseLeft {
			m.chatPress, m.chromePress = nil, false
			if route == nil {
				return nil
			}
		}
	}
	if route == nil && inside && !m.chromePress {
		route = &stage
	}
	if route == nil {
		return nil
	}
	m.paintedPointer = pointerHit{}
	if route.shown != m.shown() || route.reader != m.chat() || route.pointer == nil || route.reader.diff != nil {
		m.discardMouse = true
		if _, released := input.(tea.MouseReleaseMsg); released {
			route.cancel()
		}
		return nil
	}
	m.chatMouse = translateMouse(input, route.left, route.top)
	return route.pointer(m.chatMouse)
}

func (m *model) diffPointer(pointer func(tea.MouseMsg) tea.Cmd, input tea.MouseMsg) tea.Cmd {
	if m.closeInput != nil || m.parkClose != nil {
		return nil
	}
	m.discardMouse = false
	if press := m.chatPress; press != nil || m.chromePress {
		switch input.(type) {
		case tea.MouseMotionMsg:
			m.discardMouse = true
		case tea.MouseReleaseMsg:
			if press != nil {
				press.cancel()
			}
			m.chatPress, m.chromePress, m.discardMouse = nil, false, true
			m.touch = touch{}
		case tea.MouseClickMsg:
			if press != nil {
				press.cancel()
			}
			m.chatPress, m.chromePress = nil, false
			m.touch = touch{}
		}
	}
	if !m.discardMouse && pointer != nil {
		return pointer(input)
	}
	return nil
}

func (p *passageView) selections(focus bool, width int) (sideSection, int) {
	if !p.fitsStage() || len(p.shelf) == 0 {
		return sideSection{}, -1
	}
	focused, first := -1, 0
	if focus && p.focus == passageShelf {
		first = max(0, p.row-4)
		focused = p.row - first
	}
	count := fmt.Sprint(len(p.shelf))
	heading := ansi.Truncate("selections", max(0, width-len(count)-2), "…") + " " + count
	section := sideSection{heading: line{{text: " " + heading, bold: true}}, total: len(p.shelf)}
	for i, citation := range p.shelf[first:min(first+5, len(p.shelf))] {
		mark := " "
		if i == focused {
			mark = "▌"
		}
		row := sideWords(fmt.Sprintf("%s%d  %s", mark, first+i+1, displaytext.SingleLine(citation.Text)), inkRole)
		row = frameLine(row, "", width)
		if citation.ID != "" {
			row.mark(pointerTarget{kind: pointerSelection, shown: p.browser.shown(), value: citation.ID})
		}
		section.rows = append(section.rows, row)
	}
	return section, focused
}

type selectionPanel struct {
	x, y, width int
	rows        []line
}

func (s selectionPanel) contains(x, y int) bool {
	return y >= s.y && y < s.y+len(s.rows) && x >= s.x && x < s.x+s.width
}

func (m *model) stageContent(chrome paintedBrowser, stage stagePaint) string {
	rows := make([]string, len(chrome.lines))
	left, top, width, _ := m.stage()
	panel := chrome.selection
	for y, row := range chrome.lines {
		value := m.renderLine(row)
		if i := y - top; i >= 0 && i < len(stage.rows) {
			value = ansi.Cut(value, 0, left) + stage.rows[i] +
				strings.Repeat(" ", max(0, width-ansi.StringWidth(stage.rows[i]))) +
				ansi.Cut(value, left+width, chrome.width)
		}
		if i := y - panel.y; i >= 0 && i < len(panel.rows) {
			selection := ansi.Truncate(m.renderLine(panel.rows[i]), panel.width, "")
			prefix := ansi.Truncate(value, panel.x, "")
			value = prefix + strings.Repeat(" ", max(0, panel.x-ansi.StringWidth(prefix))) +
				selection + strings.Repeat(" ", max(0, panel.width-ansi.StringWidth(selection)))
		}
		rows[y] = value
	}
	content := strings.Join(rows, "\n")
	if m.ground.noColor {
		return ansi.Strip(content)
	}
	return content
}

func (m *model) narrowSelections(p *passageView) selectionPanel {
	if p.focus != passageShelf || p.terminalDrawer != nil || m.sideDrawn() || m.keysOwner() != keysTenant ||
		m.status.inspection != nil || m.paneModal() {
		return selectionPanel{}
	}
	left, top, width, height := m.stage()
	room := min(compositor.SideColumns, width-4)
	if room < 1 {
		return selectionPanel{}
	}
	section, focused := p.selections(true, room)
	return selectionPanel{left + width - room, top + 1, room, section.lines(height-1, focused)}
}
