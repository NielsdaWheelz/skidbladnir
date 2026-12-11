package sessionui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// check projects live inventory onto the focused slot. Only perform sends an effect.
type question struct {
	verb, said  string
	place       foldKind
	slot        *slot
	origin      navBinding
	destructive bool
	check       func(*model) barFacts
	perform     func(*model) tea.Cmd
}

type barFacts struct {
	subject, label, note, why string
	options                   []barOption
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

func (f *barFrame) fieldHits(top int) []fieldHit {
	var hits []fieldHit
	for y, row := range f.lines {
		hits = row.fieldHits(hits, 0, top+y)
	}
	return hits
}

func (m *model) ask(q *question) {
	if m.bar == nil {
		q.place = m.fold.kind
		m.home = nil
		if q.slot != nil {
			q.slot.input.escaped = true
		}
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
	paste, pasted := message.(tea.PasteMsg)
	pointer, mouse := message.(tea.MouseMsg)
	if m.bar == nil || !pressed && !pasted && !mouse {
		return nil, false
	}
	_, clicked := message.(tea.MouseClickMsg)
	if mouse {
		point := pointer.Mouse()
		if point.Button != tea.MouseLeft || point.Mod != 0 {
			return nil, true
		}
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
	f := &m.barFrame
	if mouse {
		painted := m.paintedPointer.field
		if clicked && painted.marker != nil && !m.statusPainted() {
			m.paintedPointer = pointerHit{}
			return observed, true
		}
		if (painted.marker != nil || m.fieldDrag != nil) && m.fieldPointer(pointer, painted, f.fieldHits(m.footer().status)) {
			m.paintedPointer = pointerHit{}
			return observed, true
		}
		if !clicked {
			return observed, true
		}
	}
	if clicked || k == "f2" {
		m.closeBar()
		return observed, false
	}
	if k == "esc" || k == "ctrl+c" {
		if s := q.slot; s != nil && !s.stepped {
			if k == "esc" && s.input.collapse() {
				m.selectField(nil)
				return observed, true
			}
			if k == "ctrl+c" && s.input.clear() {
				s.edited(f.facts.options)
				m.selectField(nil)
				q.said = ""
				return observed, true
			}
		}
		m.closeBar()
		return tea.Batch(observed, m.closeHome(q.origin)), true
	}
	facts := f.facts
	if pasted || !enterKey(k) {
		q.said = ""
		if s := q.slot; s != nil {
			if s.stepped {
				if k == "left" || k == "right" {
					s.cycle(facts.options, k == "left")
				}
				return observed, true
			}
			switch {
			case pasted:
				if s.input.paste(paste.Content) {
					s.edited(facts.options)
					m.selectField(nil)
				}
			case k == "up" || k == "down":
				s.cycle(facts.options, k == "up")
				m.selectField(&s.input)
			default:
				result := s.input.key(tea.Key(key))
				if result.changed {
					s.edited(facts.options)
				}
				return tea.Batch(observed, m.fieldEffect(&s.input, result)), true
			}
		}
		return observed, true
	}
	switch {
	case painted == 0 || painted != m.status.version || !m.statusPainted():
		q.said = "enter ignored · not yet shown"
	case !f.fits:
		q.said = "widen to " + q.verb
	case facts.why != "":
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
