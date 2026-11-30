package sessionui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

type reviewHit struct {
	label   string
	x, y, w int
	kind    string
	item    reviewListItem
	index   int
	row     blockSpan
	mark    *api.ReviewMark
}

func safe(s string) string    { return displaytext.SingleLine(s) }
func inverse(s string) string { return "\x1b[7m" + s + "\x1b[27m" }
func gold(s string) string    { return "\x1b[33m" + s + "\x1b[39m" }
func (m *reader) geometry() (pageWidth, pageHeight, marginWidth int) {
	w, h := max(1, m.width), max(1, m.height-5)
	switch m.panel {
	case "draft", "note", "question", "search":
		if w >= 100 {
			return w * 3 / 5, h, w - w*3/5 - 2
		}
		return w, max(1, h/2), w
	default:
		return w, h, 0
	}
}
func (m *reader) revealCaret() {
	w, h, _ := m.geometry()
	rows := m.book.window(max(1, w-5), m.book.caret, h-1)
	if len(rows) == 0 {
		return
	}
	i := rows.rowOf(m.book.caret)
	lo, hi := rows[max(0, i-h+1)].pos(), rows[i].pos()
	if comparePos(m.book.top, lo) < 0 {
		m.book.top = lo
	} else if comparePos(m.book.top, hi) > 0 {
		m.book.top = hi
	}
}
func sourceLabel(s api.ReviewSource) string {
	switch s.Kind {
	case "item":
		return strings.TrimSpace(s.Provider + " " + s.ItemKind + " · " + s.Turn)
	case "diff":
		return strings.TrimSpace("diff " + s.OldPath + " → " + s.NewPath + " " + s.Hunk)
	case "terminal":
		return "terminal " + s.PaneID + " · " + s.Scope
	case "phoneScreen":
		return "screen text"
	case "aside":
		return "aside answer"
	default:
		return s.Kind
	}
}

func (m *reader) pageLines(width, height int, hits *[]reviewHit) []string {
	b := &m.book
	rows := b.window(max(1, width-5), b.top, height-1)
	result := make([]string, height)
	top := min(rows.rowOf(b.top), max(0, len(rows)-height))
	a, z := b.sorted()
	for y := 0; y < height && top+y < len(rows); y++ {
		row := rows[top+y]
		block := b.page.Blocks[row.block]
		s := block.VisibleText
		number := 0
		if b.mark != nil && row.block < len(b.mark.Snapshot.Parts) {
			p := b.mark.Snapshot.Parts[row.block]
			if p.StartByte-p.WindowStart >= row.start && p.StartByte-p.WindowStart <= row.end {
				number = b.mark.Number
			}
		} else {
			for _, mark := range m.marks {
				for _, part := range mark.Snapshot.Parts {
					if part.StartByte < block.StartByte+row.start || part.StartByte > block.StartByte+row.end {
						continue
					}
					if slices.ContainsFunc(b.addresses(row.block), func(w api.ReviewPart) bool {
						return w.PageID == part.PageID && w.BlockID == part.BlockID
					}) {
						number = mark.Number
						break
					}
				}
				if number != 0 {
					break
				}
			}
		}
		var line strings.Builder
		gutter := "     "
		if number != 0 {
			gutter = fmt.Sprintf("%4s ", "["+strconv.Itoa(number)+"]")
		}
		line.WriteString(gold(ansi.Truncate(gutter, 5, "")))
		x := 0
		cells := b.blockCells(row.block)
		for i := row.start; i < row.end; {
			j := cells.next(i)
			raw, w := displayCell(s[i:j], cells[i], x)
			p := bookPos{row.block, i}
			if comparePos(p, a) >= 0 && comparePos(p, z) < 0 {
				raw = gold(inverse(raw))
			} else if m.focus == "page" && p == b.caret {
				raw = inverse(raw)
			}
			line.WriteString(raw)
			x += w
			i = j
		}
		if m.focus == "page" && b.caret == (bookPos{row.block, row.end}) && row.end == len(s) {
			line.WriteString(inverse(" "))
			x++
		}
		result[y] = line.String()
		if x+5 > width {
			result[y] = ansi.Truncate(result[y], width, "")
		}
		*hits = append(*hits, reviewHit{x: 5, y: y + 2, w: max(1, width-5), kind: "page", row: row})
	}
	if len(rows) == 0 {
		result[0] = "no captured words"
	}
	return result
}

type editorGlyph struct {
	raw  string
	pos  int
	chip *api.ReviewMark
}

