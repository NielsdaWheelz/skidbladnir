package sessionui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
	"github.com/charmbracelet/x/ansi"
)

// A field owns plain text and its process-local editing state. Its owner
// validates whole edits and decides what to do with an accepted change.
type field struct {
	doc           textedit.Doc
	at            textedit.Cursor
	memory        textedit.Memory
	mode          textedit.Mode
	width, scroll int
	accept        func(string) bool
	masked        bool
	format        func(string) string
}

func newField(value string, mode textedit.Mode, accept func(string) bool) field {
	doc := textedit.Plain(value)
	return field{doc: doc, mode: mode, accept: accept, at: textedit.Cursor{Anchor: len(doc), Caret: len(doc)}}
}

func newBarField(value string) *field {
	f := newField(value, textedit.Line, nil)
	f.format = barValue
	return &f
}

func (f *field) edit(message tea.Msg) fieldInput {
	switch msg := message.(type) {
	case tea.KeyPressMsg:
		return f.key(tea.Key(msg))
	case tea.PasteMsg:
		return fieldInput{handled: true, changed: f.paste(msg.Content)}
	}
	return fieldInput{}
}

func (f *field) text() string { return f.doc.String(nil) }

type fieldInput struct {
	handled, changed bool
	copy             string
	edge             int
}

func (f *field) key(key tea.Key) fieldInput {
	if key.Keystroke() == "esc" {
		return fieldInput{handled: f.collapse()}
	}
	memory, result := f.memory.Key(f.mode, f.doc, f.at, func() textedit.Layout { return f.layout(max(1, f.width)) }, key)
	return f.apply(memory, result)
}

func (f *field) paste(value string) bool {
	memory, result := f.memory.Insert(f.mode, f.doc, f.at, textedit.Plain(value))
	return f.apply(memory, result).changed
}

func (f *field) replace(value string) bool {
	if value == "" {
		return f.clear()
	}
	if value == f.text() {
		return false
	}
	// Admit the current document before selecting all of a prefilled field.
	memory, _ := f.memory.Insert(f.mode, f.doc, f.at, nil)
	memory, result := memory.Insert(f.mode, f.doc, textedit.Cursor{Caret: len(f.doc)}, textedit.Plain(value))
	return f.apply(memory, result).changed
}

func (f *field) clear() bool {
	memory, result := f.memory.Clear(f.doc)
	return f.apply(memory, result).changed
}

func (f *field) collapse() bool {
	selected := f.at.Anchor != f.at.Caret
	f.at.Anchor = f.at.Caret
	return selected
}

func (f *field) apply(memory textedit.Memory, result textedit.Result) fieldInput {
	input := fieldInput{handled: true}
	var edit textedit.Edited
	switch result := result.(type) {
	case textedit.Ignored:
		return fieldInput{}
	case textedit.Moved:
		f.memory, f.at = memory, result.To
		return input
	case textedit.Copied:
		if f.masked {
			return input
		}
		f.memory = memory
		input.copy = result.Text.String(nil)
		return input
	case textedit.Edge:
		f.memory, input.edge = memory, -1
		if result.Down {
			input.edge = 1
		}
		return input
	case textedit.Edited:
		edit = result
	case textedit.Cut:
		if f.masked {
			return input
		}
		edit, input.copy = result.Edited, result.Text.String(nil)
	}
	doc := f.doc.Replace(edit.Start, edit.End, edit.Insert)
	if f.accept != nil && !f.accept(doc.String(nil)) {
		return fieldInput{handled: true}
	}
	input.changed = !textedit.Same(f.doc, doc)
	f.doc, f.at, f.memory = doc, edit.To, memory
	return input
}

