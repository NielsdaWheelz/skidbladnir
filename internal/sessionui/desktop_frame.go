package sessionui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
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
		mouse.Y >= stage.top && mouse.Y < stage.top+stage.height
	switch input.(type) {
	case tea.MouseWheelMsg:
		// A resize can move the list under a wheel before the next frame flushes.
		// Both frames must give this physical cell to the same surface.
		p := m.chat()
		left, top, _, _ := m.stage()
		current := p != nil && m.inStage(mouse.X, mouse.Y)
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

func (m *model) stageContent(chrome paintedBrowser, stage stagePaint) string {
	rows := make([]string, len(chrome.lines))
	left, top, width, _ := m.stage()
	for y, row := range chrome.lines {
		value := m.renderLine(row)
		if i := y - top; i >= 0 && i < len(stage.rows) {
			value = ansi.Cut(value, 0, left) + stage.rows[i] +
				strings.Repeat(" ", max(0, width-ansi.StringWidth(stage.rows[i]))) +
				ansi.Cut(value, left+width, chrome.width)
		}
		rows[y] = value
	}
	content := strings.Join(rows, "\n")
	if m.ground.noColor {
		return ansi.Strip(content)
	}
	return content
}