func (m *reader) editorGlyphs() ([]editorGlyph, int) {
	var glyphs []editorGlyph
	if m.panel == "draft" {
		pos := 0
		for _, seg := range m.local.Draft.Segments {
			if seg.Reference != nil {
				glyphs = append(glyphs, editorGlyph{fmt.Sprintf("[%d]", seg.Reference.Number), pos, seg.Reference})
				pos++
				continue
			}
			if seg.Text == nil {
				continue
			}
			s := *seg.Text
			for i := 0; i < len(s); {
				j := nextByte(s, i)
				glyphs = append(glyphs, editorGlyph{s[i:j], pos, nil})
				pos++
				i = j
			}
		}
		return append(glyphs, editorGlyph{" ", pos, nil}), m.local.Draft.Caret
	}
	for i := 0; i < len(m.field); {
		j := nextByte(m.field, i)
		glyphs = append(glyphs, editorGlyph{m.field[i:j], i, nil})
		i = j
	}
	return append(glyphs, editorGlyph{" ", len(m.field), nil}), m.fieldCaret
}
func (m *reader) margin(w, h, left, top int, hits *[]reviewHit) []string {
	lines := make([]string, h)
	if h < 1 {
		return lines
	}
	title := map[string]string{"draft": "draft → " + m.dest.label(), "note": "note", "question": m.aside.heading(), "search": "find in capture"}[m.panel]
	lines[0] = gold(ansi.Truncate(safe(title), w, "…"))
	bodyTop := 1
	if m.panel == "question" && h > 3 {
		for _, info := range m.asideContext() {
			for _, line := range strings.Split(ansi.Hardwrap(safe(info), w, true), "\n") {
				if bodyTop >= h-1 {
					break
				}
				lines[bodyTop] = line
				bodyTop++
			}
		}
		if m.aside.turn.Question != "" && bodyTop < h-2 {
			lines[bodyTop] = ansi.Truncate(safe(m.aside.turn.Question), w, "…")
			bodyTop++
		}
		if answer := &m.aside.answer; len(answer.page.Blocks) != 0 && bodyTop < h-1 {
			room := max(1, (h-bodyTop)/2)
			rows := answer.window(w, answer.top, room-1)
			room = min(room, len(rows))
			offset := min(rows.rowOf(answer.top), len(rows)-room)
			answer.top = rows[offset].pos()
			for i := 0; i < room; i++ {
				r := rows[offset+i]
				lines[bodyTop+i] = safe(answer.page.Blocks[0].VisibleText[r.start:r.end])
			}
			bodyTop += room
		}
	}
	glyphs, caret := m.editorGlyphs()
	var body []string
	var spans []reviewHit
	var line strings.Builder
	x, y, cursorLine := 0, 0, 0
	for _, g := range glyphs {
		txt, n := displayCluster(g.raw, x)
		newline := g.raw == "\n" || g.raw == "\r\n"
		if newline {
			txt, n = " ", 1
		}
		if x > 0 && x+n > w {
			body = append(body, line.String())
			line.Reset()
			x, y = 0, y+1
			txt, n = displayCluster(g.raw, 0)
			if newline {
				txt, n = " ", 1
			}
		}
		if g.chip != nil {
			txt = gold(txt)
		}
		if g.pos == caret {
			cursorLine = y
			if m.focus == m.panel {
				txt = inverse(txt)
			}
		}
		spans = append(spans, reviewHit{x: left + x, y: y, w: max(n, 1), kind: "editor", index: g.pos, mark: g.chip})
		line.WriteString(txt)
		x += n
		if newline {
			body = append(body, line.String())
			line.Reset()
			x, y = 0, y+1
		}
	}
	body = append(body, line.String())
	room := max(0, h-bodyTop)
	offset := max(0, cursorLine-room+1)
	for i := 0; i < room && offset+i < len(body); i++ {
		lines[bodyTop+i] = ansi.Truncate(body[offset+i], w, "")
	}
	for _, hit := range spans {
		hit.y -= offset
		if hit.y >= 0 && hit.y < room {
			hit.y += top + bodyTop
			*hits = append(*hits, hit)
		}
	}
	return lines
}
func passageCount(n int) string {
	if n == 1 {
		return "1 passage"
	}
	return fmt.Sprintf("%d passages", n)
}

func (m *reader) resumeLines(width int) []string {
	t := m.sharedTurn
	setup := t.Launch.Setup
	rows := []string{t.Mode + " · " + setup.Profile + " on " + setup.Machine, "can act in " + setup.CWD}
	if t.Input != nil {
		target := t.Input.Target
		rows = append(rows, "destination "+target.Session.Handle()+" · pane "+target.PaneID+" · thread "+target.Thread)
	} else {
		rows = append(rows, "new child · supervisor "+setup.Supervisor.Handle())
	}
	rows = append(rows, "", "saved question", t.Question)
	if t.Input != nil && t.Input.Payload != t.Question {
		rows = append(rows, "", "frozen input", t.Input.Payload)
	}
	var lines []string
	for _, line := range strings.Split(strings.Join(rows, "\n"), "\n") {
		lines = append(lines, strings.Split(ansi.Hardwrap(safe(line), max(1, width), true), "\n")...)
	}
	return lines
}

func (m *reader) scrollResume(step int) {
	last := len(m.resumeLines(m.width)) - max(1, m.height-5)
	m.index = max(0, min(last, m.index+step))
}

