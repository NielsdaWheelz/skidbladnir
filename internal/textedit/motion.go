package textedit

import (
	"math"
	"unicode"
	"unicode/utf8"
)

// Cursor is a caret and its selection's anchor; Anchor == Caret selects
// nothing. At a soft wrap one position has two places, and End puts the caret
// at the end of the upper row instead of the start of the lower. Only the
// core sets End, and never at 0.
type Cursor struct {
	Caret, Anchor int
	End           bool
}

// Cell is a position's place on screen.
type Cell struct{ Row, Col int }

// Layout is the owner's: one cell for each position 0 through len(doc). Rows
// ascend, each starts at column 0, and columns never fall within a row. A
// position at a soft wrap takes the lower row's first cell, and a break's
// cell lies on the row it ends. A break or the end may sit alone on a row, as
// the composer puts either after a full row. The positions around an atom
// that paints nothing, such as the composer's space after a full row, share a
// cell; a press, vertical motion and a row start land on the last of them.
type Layout []Cell

type class int

// Space and punctuation sort below words: word motion skips both.
const (
	space class = iota
	punct
	word
	chip
)

func classOf(a Atom) class {
	if a.chip != nil {
		return chip
	}
	r, _ := utf8.DecodeRuneInString(a.g)
	switch {
	case unicode.IsSpace(r):
		return space
	case r == '_' || unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsDigit(r):
		return word
	}
	return punct
}

// isNewline reports a break as the composer paints one. A lone CR is a
// control glyph, not a break.
func isNewline(a Atom) bool { return a.g == "\n" || a.g == "\r\n" }

// wordBack skips space and punctuation, then one chip or one run of words.
func wordBack(d Doc, i int) int {
	for i > 0 && classOf(d[i-1]) < word {
		i--
	}
	if i > 0 && classOf(d[i-1]) == chip {
		return i - 1
	}
	for i > 0 && classOf(d[i-1]) == word {
		i--
	}
	return i
}

func wordForward(d Doc, i int) int {
	for i < len(d) && classOf(d[i]) < word {
		i++
	}
	if i < len(d) && classOf(d[i]) == chip {
		return i + 1
	}
	for i < len(d) && classOf(d[i]) == word {
		i++
	}
	return i
}

// cellIndex is the index whose cell holds c's row: at a soft wrap's End, the
// upper row's last atom.
func cellIndex(c Cursor) int {
	if c.End {
		return c.Caret - 1
	}
	return c.Caret
}

// row returns the first and last index whose cell shares index i's row.
func row(l Layout, i int) (int, int) {
	s, e := i, i
	for s > 0 && l[s-1].Row == l[i].Row {
		s--
	}
	for e < len(l)-1 && l[e+1].Row == l[i].Row {
		e++
	}
	return s, e
}

// endOfRow returns the end of the row whose last index is e: the doc's end, the
// newline that breaks the row, or past a soft-wrapped row's last atom, which
// only End reaches.
func endOfRow(d Doc, e int) (end int, soft bool) {
	if e == len(d) || isNewline(d[e]) {
		return e, false
	}
	return e + 1, true
}

// place returns the last position on index i's row whose cell is at or before
// col, or the row's end when col is past a soft row's last atom. At column 0
// it is the row's start.
func place(d Doc, l Layout, i, col int) Cursor {
	s, e := row(l, i)
	if end, soft := endOfRow(d, e); soft && col > l[e].Col {
		return Cursor{Caret: end, End: true}
	}
	for s < e && l[s+1].Col <= col {
		s++
	}
	return Cursor{Caret: s}
}

// Press puts the caret at cell c of l, or with extend moves the caret and
// keeps the anchor. Above the first row is 0, below the last is the end, and
// past a row's end is that end. l is d's own layout, built when the press
// arrives: one painted for an older doc may not fit d.
func (m Memory) Press(d Doc, at Cursor, l Layout, c Cell, extend bool) (Memory, Result) {
	m, at = m.begin(d, at)
	to := Cursor{Caret: len(d)}
	switch {
	case c.Row < l[0].Row:
		to.Caret = 0
	case c.Row <= l[len(d)].Row:
		i := 0
		for l[i].Row < c.Row {
			i++
		}
		to = place(d, l, i, c.Col)
	}
	to.Anchor = to.Caret
	if extend {
		to.Anchor = at.Anchor
	}
	return m.moved(to)
}

// motion applies a motion. Without shift, a selection first collapses to the
// edge the motion heads toward, and left or right stop there. Only a bare
// caret moving up from 0 or down from the end's own place meets the owner's
// Edge: an End caret at len(d) still has the end's row below it.
func (m Memory) motion(in intent, extend bool, d Doc, at Cursor, layout func() Layout) (Memory, Result) {
	vertical := m.run == verticalRun
	m.run = noRun
	from := at
	switch lo, hi := min(at.Caret, at.Anchor), max(at.Caret, at.Anchor); {
	case extend:
	case lo < hi:
		from = Cursor{Caret: lo}
		if in == right || in == wordRight || in == rowEnd || in == down {
			from.Caret = hi
		}
		from.End = from.Caret == at.Caret && at.End
		if in == left || in == right {
			from.Anchor = from.Caret
			return m, Moved{To: from}
		}
	case in == up && at.Caret == 0, in == down && at.Caret == len(d) && !at.End:
		return m, Edge{Down: in == down}
	}
	var to Cursor
	switch in {
	case left:
		to.Caret = max(from.Caret-1, 0)
	case right:
		to.Caret = min(from.Caret+1, len(d))
	case wordLeft:
		to.Caret = wordBack(d, from.Caret)
	case wordRight:
		to.Caret = wordForward(d, from.Caret)
	case rowStart: // never past the caret, which may sit on a shared cell
		to.Caret = min(place(d, layout(), cellIndex(from), 0).Caret, from.Caret)
	case rowEnd:
		_, e := row(layout(), cellIndex(from))
		to.Caret, to.End = endOfRow(d, e)
	case up, down:
		l := layout()
		i := cellIndex(from)
		s, e := row(l, i)
		if !vertical {
			m.column = l[i].Col
			if from.End {
				m.column = math.MaxInt // whichever row's end
			}
		}
		m.run = verticalRun
		switch {
		case in == up && s == 0:
		case in == up:
			to = place(d, l, s-1, m.column)
		case e == len(d):
			to.Caret = len(d)
		default:
			to = place(d, l, e+1, m.column)
		}
	}
	to.Anchor = to.Caret
	if extend {
		to.Anchor = at.Anchor
	}
	return m, Moved{To: to}
}
