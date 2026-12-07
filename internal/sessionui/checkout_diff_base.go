package sessionui

import (
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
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
		m.basePicker = nil
	case "up":
		p.at = max(0, p.at-1)
	case "down":
		p.at = max(0, min(len(matches)-1, p.at+1))
	case "enter":
		if len(matches) > 0 {
			m.windowStatus().begin()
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

func (p *diffBasePicker) paint(rows []string) {
	height := len(rows)
	rows[0], rows[1] = " compare against", " search refs  "+p.query
	rows[height-1] = " enter select · esc back"
	limit := height - 2
	found := p.matches()
	start := max(0, p.at-(limit-2)+1)
	for y := 2; y < limit && start+y-2 < len(found); y++ {
		i := start + y - 2
		mark := "   "
		if i == p.at {
			mark = " > "
		}
		rows[y] = mark + displaytext.SingleLine(diffBaseLabel(found[i]))
	}
	if len(found) == 0 {
		rows[2] = " no matching branches"
	}
}
