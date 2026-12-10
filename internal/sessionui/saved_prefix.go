package sessionui

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
)

type savedPrefix struct {
	name    string
	anchor  *browserRowKey
	choices func(*model) []key
}

func (p *savedPrefix) current(m *model) bool {
	if p.anchor == nil && m.view.kind != viewResume || m.page() != nil || m.bar != nil ||
		m.keysOwner() != keysList || !m.outerFocused() {
		return false
	}
	if p.anchor != nil {
		return m.selectedEntry() != nil && m.selectedEntry().key == *p.anchor
	}
	return true
}

func (m *model) savedPrefixInput(message tea.Msg) (tea.Cmd, bool) {
	p := m.savedBrowser.prefix
	if p == nil {
		return nil, false
	}
	switch msg := message.(type) {
	case tea.BlurMsg, tea.MouseClickMsg:
		m.savedBrowser.prefix = nil
	case tea.PasteMsg:
		m.savedBrowser.prefix = nil
		return nil, true
	case tea.KeyPressMsg:
		active := p.current(m)
		m.savedBrowser.prefix = nil
		if active && !msg.IsRepeat {
			for _, entry := range p.choices(m) {
				if slices.Contains(entry.keys, msg.String()) {
					return m.press(entry), true
				}
			}
		}
		return nil, true
	}
	return nil, false
}

func (m *model) openSavedFilters() tea.Cmd {
	m.savedBrowser.prefix = &savedPrefix{name: "f", choices: func(m *model) []key {
		keys := []key{{keys: []string{"c"}, show: "c", label: "closed", act: func(m *model) tea.Cmd {
			return m.setHistoryFilter(m.savedBrowser.shelf, !m.savedBrowser.closedOnly)
		}}}
		for i, shelf := range []string{"recent", "snoozed", "archived", "settled"} {
			k := strconv.Itoa(i + 1)
			keys = append(keys, key{keys: []string{k}, show: k, label: savedShelfLabel(shelf), act: func(m *model) tea.Cmd {
				return m.setHistoryFilter(shelf, m.savedBrowser.closedOnly)
			}})
		}
		return keys
	}}
	return nil
}

func (m *model) openSavedActionPrefix(p *conversationPicker, name string) tea.Cmd {
	m.savedBrowser.prefix = &savedPrefix{name: name, anchor: &p.anchor, choices: func(m *model) []key {
		if !m.savedDetailCurrent(p) {
			return nil
		}
		var keys []key
		for _, option := range m.savedOptions(p) {
			if len(option.keys) != 0 {
				keys = append(keys, option.key)
			}
		}
		return keys
	}}
	return nil
}

func (m *model) savedDetailCurrent(p *conversationPicker) bool {
	if p == nil || m.savedBrowser.detail != p || m.page() != nil || !m.outerFocused() || m.rail.moving || m.keysOwner() != keysList {
		return false
	}
	row := m.selectedEntry()
	return row != nil && row.key == p.anchor &&
		(p.live == nil || row.owner != nil && slices.Contains(row.owner.Session.LiveTargets, *p.live))
}

func (m *model) savedDetailInput(message tea.Msg) bool {
	p := m.savedBrowser.detail
	if p == nil || m.bar != nil || p.search == nil && !p.planning && (p.lifecycle == nil || !p.lifecycle.busy || p.lifecycle.change != nil) {
		return false
	}
	switch msg := message.(type) {
	case tea.BlurMsg, tea.MouseClickMsg:
		p.stop()
		m.savedBrowser.detail = nil
	case tea.KeyPressMsg:
		switch msg.String() {
		case "esc", "ctrl+c", "f2":
			m.closeSavedDetail(p)
		}
		return msg.String() != "f2"
	case tea.PasteMsg:
		return true
	}
	return false
}

func (m *model) askSavedResume(p *conversationPicker) tea.Cmd {
	if p.target == nil {
		return nil
	}
	target := *p.target
	verb := "resume"
	if target.row.Archived {
		verb = "restore"
	}
	q := &question{verb: verb}
	q.check = func(m *model) barFacts {
		current := m.currentSaved(target)
		if !m.savedDetailCurrent(p) || current == nil || !savedDeleteSame(target.row, current.row) {
			return barFacts{ended: statusFailure{"saved conversation changed · choose it again"}}
		}
		if why := cmp.Or(p.host.refusal(m), m.savedScopeProblem(target.scope)); why != "" {
			return barFacts{ended: statusFailure{why}}
		}
		return barFacts{subject: target.title() + " on " + target.scope.machine,
			evidence: []string{"last active " + savedActivity(target.row.UpdatedAt) + " · #" + shortID(target.row.Conversation.Thread)}}
	}
	q.perform = func(m *model) tea.Cmd {
		p.screen = verb
		return m.checkSavedWriter(p)
	}
	m.ask(q)
	return nil
}

func (m *model) askSavedWake(p *conversationPicker, send func(*model, string) tea.Cmd) tea.Cmd {
	slot := &slot{kind: textSlot, label: "local time", placeholder: "yyyy-mm-dd hh:mm"}
	q := &question{verb: "snooze", slot: slot}
	var until string
	q.check = func(m *model) barFacts {
		if !m.savedDetailCurrent(p) {
			return barFacts{ended: statusFailure{"saved selection changed"}}
		}
		facts := barFacts{subject: "conversation"}
		if len(p.selected) != 0 {
			facts.subject = strconv.Itoa(len(p.selected)) + " conversations"
		} else if p.target != nil {
			facts.subject = p.target.title()
		}
		at, err := time.ParseInLocation("2006-01-02 15:04", slot.text(), time.Local)
		if err != nil || !at.After(time.Now()) {
			facts.why = "enter a future local date and time"
		} else {
			until = at.Format(time.RFC3339)
		}
		return facts
	}
	q.perform = func(m *model) tea.Cmd { return send(m, until) }
	m.ask(q)
	return nil
}
