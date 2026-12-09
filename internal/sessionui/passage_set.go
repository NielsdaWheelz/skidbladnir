package sessionui

import (
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/charmbracelet/x/ansi"
)

// Source offsets are local to VisibleText. A substitute is one grapheme for an
// entire source range. A mark (start == -1) belongs to the reader.
type setRun struct {
	span
	start, end int
	substitute bool
}

type delimiterPair struct{ open, inside, outside, close int }

type setLine struct {
	origin  int // source position of the physical line, including empty lines
	runs    []setRun
	prefix  string // repeated on every row, including wrapped continuations
	hang    int    // additional indentation on continuations
	tabBase int    // cells before the source column
	prose   bool
	pairs   []delimiterPair
	header  bool
	table   *replyTable
	cells   []tableCell
}

type setRow struct {
	runs   []setRun
	origin int // position for a line with no selectable glyph
}

func markRun(s string) setRun {
	return setRun{span: span{text: s, role: quietRole}, start: -1, end: -1}
}

func plainLines(text string, start int) []setLine {
	var result []setLine
	for {
		raw, rest, more := strings.Cut(text, "\n")
		shown := raw
		if more {
			shown = strings.TrimSuffix(raw, "\r")
		}
		result = append(result, setLine{origin: start, runs: []setRun{{span: span{text: shown}, start: start, end: start + len(shown)}}})
		if !more {
			return result
		}
		start += len(raw) + 1
		text = rest
	}
}

func lines(block api.ReviewBlock) []setLine {
	prose := reply(block)
	if prose && block.StartByte == 0 {
		return markdownLines(block.VisibleText)
	}
	out := plainLines(block.VisibleText, 0)
	for i := range out {
		out[i].prose = isStrip(block) || prose
	}
	return out
}

// Expand only when a selection contains one delimiter and abuts its mate.
// Selecting just the contents deliberately copies the bare contents.
func expandSelection(lines []setLine, start, end int) (int, int) {
	for _, l := range lines {
		for _, c := range l.cells {
			// A complete painted cell includes its authored outer markup.
			if c.first == c.limit || end < c.start || start > c.end {
				continue
			}
			left, right := (setRow{runs: l.runs[c.first:c.limit]}).bounds()
			if start == left && end >= right {
				start = c.start
			}
			if end == right && start <= left {
				end = c.end
			}
		}
		for _, p := range l.pairs {
			if start <= p.open && p.inside <= end && end == p.outside {
				end = p.close
			}
			if start == p.inside && p.outside >= start && end >= p.close {
				start = p.open
			}
		}
	}
	return start, end
}

func setGlyph(text string) (string, int) {
	// An ASCII rune can still start a cluster containing a combining rune.
	if text[0] >= ' ' && text[0] < 127 && (len(text) == 1 || text[1] < 128) {
		return text[:1], 1
	}
	return ansi.FirstGraphemeCluster(text, ansi.GraphemeWidth)
}

type runCursor struct{ run, at int }

func (p runCursor) next(runs []setRun, size int) runCursor {
	p.at += size
	for p.run < len(runs) && p.at == len(runs[p.run].text) {
		p.run++
		p.at = 0
	}
	return p
}

// rows is the single wrap decision. No terminal bytes, including hyperlinks,
// participate. Slicing source runs at the chosen cursor keeps long prose cheap.
func rows(lines []setLine, width int) []setRow {
	var result []setRow
	for _, l := range lines {
		if l.table != nil {
			result = append(result, l.tableRows(width)...)
			continue
		}
		limit := max(1, width)
		if l.prose {
			limit = min(100, limit)
		}
		p := (runCursor{}).next(l.runs, 0)
		first := true
		for first || p.run < len(l.runs) {
			prefix := l.prefix
			if !first {
				prefix += strings.Repeat(" ", l.hang)
			}
			// Even a deeply nested list leaves space for the next glyph.
			prefix = ansi.Truncate(prefix, max(0, limit-2), "")
			x := ansi.StringWidth(prefix)
			row := setRow{origin: l.origin}
			if prefix != "" {
				row.runs = append(row.runs, markRun(prefix))
			}
			first = false
			end, breakAt := p, p
			seenWord, inSpace := false, false
			for end.run < len(l.runs) {
				g, w := setGlyph(l.runs[end.run].text[end.at:])
				space := g == " " || g == "\t"
				if space && seenWord && !inSpace {
					breakAt = end
				}
				w = cellWidth(clusterCell(g, w), max(0, x-l.tabBase))
				if end != p && x+w > limit {
					if breakAt != p {
						end = breakAt
					}
					break
				}
				x += w
				end = end.next(l.runs, len(g))
				seenWord, inSpace = seenWord || !space, space
			}
			for p != end {
				r := l.runs[p.run]
				stop := len(r.text)
				if p.run == end.run {
					stop = end.at
				}
				frag := r.text[p.at:stop]
				if !r.substitute && r.start >= 0 {
					r.start += p.at
					r.end = r.start + len(frag)
				}
				r.text = frag
				row.runs = append(row.runs, r)
				p = p.next(l.runs, len(frag))
			}
			if seenWord {
				for p.run < len(l.runs) {
					c := l.runs[p.run].text[p.at]
					if c != ' ' && c != '\t' {
						break
					}
					p = p.next(l.runs, 1)
				}
			}
			row.expandControls(l.tabBase)
			result = append(result, row)
		}
	}
	return result
}

