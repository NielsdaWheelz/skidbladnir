package sessionui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

type diffBasePicker struct {
	refs  []string
	query field
	drag  fieldHit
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
		if strings.Contains(strings.ToLower(diffBaseLabel(ref)), strings.ToLower(p.query.text())) {
			matches = append(matches, ref)
		}
	}
	return matches
}

func (p *diffBasePicker) key(m *checkoutDiff, key tea.KeyPressMsg) tea.Cmd {
	if m.loading {
		return nil
	}
	if input := p.query.key(tea.Key(key)); input.handled {
		if input.changed {
			p.at = 0
		}
		if m.owner != nil {
			return m.owner.browser.fieldEffect(&p.query, input)
		}
		if p.query.at.Anchor != p.query.at.Caret {
			m.book.anchor, m.copied = m.book.caret, ""
		}
		if input.copy != "" {
			return m.status.copy(m.ctx, input.copy, "field")
		}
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
			return m.fetchBase(matches[p.at], "")
		}
	}
	return nil
}

func (p *diffBasePicker) bounds(m *checkoutDiff) (first, end int) {
	first, end = m.bodyBounds()
	if m.owner != nil {
		first++ // query above branch choices
	}
	return first, end
}

func (p *diffBasePicker) paint(m *checkoutDiff, rows []string) []fieldHit {
	first, end := p.bounds(m)
	found := p.matches()
	if m.owner == nil {
		rows[0] = " compare against"
	} else {
		rows[0] = ""
		rows[pageTitle] = m.ground.renderLine(pageHeading("compare against", p.at, len(found), m.width))
	}
	const prefix = " search refs  "
	var hits []fieldHit
	for _, row := range p.query.paint(m.width-ansi.StringWidth(prefix), 1, !m.loading, nil) {
		row = append(line{{text: prefix}}, row...)
		rows[first-1] = m.ground.renderLine(row)
		hits = row.fieldHits(hits, 0, first-1)
	}
	start := max(0, p.at-(end-first)+1)
	for y := first; y < end && start+y-first < len(found); y++ {
		i := start + y - first
		mark := "   "
		if i == p.at {
			mark = " › "
		}
		rows[y] = mark + displaytext.SingleLine(diffBaseLabel(found[i]))
	}
	if len(found) == 0 && first < end {
		rows[first] = " no matching branches"
	}
	return hits
}

func (p *diffBasePicker) pointer(m *checkoutDiff, message tea.MouseMsg, hits []fieldHit) tea.Cmd {
	if m.basePicker != p || m.loading || m.windowStatus().inspection != nil {
		p.drag = fieldHit{}
		return nil
	}
	point := message.Mouse()
	hit := hitField(hits, point.X, point.Y)
	if m.owner != nil {
		m.owner.browser.fieldPointer(message, hit, hits)
		return nil
	}
	if point.Button != tea.MouseLeft || point.Mod != 0 {
		return nil
	}
	switch message.(type) {
	case tea.MouseClickMsg:
		p.drag = hit
		if hit.marker != nil {
			hit.press(point.X, point.Y, false)
			m.book.anchor, m.copied = m.book.caret, ""
		}
	case tea.MouseMotionMsg, tea.MouseReleaseMsg:
		if p.drag.marker != nil && len(hits) != 0 && p.drag.marker.owner == hits[0].marker.owner {
			hits[0].press(point.X, point.Y, true)
		}
		if _, released := message.(tea.MouseReleaseMsg); released {
			p.drag = fieldHit{}
		}
	}
	return nil
}
