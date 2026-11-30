package sessionui

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m *reader) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case reviewReply:
		cmd = msg(m)
		if m.refreshPassages && !m.loading {
			cmd = tea.Batch(cmd, m.readCollection(false))
		}
	case asideUpdate:
		cmd = m.acceptAside(msg)
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		w, _, _ := m.geometry()
		if rows := m.book.window(max(1, w-5), m.book.top, 0); len(rows) != 0 {
			m.book.top = rows[0].pos()
		}
		m.drag = false
		m.pressed = nil
	case tea.BlurMsg:
		m.drag = false
		m.pressed = nil
	case tea.KeyPressMsg:
		cmd = m.key(msg)
	case tea.PasteMsg:
		if !m.focus.onActions && (!m.loading || m.focus.panel == draftPanel || m.focus.panel == questionPanel) {
			m.typeText(msg.Content)
		}
	case tea.MouseMsg:
		cmd = m.mouse(msg)
	}
	return m, cmd
}
func (m *reader) typeText(s string) {
	switch m.focus.panel {
	case draftPanel:
		m.updateDraft(m.local.Draft.Caret, m.local.Draft.Caret, textSegment(s))
	case notePanel, questionPanel, searchPanel:
		m.editField(m.field[:m.fieldCaret]+s+m.field[m.fieldCaret:], m.fieldCaret+len(s))
	}
}
func (m *reader) key(k tea.KeyPressMsg) tea.Cmd {
	name := k.String()
	if name == "ctrl+c" {
		return tea.Quit
	}
	editable := m.focus == draftPanel.body() || m.focus == questionPanel.body()
	newline := name == "shift+enter" || name == "alt+enter"
	if m.loading && (!editable || strings.Contains(name, "enter") && !newline || strings.Contains(name, "tab") || strings.Contains(name, "esc")) {
		return nil
	}
	if m.focus.panel == choosePanel && m.chooser != nil && (name == "esc" || name == "backspace") {
		return m.back()
	}
	if m.focus.onActions {
		a := m.actions()
		if len(a) == 0 {
			return nil
		}
		m.control = min(m.control, len(a)-1)
		switch name {
		case "tab", "right", "down":
			m.control = (m.control + 1) % len(a)
		case "shift+tab", "left", "up":
			m.control = (m.control + len(a) - 1) % len(a)
		case "enter":
			return a[m.control].run()
		case "esc":
			m.focus.onActions, m.control = false, 0
		case "q":
			return tea.Quit
		}
		return nil
	}
	if name == "tab" || name == "shift+tab" || name == "esc" {
		if name == "tab" {
			modes, busy := m.sendModes()
			nonempty := m.focus.panel == draftPanel && len(m.local.Draft.Segments) > 0 ||
				m.focus.panel == questionPanel && m.field != "" || m.focus.panel == notePanel && m.mark != nil
			if nonempty && busy && slices.Contains(modes, "queue") {
				return m.focusedSend("queue")
			}
		}
		m.focus.onActions, m.control = true, 0
		return nil
	}
	switch m.focus.panel {
	case resumePanel:
		switch name {
		case "up", "k":
			m.scrollResume(-1)
		case "down", "j":
			m.scrollResume(1)
		case "pgup":
			m.scrollResume(-max(1, m.height-5))
		case "pgdown":
			m.scrollResume(max(1, m.height-5))
		case "q", "backspace":
			return m.back()
		}
	case choosePanel, foldPanel:
		n := len(m.choices)
		if m.focus.panel == foldPanel {
			n = len(m.marks)
		}
		switch name {
		case "up", "k":
			m.index = max(0, m.index-1)
		case "down", "j":
			m.index = min(max(0, n-1), m.index+1)
		case "enter":
			return m.openSelected()
		case "backspace":
			return m.back()
		}
	case draftPanel, notePanel, questionPanel, searchPanel:
		if name == "ctrl+enter" || name == "super+enter" {
			return m.focusedSend("direct")
		}
		if name == "shift+enter" || name == "alt+enter" {
			m.typeText("\n")
			return nil
		}
		if name == "enter" {
			if m.focus.panel == searchPanel {
				return m.find()
			}
			return m.focusedSend("direct")
		}
		if m.focus.panel == draftPanel {
			d := m.local
			p := d.Draft.Caret
			switch name {
			case "left":
				d.Draft.Caret = max(0, p-1)
			case "right":
				d.Draft.Caret = min(draftSize(d.Draft.Segments), p+1)
			case "home":
				d.Draft.Caret = 0
			case "end":
				d.Draft.Caret = draftSize(d.Draft.Segments)
			case "backspace":
				if p > 0 {
					m.updateDraft(p-1, p)
				}
				return nil
			case "delete":
				if p < draftSize(d.Draft.Segments) {
					m.updateDraft(p, p+1)
				}
				return nil
			default:
				if k.Text != "" {
					m.typeText(k.Text)
				}
				return nil
			}
			m.save(d)
			return nil
		}
		p := m.fieldCaret
		switch name {
		case "left":
			m.editField(m.field, prevByte(m.field, p))
		case "right":
			m.editField(m.field, nextByte(m.field, p))
		case "home":
			m.editField(m.field, 0)
		case "end":
			m.editField(m.field, len(m.field))
		case "backspace":
			start := prevByte(m.field, p)
			m.editField(m.field[:start]+m.field[p:], start)
		case "delete":
			m.editField(m.field[:p]+m.field[nextByte(m.field, p):], p)
		default:
			if k.Text != "" {
				m.typeText(k.Text)
			}
		}
	case pagePanel:
		b := &m.book
		switch name {
		case "q", "backspace":
			return m.back()
		case "c":
			return tea.SetClipboard(b.selectedText())
		case "Q":
			return m.beginPassage("quote")
		case "n":
			return m.beginPassage("note")
		case "a":
			return m.beginPassage("ask")
		case "d":
			m.focus = draftPanel.body()
			return m.inspect()
		case "f":
			m.focus, m.index = foldPanel.body(), 0
			return m.inspect()
		case "/":
			m.focus, m.field, m.fieldCaret = searchPanel.body(), "", 0
			return nil
		case "N":
			m.field = m.search
			return m.find()
		}
		extend := strings.HasPrefix(name, "shift+")
		m.moveRead(strings.TrimPrefix(name, "shift+"), extend)
	}
	return nil
}
func (m *reader) moveRead(name string, extend bool) {
	b := &m.book
	if len(b.page.Blocks) == 0 {
		return
	}
	p := b.caret
	s := b.page.Blocks[p.block].VisibleText
	w, h, _ := m.geometry()
	rows := b.window(max(1, w-5), p, h)
	i := rows.rowOf(p)
	switch name {
	case "left", "h":
		if p.offset > 0 {
			p.offset = b.blockCells(p.block).previous(p.offset)
		} else if p.block > 0 {
			p.block--
			p.offset = len(b.page.Blocks[p.block].VisibleText)
		}
	case "right", "l":
		if p.offset < len(s) {
			p.offset = b.blockCells(p.block).next(p.offset)
		} else if p.block+1 < len(b.page.Blocks) {
			p.block++
			p.offset = 0
		}
	case "home":
		p.offset = rows[i].start
	case "end":
		p.offset = rows[i].end
	case "up", "k", "down", "j", "pgup", "pgdown":
		step := 1
		if name == "pgup" || name == "pgdown" {
			step = h
		}
		if name == "up" || name == "k" || name == "pgup" {
			step = -step
		}
		r := rows[i]
		x := 0
		cells := b.blockCells(p.block)
		for n := r.start; n < p.offset; n = cells.next(n) {
			x += cellWidth(cells[n], x)
		}
		p = b.atX(rows[max(0, min(len(rows)-1, i+step))], x)
	default:
		return
	}
	b.caret = p
	if !extend {
		b.anchor = p
	}
	m.mark = nil
	m.revealCaret()
}
func (m *reader) mouse(msg tea.MouseMsg) tea.Cmd {
	e := msg.Mouse()
	pressed := m.pressed
	switch msg.(type) {
	case tea.MouseClickMsg, tea.MouseReleaseMsg:
		m.pressed = nil
	}
	if wheel, ok := msg.(tea.MouseWheelMsg); ok {
		direction := 1
		if wheel.Button == tea.MouseWheelUp {
			direction = -1
		}
		if m.focus.panel == resumePanel {
			m.scrollResume(direction * 3)
			return nil
		}
		if m.focus.panel == choosePanel || m.focus.panel == foldPanel {
			n := len(m.choices)
			if m.focus.panel == foldPanel {
				n = len(m.marks)
			}
			m.index = max(0, min(n-1, m.index+direction*3))
			return nil
		}
		w, h, margin := m.geometry()
		if margin > 0 && m.focus.panel == questionPanel && (m.width >= 100 && e.X > w || m.width < 100 && e.Y >= 2+h) {
			answer := &m.aside.answer
			if rows := answer.window(margin, answer.top, 3); len(rows) > 0 {
				answer.top = rows[max(0, min(len(rows)-1, rows.rowOf(answer.top)+direction*3))].pos()
			}
			return nil
		}
		rows := m.book.window(max(1, w-5), m.book.top, h+3)
		if len(rows) != 0 {
			i := max(0, min(max(0, len(rows)-h), rows.rowOf(m.book.top)+direction*3))
			m.book.top = rows[i].pos()
		}
		return nil
	}
	for _, h := range m.hits {
		if e.Y != h.y || e.X < h.x || e.X >= h.x+h.w {
			continue
		}
		if h.kind == "page" && m.paintedReadingID != m.readingID {
			// An unchanged render can keep the old frame's mouse handler.
			if _, press := msg.(tea.MouseClickMsg); press && e.Button == tea.MouseLeft && !m.loading {
				return tea.ClearScreen
			}
			break
		}
		switch msg.(type) {
		case tea.MouseClickMsg:
			if e.Button != tea.MouseLeft || m.loading && (h.kind != "editor" || m.focus.panel != questionPanel) {
				return nil
			}
			if h.kind == "action" {
				m.pressed = &h
				return nil
			}
			if h.kind == "page" {
				m.focus = pagePanel.body()
				p := m.book.atX(h.row, e.X-h.x)
				m.book.anchor, m.book.caret, m.dragStart = p, p, p
				m.drag = true
				m.mark = nil
			}
			if h.kind == "editor" {
				m.focus.onActions = false
				if m.focus.panel == draftPanel {
					if h.mark != nil {
						m.openMark(*h.mark, true)
					} else {
						d := m.local
						d.Draft.Caret = h.index
						m.save(d)
					}
				} else {
					m.editField(m.field, h.index)
				}
			}
			if h.kind == "list" {
				if h.index != m.listTop+e.Y-2 || e.Y >= m.height-3 || e.X >= m.width || m.listItem(h.index) != h.item {
					m.notice = listingChanged
					return tea.ClearScreen
				}
				m.index = h.index
				return m.openSelected()
			}
		case tea.MouseReleaseMsg:
			if e.Button != tea.MouseLeft {
				return nil
			}
			if h.kind == "action" && !m.loading && !m.drag && pressed != nil && pressed.action.label == h.action.label {
				var current readerAction
				if actions := m.actions(); h.index < len(actions) {
					current = actions[h.index]
				}
				if pressed.action.operand != h.action.operand || h.action.operand != current.operand {
					m.notice = cmp.Or(pressed.action.operand, h.action.operand, current.operand).changedNotice()
					return tea.ClearScreen
				}
				if current.label == h.action.label {
					m.control = h.index
					return current.run()
				}
			}
			if m.drag && h.kind == "page" {
				m.dragTo(h, e.X)
			}
			m.drag = false
		case tea.MouseMotionMsg:
			if m.drag && h.kind == "page" {
				m.dragTo(h, e.X)
			}
		}
		return nil
	}
	if _, ok := msg.(tea.MouseReleaseMsg); ok {
		m.drag = false
	}
	return nil
}
func (m *reader) dragTo(h reviewHit, x int) {
	p := m.book.atX(h.row, x-h.x)
	a, z := m.dragStart, p
	if comparePos(a, z) <= 0 {
		z.offset = nextByte(m.book.page.Blocks[z.block].VisibleText, z.offset)
	} else {
		a.offset = nextByte(m.book.page.Blocks[a.block].VisibleText, a.offset)
	}
	m.book.anchor, m.book.caret = a, z
}