func (m *reader) View() tea.View {
	w, h := max(1, m.width), max(5, m.height)
	var hits []reviewHit
	lines := make([]string, h)
	title := "passage review"
	if m.home.Name != "" {
		title += " · " + m.home.label()
	}
	lines[0] = gold(ansi.Truncate(safe(title), w, "…"))
	switch m.panel {
	case "resume":
		lines[1] = "resume saved home action"
		body := m.resumeLines(w)
		top := min(m.index, max(0, len(body)-(h-5)))
		copy(lines[2:h-3], body[top:])
	case "choose", "fold":
		n := len(m.choices)
		heading := m.fieldReturn
		if m.panel == "fold" {
			n = len(m.marks)
			heading = passageCount(n)
		}
		lines[1] = ansi.Truncate(safe(heading), w, "…")
		room := h - 5
		top := max(0, m.index-room+1)
		if m.listTop <= m.index && m.index < m.listTop+room {
			top = m.listTop
		}
		m.listTop = top
		for y := 0; y < room && top+y < n; y++ {
			i := top + y
			value := ""
			if m.panel == "choose" {
				value = m.choices[i].label
			} else {
				mark := m.marks[i]
				value = fmt.Sprintf("[%d] %s · %s", mark.Number, mark.Snapshot.TabLabel, retained(mark).selectedText())
				if mark.Note != "" {
					value += " · " + mark.Note
				}
				if state := m.states[markRef(mark)]; state != "" {
					value += " · " + state
				}
			}
			value = ansi.Truncate(safe(value), w, "…")
			if i == m.index {
				value = inverse(value)
			}
			lines[2+y] = value
			hits = append(hits, reviewHit{x: 0, y: 2 + y, w: w, kind: "list", index: i, item: m.listItem(i)})
		}
		if n == 0 && room > 0 {
			lines[2] = "none kept"
			if m.chooser != nil && m.chooser.deliveryID != "" {
				lines[2] = "reservation unavailable"
			}
		}
	default:
		b := m.book
		label := b.page.TabLabel
		if b.caret.block < len(b.page.Blocks) {
			label += " · " + sourceLabel(b.page.Blocks[b.caret.block].Source)
		}
		if b.page.ClippedBefore {
			label = "earlier output omitted · " + label
		}
		if b.page.ClippedAfter {
			label += " · later output omitted"
		}
		lines[1] = ansi.Truncate(safe(label), w, "…")
		pw, ph, mw := m.geometry()
		page := m.pageLines(pw, ph, &hits)
		copy(lines[2:], page)
		if mw > 0 {
			if w >= 100 {
				anchor := 0
				if m.panel == "question" || m.panel == "note" {
					rows := m.book.window(max(1, pw-5), m.book.top, ph)
					start, _ := m.book.sorted()
					anchor = max(0, min(max(0, ph-7), rows.rowOf(start)-rows.rowOf(m.book.top)))
				}
				margin := m.margin(mw, ph-anchor, pw+2, 2+anchor, &hits)
				for j, s := range margin {
					i := j + anchor
					lines[2+i] = page[i] + strings.Repeat(" ", max(0, pw-ansi.StringWidth(page[i]))) + gold("│ ") + s
				}
			} else {
				copy(lines[2+ph:], m.margin(mw, max(0, h-5-ph), 0, 2+ph, &hits))
			}
		}
	}
	actions := m.actions()
	i := max(0, min(m.control, len(actions)-1))
	var bar strings.Builder
	for j := i; j < len(actions); j++ {
		s := ansi.Truncate(safe(actions[j].label), max(1, w-2), "…")
		size := ansi.StringWidth(s) + 2
		used := ansi.StringWidth(bar.String())
		if used+size > w {
			break
		}
		hit := reviewHit{x: used, y: h - 3, w: size, kind: "action", index: j, label: actions[j].label}
		if j == 0 { // The first action in a nonempty list opens its selected row.
			hit.item = m.listItem(m.index)
		}
		hits = append(hits, hit)
		if j == i && m.focus == "controls" {
			s = inverse(s)
		}
		bar.WriteString(" " + gold(s) + " ")
	}
	lines[h-3] = bar.String()
	help := "arrows move · shift selects · tab actions · esc controls"
	switch m.focus {
	case "resume":
		help = "↑↓ read · tab actions · backspace back"
	case "controls":
		help = "tab / shift-tab choose · enter activate · esc back"
	case "draft", "question", "note":
		help = "esc controls · shift-enter newline"
		modes, busy := m.sendModes()
		if slices.Contains(modes, "direct") {
			if busy {
				help += " · enter steer"
			} else {
				help += " · enter send"
			}
		}
		if slices.Contains(modes, "queue") && busy {
			help += " · tab queue"
		}
	case "choose", "fold":
		help = "↑↓ choose · enter open · tab actions · esc back"
	}
	lines[h-2] = ansi.Truncate(help, w, "…")
	status := cmp.Or(m.notice, m.local.Disposition)
	if m.loading {
		status = "working…"
	}
	lines[h-1] = ansi.Truncate(safe(status), w, "…")
	v := tea.NewView(strings.Join(lines[:min(h, max(1, m.height))], "\n"))
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.OnMouse = func(msg tea.MouseMsg) tea.Cmd { m.hits = hits; return nil }
	return v
}
