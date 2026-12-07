package sessionui

import (
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

type diffBasePicker struct {
	refs  []string
	query string
	at    int
}

func diffBaseLabel(ref string) string {
	switch ref {
	case "":
		return "uncommitted"
	case "automatic":
		return ref
	}
	if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		return "local  " + name
	}
	return "remote  " + strings.TrimPrefix(ref, "refs/remotes/")
}

func (p *diffBasePicker) matches() []string {
	var matches []string
	for _, ref := range p.refs {
		if strings.Contains(strings.ToLower(diffBaseLabel(ref)), strings.ToLower(p.query)) {
			matches = append(matches, ref)
		}
	}
	return matches
}

func (p *diffBasePicker) key(m *checkoutDiff, key tea.KeyPressMsg) tea.Cmd {
	if m.loading {
		return nil
	}
	matches := p.matches()
	switch key.String() {
	case "esc", "ctrl+c":
		m.basePicker, m.notice = nil, ""
	case "up":
		p.at = max(0, p.at-1)
	case "down":
		p.at = max(0, min(len(matches)-1, p.at+1))
	case "enter":
		if len(matches) > 0 {
			return m.fetchBase(matches[p.at], "")
		}
	case "backspace":
		_, n := utf8.DecodeLastRuneInString(p.query)
		p.query, p.at = p.query[:len(p.query)-n], 0
	default:
		if key.Text != "" {
			p.query, p.at = p.query+key.Text, 0
		}
	}
	return nil
}

func (p *diffBasePicker) view(width, height int, notice string) tea.View {
	rows := []string{" compare against · enter select · esc back", " search refs  " + p.query}
	found := p.matches()
	start := max(0, p.at-height+4)
	for i := start; i < len(found) && len(rows) < height-1; i++ {
		mark := "   "
		if i == p.at {
			mark = " > "
		}
		rows = append(rows, mark+displaytext.SingleLine(diffBaseLabel(found[i])))
	}
	if len(found) == 0 {
		rows = append(rows, " no matching branches")
	}
	if notice != "" {
		rows = append(rows, " "+displaytext.SingleLine(notice))
	}
	for i, line := range rows {
		rows[i] = ansi.Truncate(line, width, "")
	}
	view := tea.NewView(strings.Join(rows, "\n"))
	view.AltScreen = true
	view.MouseMode = tea.MouseModeCellMotion
	return view
}
