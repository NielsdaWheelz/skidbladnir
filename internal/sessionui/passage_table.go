package sessionui

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
	ext "github.com/yuin/goldmark/extension/ast"
)

type replyTable struct {
	align  []ext.Alignment
	width  []int
	labels []string
}

type tableCell struct {
	first, limit int // run range within the unpadded logical row
	start, end   int // trimmed authored cell, including Markdown delimiters
	width        int
}

func (d *markdownReader) table(node *ext.Table, first setLine, style span) {
	columns := &replyTable{node.Alignments, make([]int, len(node.Alignments)), make([]string, len(node.Alignments))}
	for row := node.FirstChild(); row != nil; row = row.NextSibling() {
		line := first
		header := row == node.FirstChild()
		line.table, line.header, line.origin = columns, header, row.Pos()
		rowEnd := d.lineEnd(row.Pos())
		if !header {
			line.runs = nil
			line.prefix += strings.Repeat(" ", first.hang)
			line.hang = 0
		}
		font := style
		font.bold = header
		for c := row.FirstChild(); c != nil; c = c.NextSibling() {
			i := len(line.cells)
			if i > 0 {
				line.runs = append(line.runs, markRun("  "))
			}
			cell := tableCell{first: len(line.runs), start: rowEnd, end: rowEnd}
			if parts := c.Lines(); parts.Len() > 0 {
				seg := parts.At(0)
				cell.start, cell.end = seg.Start, seg.Stop
			}
			var content setLine
			for n := c.FirstChild(); n != nil; n = n.NextSibling() {
				d.inline(n, font, &content)
			}
			line.pairs = append(line.pairs, content.pairs...)
			line.runs = d.tableRuns(line.runs, content.runs, cell.start)
			cell.limit = len(line.runs)
			var label strings.Builder
			for _, r := range line.runs[cell.first:cell.limit] {
				cell.width += ansi.StringWidth(r.text)
				if header {
					label.WriteString(r.text)
				}
			}
			if header {
				columns.labels[i] = label.String()
			}
			columns.width[i] = max(columns.width[i], cell.width)
			line.cells = append(line.cells, cell)
		}
		d.out = append(d.out, line)
		d.at = rowEnd
		if header {
			d.at = d.lineEnd(d.at) // the Markdown alignment line
		}
	}
}

// tableRuns keeps each rendered pipe bound to its full source escape.
func (d *markdownReader) tableRuns(out, runs []setRun, cellStart int) []setRun {
	visible := setRow{runs: runs}
	visible.expandControls(0)
	for _, run := range visible.runs {
		// Goldmark keeps an escaped pipe in plain text and splits
		// its backslash out of code spans. Both paint one glyph.
		if run.start > cellStart && strings.HasPrefix(run.text, "|") && d.source[run.start-1] == '\\' {
			glyph, _ := setGlyph(run.text)
			pipe := run.part(0, len(glyph))
			pipe.start--
			pipe.substitute = true
			out = append(out, pipe)
			run = run.part(len(glyph), len(run.text))
		}
		for run.start >= 0 && !run.substitute {
			at := strings.Index(run.text, `\|`)
			if at < 0 {
				break
			}
			if at > 0 {
				out = append(out, run.part(0, at))
			}
			glyph, _ := setGlyph(run.text[at+1:])
			after := at + 1 + len(glyph)
			pipe := run.part(at, after)
			pipe.text, pipe.substitute = glyph, true
			out = append(out, pipe)
			run = run.part(after, len(run.text))
		}
		if run.text != "" {
			out = append(out, run)
		}
	}
	return out
}

func (l setLine) tableRows(width int) []setRow {
	total := ansi.StringWidth(l.prefix) + l.hang + 2*(len(l.cells)-1)
	for _, w := range l.table.width {
		total += w
	}
	line := setLine{origin: l.origin, prefix: l.prefix, hang: l.hang}
	if len(l.cells) > 0 {
		line.runs = append(line.runs, l.runs[:l.cells[0].first]...)
	}
	if total > width && l.header {
		// Keep the heading itself selectable, separate from repeated labels.
		line.runs = l.runs
		line.prose = true
		return rows([]setLine{line}, width)
	}
	var out []setRow
	for i, c := range l.cells {
		data := l.runs[c.first:c.limit]
		if total > width {
			line.origin = c.start
			// Stack fields in source order. Labels repeat as reader-owned
			// marks, so dragging across wrapped values still copies source.
			if l.table.labels[i] != "" {
				label := ansi.Truncate(l.table.labels[i], max(1, width/3), "…") + "  "
				line.runs = append(line.runs, markRun(label))
				line.hang += ansi.StringWidth(label)
			}
			line.prose = true
			line.runs = append(line.runs, data...)
			out = append(out, rows([]setLine{line}, width)...)
			line = setLine{prefix: l.prefix}
			continue
		}
		gap := l.table.width[i] - c.width
		lead := 0
		switch l.table.align[i] {
		case ext.AlignRight:
			lead = gap
		case ext.AlignCenter:
			lead = gap / 2
		}
		if lead > 0 {
			line.runs = append(line.runs, markRun(strings.Repeat(" ", lead)))
		}
		line.runs = append(line.runs, data...)
		if i+1 < len(l.cells) {
			line.runs = append(line.runs, markRun(strings.Repeat(" ", gap-lead+2)))
		}
	}
	if total <= width {
		return rows([]setLine{line}, width)
	}
	return out
}