func (f *field) layout(width int) textedit.Layout {
	cells := make(textedit.Layout, len(f.doc)+1)
	row, col := 0, 0
	for i, atom := range f.doc {
		raw := f.glyph(atom)
		kind := fieldCell(raw)
		if f.mode == textedit.Lines && col > 0 && (col >= width || kind != lineBreak && col+cellWidth(kind, col) > width) {
			row, col = row+1, 0
		}
		cells[i] = textedit.Cell{Row: row, Col: col}
		if f.mode == textedit.Lines && kind == lineBreak {
			row, col = row+1, 0
		} else {
			col += cellWidth(kind, col)
		}
	}
	if f.mode == textedit.Lines && col >= width {
		row, col = row+1, 0
	}
	cells[len(f.doc)] = textedit.Cell{Row: row, Col: col}
	return cells
}

func (f *field) glyph(atom textedit.Atom) string {
	if f.masked {
		return "•"
	}
	text, _ := atom.Text()
	if f.format != nil {
		return f.format(text)
	}
	return text
}

func fieldCell(raw string) byte {
	if raw != "\n" && raw != "\r\n" && raw != "\t" && strings.ContainsFunc(raw, displaytext.IsControl) {
		return controlCell
	}
	return clusterCell(raw, ansi.StringWidth(raw))
}

// fieldMarker accompanies the first span of each visible field row. Its cell
// is relative to the document. The row's terminal origin comes from the frame.
type fieldMarker struct {
	owner                  *field
	focus                  func() bool
	cell                   textedit.Cell
	width, hitWidth, caret int
}

func (f *field) appendRow(prefix line, width int, focused bool, focus func() bool) line {
	if rows := f.paint(width, 1, focused, focus); len(rows) != 0 {
		return append(prefix, rows[0]...)
	}
	return prefix
}

func (f *field) paint(width, rows int, focused bool, focus func() bool) []line {
	if width < 1 || rows < 1 {
		return nil
	}
	f.width = width
	layout := f.layout(width)
	caret := layout[f.at.Caret]
	if f.at.End && f.at.Caret > 0 && layout[f.at.Caret-1].Row < caret.Row {
		caret = layout[f.at.Caret-1]
		raw := f.glyph(f.doc[f.at.Caret-1])
		caret.Col = min(width-1, caret.Col+cellWidth(fieldCell(raw), caret.Col))
	}
	offset := textedit.Cell{}
	if f.mode == textedit.Line {
		f.scroll = min(caret.Col, max(f.scroll, caret.Col-width+1))
		offset.Col = f.scroll
		rows = 1
	} else {
		f.scroll = min(caret.Row, max(f.scroll, caret.Row-rows+1))
		offset.Row = f.scroll
		rows = min(rows, layout[len(f.doc)].Row-offset.Row+1)
	}
	lines := make([]line, rows)
	ends := make([]int, rows)
	for i := range lines {
		lines[i] = line{{}}
	}
	lo, hi := min(f.at.Anchor, f.at.Caret), max(f.at.Anchor, f.at.Caret)
	for i, atom := range f.doc {
		cell := layout[i]
		y, x := cell.Row-offset.Row, cell.Col-offset.Col
		if y < 0 || y >= rows || x < 0 || x >= width {
			continue
		}
		raw := f.glyph(atom)
		kind := fieldCell(raw)
		selected := focused && i >= lo && i < hi
		shown, cells := displayCell(raw, kind, cell.Col)
		if f.mode == textedit.Lines && kind == lineBreak {
			if !selected {
				continue
			}
			shown, cells = " ", 1
		}
		if x+cells > width {
			shown = ansi.Truncate(shown, width-x, "…")
			cells = ansi.StringWidth(shown)
		}
		row := lines[y]
		if gap := x - ends[y]; gap > 0 {
			row = append(row, span{text: strings.Repeat(" ", gap)})
		}
		row = append(row, span{text: shown, inverse: selected, fieldText: true})
		lines[y] = row
		ends[y] = x + cells
	}
	if focused || focus != nil {
		for y, row := range lines {
			column := -1
			if focused && y+offset.Row == caret.Row {
				column = caret.Col - offset.Col
			}
			row[0].field = &fieldMarker{owner: f, focus: focus, cell: textedit.Cell{Row: y + offset.Row, Col: offset.Col},
				width: width, hitWidth: min(width, ends[y]+1), caret: column}
		}
	}
	return lines
}

