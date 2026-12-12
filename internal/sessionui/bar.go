package sessionui

import (
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
)

// check projects live inventory onto the focused slot. Only perform sends an effect.
type question struct {
	verb, said  string
	place       questionPlace
	slot        *slot
	slots       []*slot
	origin      navBinding
	destructive bool
	create      *createDraft
	check       func(*model) barFacts
	perform     func(*model) tea.Cmd
	changed     func(*model) tea.Cmd
}

type barFacts struct {
	subject, label, note, why string
	options                   []barOption
	grant                     string
	evidence                  []string // widest first, the last level is required
	ended                     statusResult
	refusalSlot               *slot
	lips                      []browserRowKey
	warning                   bool
}

type barFrame struct {
	facts barFacts
	fits  bool
	lines [3]line
}

type questionPlace interface{ current(*model) bool }

type listQuestion struct{ page *page }

func (o listQuestion) current(m *model) bool {
	return o.page == m.page() && (m.rail.moving || m.keysOwner() == keysList || m.nativeVisit() != nil && m.nav == nil) &&
		(m.chat() == nil || m.chat().diff == nil)
}

type readerQuestion struct {
	reader  *passageView
	shown   shownKey
	epoch   string
	focus   passageFocus
	overlay passageOverlay
	visit   uint64
}

func (o readerQuestion) current(m *model) bool {
	p := o.reader
	return p != nil && m.chat() == p && m.keysOwner() == keysTenant && m.outerFocused() &&
		!m.rail.moving && p.questionVisit == o.visit && m.shown() == o.shown &&
		p.latest.Epoch == o.epoch && p.focus == o.focus && p.activeOverlay() == o.overlay
}

func (m *model) ask(q *question) {
	m.openBar(q, listQuestion{m.page()})
}

func (p *passageView) questionPlace() readerQuestion {
	return readerQuestion{p, p.tenantKey(), p.latest.Epoch, p.focus, p.activeOverlay(), p.questionVisit}
}

func (p *passageView) askInBar(q *question) {
	m := p.browser
	place := p.questionPlace()
	if place.current(m) {
		m.openBar(q, place)
	}
}

func (m *model) openBar(q *question, place questionPlace) {
	if m.bar == nil {
		q.place = place
		if len(q.slots) != 0 {
			q.slot = q.slots[0]
			for _, s := range q.slots {
				s.steps = len(q.slots) > 1
			}
		}
		m.home = nil
		m.fieldDrag = nil
		m.selectField(nil)
		m.touch = touch{}
		m.bar = q
	}
}

func (m *model) closeBar() {
	if m.bar == nil {
		return
	}
	m.fieldDrag = nil
	m.selectField(nil)
	m.bar = nil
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
	// Check custody at dispatch and on the first rail input after an
	// observed raw stage selection. Ordinary edits need no synchronous read.
	if m.rail.client != nil && !m.rail.moving &&
		(m.rail.state.StageKeys || clicked || enterKey(k) || k == "f2" || k == "esc" || k == "ctrl+c") {
		observed = m.readRail(nil)
	}
	m.settleBar()
	q := m.bar
	if q == nil || m.rail.moving || m.rail.state.StageKeys || m.height < minimumHeight {
		return observed, true
	}
	if clicked || k == "f2" || k == "esc" || k == "ctrl+c" {
		m.closeBar()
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
		if len(q.slots) > 1 && (k == "tab" || k == "shift+tab") {
			delta := 1
			if k == "shift+tab" {
				delta = -1
			}
			at := slices.Index(q.slots, q.slot)
			q.slot = q.slots[(at+delta+len(q.slots))%len(q.slots)]
			m.fieldDrag = nil
			m.selectField(nil)
			return observed, true
		}
		edit := q.edit(m, message, facts)
		if q.changed != nil {
			return tea.Batch(observed, edit, q.changed(m)), true
		}
		return tea.Batch(observed, edit), true
	}
	switch {
	case painted == 0 || painted != m.status.version || !m.statusPainted():
		q.said = "enter ignored · not yet shown"
	case !f.fits:
		q.said = "widen to " + q.verb
	case facts.why != "":
		if d := q.create; d != nil && d.setup == nil && d.target != nil && d.focus != d.refusalField {
			d.focusField(d.refusalField)
		} else if s := facts.refusalSlot; s != nil && s != q.slot && slices.Contains(q.slots, s) {
			q.slot = s
			m.fieldDrag = nil
			m.selectField(nil)
		}
		q.said = facts.why
	default:
		if q.said != "" && len(facts.evidence) > 0 && facts.evidence[len(facts.evidence)-1] != "" {
			// A notice covered the required evidence. Reveal it before accepting.
			q.said = ""
			break
		}
		m.closeBar()
		return tea.Batch(observed, q.perform(m)), true
	}
	return observed, true
}
