package sessionui

import (
	"reflect"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type tone uint8

const (
	plain tone = iota
	creating
	destructive
)

// check projects live inventory onto the focused slot. Only perform sends an effect.
type question struct {
	verb, subject, said string
	tone                tone
	place               foldKind
	slots               []slot
	focus               int
	affected            []fleetclient.Reference
	check               func(*model) barFacts
	perform             func(*model) tea.Cmd
}

type barFacts struct {
	subject, label, note, why string
	options                   []barOption
	evidence                  []string // widest first, the last level is required
	ended                     statusResult
}

type barFrame struct {
	question *question
	facts    barFacts
	width    int
	fits     bool
	lines    [3]line
	lips     []fleetclient.Reference
	focused  slot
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

type enterDecision uint8

const (
	ignoreEnter enterDecision = iota
	holdEnter
	unseenEnter
	narrowEnter
	refusedEnter
	admitEnter
)

// A nil frame is a list enter. It shares the latch left by a retired question.
func decideEnter(owns bool, now, until time.Time, frame *barFrame, written uint64, version uint64, refusal string) enterDecision {
	switch {
	case !owns:
		return ignoreEnter
	case now.Before(until):
		return holdEnter
	case frame == nil:
		return admitEnter
	case written != version:
		return unseenEnter
	case !frame.fits:
		return narrowEnter
	case refusal != "":
		return refusedEnter
	default:
		return admitEnter
	}
}

func enterKey(key string) bool { return key == "enter" || key == "shift+enter" }

func (m *model) barInput(message tea.Msg) (tea.Cmd, bool) {
	q := m.bar
	key, pressed := message.(tea.KeyPressMsg)
	paste, pasted := message.(tea.PasteMsg)
	click, clicked := message.(tea.MouseClickMsg)
	if q == nil || !pressed && !pasted && !clicked {
		return nil, false
	}
	k := key.String()
	var observed tea.Cmd
	if m.rail.client != nil && !m.rail.moving {
		observed = m.readRail(nil)
	}
	if q != m.bar || q.place != m.fold.kind || !m.barOwnsKeys() || m.rail.moving || m.height < minimumHeight {
		return observed, true
	}
	if clicked && (click.Button != tea.MouseLeft || m.paintedPointer.target.kind != pointerBarOption) || k == "f2" {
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
	facts := q.check(m)
	if facts.ended != nil {
		m.bar = nil
		m.activationDisarmed = true
		m.status.publish(facts.ended)
		return observed, true
	}
	f := &m.barFrame
	current := f.question == q && m.statusWidth() == f.width && reflect.DeepEqual(facts, f.facts)
	if clicked {
		t := m.paintedPointer.target
		if current && m.navOutput != nil && m.paintedPointer.version == m.status.version &&
			m.statusPainted() && m.screen.at(click.X, click.Y).target == t {
			for _, o := range facts.options {
				if o.key == t.value && o.refusal == "" {
					q.slots[q.focus].choose(o)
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
	var written uint64
	if current && m.navOutput != nil {
		written = m.navOutput.statusFrame.Load()
	}
	switch decideEnter(true, m.now, m.enterUntil, f, written, m.status.version, facts.why) {
	case unseenEnter:
		q.said = "enter ignored · not yet shown"
	case narrowEnter:
		q.said = "widen to " + q.verb
	case refusedEnter:
		q.said = facts.why
	case admitEnter:
		if q.said != "" && len(facts.evidence) > 0 && facts.evidence[len(facts.evidence)-1] != "" {
			// A refusal covered the required evidence. Reveal it before accepting.
			q.said = ""
			break
		}
		m.bar = nil
		m.enterUntil = m.now.Add(enterQuiet)
		return tea.Batch(observed, q.perform(m)), true
	}
	return observed, true
}