// A tab's first space addresses the tab. Its alignment padding is a mark.
// Never emit control bytes from the source into the terminal.
func (r *setRow) expandControls(tabBase int) {
	x := 0
	var out []setRun
	for i, s := range r.runs {
		if strings.IndexFunc(s.text, isTerminalControl) < 0 {
			if out != nil {
				out = append(out, s)
			}
			x += ansi.StringWidth(s.text)
			continue
		}
		if out == nil {
			out = append(make([]setRun, 0, len(r.runs)+2), r.runs[:i]...)
		}
		first := 0
		for at := 0; at < len(s.text); {
			raw, w := setGlyph(s.text[at:])
			cell := clusterCell(raw, w)
			if cell == tabCell || cell == controlCell || cell == lineBreak {
				if first < at {
					out = append(out, s.part(first, at))
				}
				v := s.part(at, at+len(raw))
				v.text, w = displayCell(raw, cell, max(0, x-tabBase))
				v.substitute = true
				if cell == tabCell {
					v.text = " "
				}
				out = append(out, v)
				if cell == tabCell && w > 1 {
					out = append(out, markRun(strings.Repeat(" ", w-1)))
				}
				first = at + len(raw)
			}
			x += w
			at += len(raw)
		}
		if first < len(s.text) {
			out = append(out, s.part(first, len(s.text)))
		}
	}
	if out != nil {
		r.runs = out
	}
}

func isTerminalControl(r rune) bool { return r < ' ' || r >= 127 && r <= 159 }

func (s setRun) part(lo, hi int) setRun {
	s.text = s.text[lo:hi]
	if s.start >= 0 && !s.substitute {
		s.end = s.start + hi
		s.start += lo
	}
	return s
}

func (r setRow) cells(yield func(x, width, start, end int, style span) bool) {
	x := 0
	for _, s := range r.runs {
		for at := 0; at < len(s.text); {
			raw, w := setGlyph(s.text[at:])
			v := s.part(at, at+len(raw))
			if !yield(x, w, v.start, v.end, v.span) {
				return
			}
			x += w
			at += len(raw)
		}
	}
}

func (r setRow) byteAt(column int) int {
	found := -1
	r.cells(func(x, w, start, end int, _ span) bool {
		if x <= column && column < x+w {
			found = start
			return false
		}
		return x <= column
	})
	return found
}

func (r setRow) xOf(at int) int {
	found := -1
	r.cells(func(x, _, start, end int, _ span) bool {
		if start >= 0 && at < end {
			found = x
			return false
		}
		return true
	})
	return found
}

func (r setRow) bounds() (int, int) {
	first, last := -1, -1
	for _, s := range r.runs {
		if s.start >= 0 && s.start < s.end {
			if first < 0 {
				first = s.start
			}
			last = s.end
		}
	}
	return first, last
}

func (r setRow) cut(start, end int) line {
	out := make(line, 0, len(r.runs))
	for _, s := range r.runs {
		if s.start < 0 || start >= end || end <= s.start || s.end <= start {
			out = append(out, s.span)
			continue
		}
		lo, hi := 0, len(s.text)
		if !s.substitute {
			lo = max(0, start-s.start)
			hi = min(hi, end-s.start)
		}
		if lo > 0 {
			out = append(out, s.part(0, lo).span)
		}
		v := s.part(lo, hi).span
		v.inverse = true
		out = append(out, v)
		if hi < len(s.text) {
			out = append(out, s.part(hi, len(s.text)).span)
		}
	}
	return out
}