type fieldHit struct {
	marker *fieldMarker
	x, y   int
}

func (hit fieldHit) contains(x, y int) bool {
	return hit.marker != nil && y == hit.y && x >= hit.x && x < hit.x+hit.marker.hitWidth
}

func (hit fieldHit) same(other fieldHit) bool {
	return other.marker != nil && hit.marker != nil && hit.marker.owner == other.marker.owner &&
		hit.x == other.x && hit.y == other.y && hit.marker.cell == other.marker.cell
}

func (hit fieldHit) press(x, y int, extend bool) {
	marker := hit.marker
	f := marker.owner
	cell := textedit.Cell{Row: marker.cell.Row + y - hit.y, Col: marker.cell.Col + min(marker.width, max(0, x-hit.x))}
	if f.mode == textedit.Line {
		cell.Row = 0
	}
	memory, result := f.memory.Press(f.doc, f.at, f.layout(marker.width), cell, extend)
	f.apply(memory, result)
}

func (row line) fieldHits(hits []fieldHit, x, y int) []fieldHit {
	previous := 0
	for i, part := range row {
		if part.field != nil {
			x += row[previous:i].width()
			hits = append(hits, fieldHit{part.field, x, y})
			previous = i
		}
	}
	return hits
}

func hitField(hits []fieldHit, x, y int) fieldHit {
	for _, hit := range hits {
		if hit.contains(x, y) {
			return hit
		}
	}
	return fieldHit{}
}

func fieldCaretRow(rows []line) int {
	for i, row := range rows {
		for _, span := range row {
			if span.field != nil && span.field.caret >= 0 {
				return i
			}
		}
	}
	return -1
}

func (g *ground) fieldCaret(hits []fieldHit) *tea.Cursor {
	for _, hit := range hits {
		if c := hit.marker.caret; c >= 0 {
			cursor := &tea.Cursor{Position: tea.Position{X: hit.x + c, Y: hit.y}, Shape: tea.CursorBar}
			if !g.noColor {
				cursor.Color = g.pigments[goldRole]
			}
			return cursor
		}
	}
	return nil
}

func (m *model) selectField(f *field) {
	if old := m.selectedField; old != nil && old != f {
		old.collapse()
	}
	m.selectedField = nil
	if f != nil && f.at.Anchor != f.at.Caret {
		m.selectedField = f
		if p := m.chat(); p != nil {
			p.clearSelection()
			p.collapseComposerSelection()
		}
	}
}

func (m *model) fieldEffect(f *field, input fieldInput) tea.Cmd {
	if input.handled {
		m.selectField(f)
	}
	if input.copy != "" {
		return m.status.copy(m.ctx, input.copy, "field")
	}
	return nil
}

func (m *model) activeBrowserField() (*field, func() tea.Cmd) {
	if m.busy || m.bar != nil {
		return nil, nil
	}
	if m.page() == nil {
		if m.view.kind == viewResume && m.savedBrowser.typing {
			return &m.savedBrowser.query, m.savedSearchChanged
		}
		if m.sessionSearch.typing {
			return &m.sessionSearch.input, func() tea.Cmd {
				m.activationDisarmed = false
				m.editSearch(m.sessionSearch.input.text())
				return nil
			}
		}
	}
	if u := m.usagePlace(); u != nil && u.spend && m.spend != nil {
		if editing, ok := m.spend.price.(priceEditing); ok {
			d := editing.draft
			return &d.fields[d.field], d.fieldChanged
		}
	}
	return nil, nil
}

func validAnswerText(value string) bool {
	return len(value) <= api.ReviewTextLimit && !strings.ContainsRune(value, 0)
}

func appendAnswerRows(rows []line, f *field, label string, width, height int, focused bool, focus func() bool) []line {
	prefix, indent := label, ansi.StringWidth(label)
	for _, row := range f.paint(width-indent, height, focused, focus) {
		rows = append(rows, append(line{{text: prefix, role: quietRole}}, row...))
		prefix = strings.Repeat(" ", indent)
	}
	return rows
}
