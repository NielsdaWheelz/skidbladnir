package sessionui

import (
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"
)

type savedPrefix struct {
	name    string
	anchor  *browserRowKey
	choices func(*model) []key
}

func (p *savedPrefix) current(m *model) bool {
	if m.view.kind != viewResume || m.page() != nil || m.bar != nil || m.fold.kind != foldNone ||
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
