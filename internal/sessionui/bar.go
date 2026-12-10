package sessionui

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// check projects live inventory onto the focused slot. Only perform sends an effect.
type question struct {
	verb, said string
	place      foldKind
	slot       *slot
	check      func(*model) barFacts
	perform    func(*model) tea.Cmd
}

type barFacts struct {
	subject, label, note, why string
	options                   []barOption
	evidence                  []string // widest first, the last level is required
	ended                     statusResult
}

type barFrame struct {
	facts barFacts
	fits  bool
	lines [3]line
}

func (m *model) ask(q *question) {
	if m.bar == nil {
		q.place = m.fold.kind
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

func (m *model) barOwnsKeys() bool {
	p := m.chat()
	return m.keysOwner() == keysList && m.outerFocused() && m.rail.err == nil &&
		m.status.inspection == nil && m.launchVisit == nil && m.side.popup == popupNone &&
		m.navOpening == nil && m.rail.waitingReader == nil && (p == nil || p.diff == nil)
}

const enterQuiet = 750 * time.Millisecond

func enterKey(key string) bool { return key == "enter" || key == "shift+enter" }

func (m *model) barInput(message tea.Msg) (tea.Cmd, bool) {
	key, pressed := message.(tea.KeyPressMsg)
	paste, pasted := message.(tea.PasteMsg)
	_, mouse := message.(tea.MouseMsg)
	if m.bar == nil || !pressed && !pasted && !mouse {
		return nil, false
	}
	click, clicked := message.(tea.MouseClickMsg)
	if mouse && (!clicked || click.Button != tea.MouseLeft) {
		return nil, true
	}
	k := key.String()
	var observed tea.Cmd
	if m.rail.client != nil && !m.rail.moving {
		observed = m.readRail(nil)
	}
	m.settleBar()
	q := m.bar
	if q == nil || m.rail.moving || m.height < minimumHeight {
		return observed, true
	}
	if clicked && m.paintedPointer.target.kind != pointerBarOption || k == "f2" {
		if _, stage := m.chatMouse.(tea.MouseClickMsg); clicked && stage {
			m.listKeys = false
		}
		m.bar = nil
		return observed, false
	}
	if k == "esc" || k == "ctrl+c" {
		m.bar = nil
		return observed, true
	}
	f := &m.barFrame
	facts := f.facts
	if clicked {
		t := m.paintedPointer.target
		footer := paintedBrowser{lines: f.lines[:], width: m.statusWidth()}
		if m.navOutput != nil && m.paintedPointer.version == m.status.version &&
			m.statusPainted() && footer.at(click.X, click.Y-m.footer().status).target == t {
			for _, o := range facts.options {
				if o.key == t.value && o.refusal == "" {
					q.slot.choose(o)
					q.said = ""
					break
				}
			}
		}
		return observed, true
	}
	if pasted || !enterKey(k) {
		q.said = ""
		if pasted {
			q.edit("", paste.Content, facts)
		} else {
			q.edit(k, key.Text, facts)
		}
		return observed, true
	}
	switch {
	case m.navOutput == nil || !m.statusPainted():
		q.said = "enter ignored · not yet shown"
	case !f.fits:
		q.said = "widen to " + q.verb
	case facts.why != "":
		q.said = facts.why
	default:
		if q.said != "" && len(facts.evidence) > 0 && facts.evidence[len(facts.evidence)-1] != "" {
			// A refusal covered the required evidence. Reveal it before accepting.
			q.said = ""
			break
		}
		m.bar = nil
		return tea.Batch(observed, q.perform(m)), true
	}
	return observed, true
}
