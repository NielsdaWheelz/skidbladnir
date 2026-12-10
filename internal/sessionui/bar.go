package sessionui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// check projects live inventory onto the focused slot. Only perform sends an effect.
type question struct {
	verb, said  string
	page        *page
	slot        *slot
	origin      navBinding
	destructive bool
	create      *createDraft
	check       func(*model) barFacts
	perform     func(*model) tea.Cmd
}

type barFacts struct {
	subject, label, note, why string
	options                   []barOption
	grant                     string
	evidence                  []string // widest first, the last level is required
	ended                     statusResult
	lips                      []browserRowKey
	warning                   bool
}

type barFrame struct {
	facts barFacts
	fits  bool
	lines [3]line
}

func (m *model) ask(q *question) {
	if m.bar == nil {
		q.page = m.page()
		m.home = nil
		m.fieldDrag = nil
		m.selectField(nil)
		m.touch = touch{}
		m.bar = q
	}
}

func (m *model) outerFocused() bool {
	if m.rail.client != nil {
		return m.rail.state.Focused
	}
	return !m.blurred && (m.chat() == nil || !m.chat().blurred)
}

const enterQuiet = 750 * time.Millisecond

func enterKey(key string) bool { return key == "enter" || key == "shift+enter" }

func (m *model) barInput(message tea.Msg, painted uint64) (tea.Cmd, bool) {
	key, pressed := message.(tea.KeyPressMsg)
	_, pasted := message.(tea.PasteMsg)
	pointer, mouse := message.(tea.MouseMsg)
	if m.bar == nil || !pressed && !pasted && !mouse {
		return nil, false
	}
	click, clicked := message.(tea.MouseClickMsg)
	if mouse && m.browserFieldPointer(pointer, m.paintedPointer.field) {
		m.paintedPointer = pointerHit{}
		return nil, true
	}
	if mouse && (!clicked || click.Button != tea.MouseLeft) {
		return nil, true
	}
	k := key.String()
	var observed tea.Cmd
	// Synchronous custody matters at dispatch, not for each pure edit.
	if m.rail.client != nil && !m.rail.moving && (clicked || enterKey(k) || k == "f2" || k == "esc" || k == "ctrl+c") {
		observed = m.readRail(nil)
	}
	m.settleBar()
	q := m.bar
	if q == nil || m.rail.moving || m.height < minimumHeight {
		return observed, true
	}
	if clicked || k == "f2" || k == "esc" || k == "ctrl+c" {
		m.bar = nil
		m.fieldDrag = nil
		m.selectField(nil)
		if clicked || k == "f2" {
			return observed, false
		}
		return tea.Batch(observed, m.closeHome(q.origin)), true
	}
	f := &m.barFrame
	facts := f.facts
	if pasted || !enterKey(k) {
		q.said = ""
		if d := q.create; d != nil {
			return tea.Batch(observed, d.edit(m, q, message)), true
		}
		return tea.Batch(observed, q.edit(m, message, facts)), true
	}
	switch {
	case painted == 0 || painted != m.status.version || !m.statusPainted():
		q.said = "enter ignored · not yet shown"
	case !f.fits:
		q.said = "widen to " + q.verb
	case facts.why != "":
		if d := q.create; d != nil && d.setup == nil && d.target != nil && d.focus != d.refusalField {
			d.focusField(d.refusalField)
		}
		q.said = facts.why
	default:
		if q.said != "" && len(facts.evidence) > 0 && facts.evidence[len(facts.evidence)-1] != "" {
			// A notice covered the required evidence. Reveal it before accepting.
			q.said = ""
			break
		}
		m.bar = nil
		return tea.Batch(observed, q.perform(m)), true
	}
	return observed, true
}
