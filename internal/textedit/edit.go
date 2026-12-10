package textedit

import (
	"slices"

	tea "charm.land/bubbletea/v2"
)

// Memory is one field's editing memory, local to this process. It is a value:
// no method changes the Memory it was given or shares a writable array with
// it, so an owner that refuses a result keeps its old Memory intact.
type Memory struct {
	// The newest result left base with base[start:end] replaced by put.
	// Keeping the splice, not its doc, spares a copy of the draft per key.
	base       Doc
	start, end int
	put        Doc
	// undo holds splices and redo their inverses: undoing or redoing applies
	// the inverse of one stack's top and pushes it onto the other.
	undo, redo []splice
	slot       Doc // the kill slot
	run        run
	column     int
}

// splice is one undo step: inserted replaced removed at start, and the cursor
// went from before to after.
type splice struct {
	start             int
	removed, inserted Doc
	before, after     Cursor
}

// run is what the newest result was, for the operations that join it.
type run int

const (
	noRun run = iota
	typedRun
	spacedRun // typing that ended with a space
	backspaceRun
	killRun
	verticalRun
)

const depth = 100

// Result is what an operation asks of its owner. It is sealed.
type Result interface{ result() }

type (
	Ignored struct{} // not the field's key: the owner handles it
	Moved   struct{ To Cursor }
	// Edited replaces doc[Start:End] with Insert, a minimal splice, and moves
	// the cursor to To, which need not sit at Start+len(Insert).
	Edited struct {
		Start, End int
		Insert     Doc
		To         Cursor
	}
	Cut struct { // an edit that also puts Text on the clipboard
		Edited
		Text Doc
	}
	Copied struct{ Text Doc }
	Edge   struct{ Down bool } // vertical motion past either end of Lines
)

func (Ignored) result() {}
func (Moved) result()   {}
func (Edited) result()  {}
func (Copied) result()  {}
func (Edge) result()    {}

// Fresh reports whether d is the doc this memory's newest result left, so
// that the owner's selection and the memory's steps still describe it. A
// zero Memory is fresh only for an empty doc.
func (m Memory) Fresh(d Doc) bool {
	n := m.start + len(m.put)
	return len(d) == len(m.base)-(m.end-m.start)+len(m.put) &&
		Same(d[:m.start], m.base[:m.start]) && Same(d[m.start:n], m.put) && Same(d[n:], m.base[m.end:])
}

// Key applies one key press. It returns Ignored, and m unchanged, exactly
// when Claims refuses k, so an owner may route on Claims alone. layout is
// called only for row motion, row kills and vertical motion; a Line is one
// row and may pass nil.
func (m Memory) Key(mode Mode, d Doc, at Cursor, layout func() Layout, k tea.Key) (Memory, Result) {
	in, extend, ok := parse(mode, k)
	if !ok {
		return m, Ignored{}
	}
	m, at = m.begin(d, at)
	lo, hi := min(at.Caret, at.Anchor), max(at.Caret, at.Anchor)
	if mode == Line {
		layout = func() Layout { // one row
			l := make(Layout, len(d)+1)
			for i := range l {
				l[i].Col = i
			}
			return l
		}
	}
	switch in {
	case typing:
		return m.insert(mode, d, at, Plain(k.Text), true)
	case newline:
		return m.insert(mode, d, at, Doc{{g: "\n"}}, true)
	case undo, redo:
		from, to := &m.undo, &m.redo
		if in == redo {
			from, to = to, from
		}
		if len(*from) == 0 {
			return m.moved(at)
		}
		t := (*from)[len(*from)-1]
		s := splice{t.start, t.inserted, t.removed, t.after, t.before}
		*from, *to = (*from)[:len(*from)-1], append(slices.Clip(*to), s)
		m.run = noRun
		return m.leave(d, s.start, s.start+len(s.removed), s.inserted, s.after)
	case copySelection, cutSelection:
		if lo == hi {
			return m.moved(at)
		}
		if in == copySelection {
			m.run = noRun
			return m, Copied{Text: d[lo:hi:hi]}
		}
		next, e := m.edit(d, at, lo, hi, nil, false, noRun)
		return next, Cut{Edited: e, Text: d[lo:hi:hi]}
	case yank:
		if len(m.slot) == 0 {
			return m.moved(at)
		}
		return m.edit(d, at, lo, hi, m.slot, false, noRun)
	case deleteBack, deleteForward, killWordBack, killWordForward, killSpaceBack, killRowStart, killRowEnd:
		// A delete takes the selection, or the caret to where its key reaches.
		start, end := lo, hi
		switch {
		case lo < hi:
		case in == deleteBack:
			start = max(lo-1, 0)
		case in == deleteForward:
			end = min(lo+1, len(d))
		case in == killWordBack:
			start = wordBack(d, lo)
		case in == killWordForward:
			end = wordForward(d, lo)
		case in == killSpaceBack: // skip space, then everything else
			for start > 0 && classOf(d[start-1]) == space {
				start--
			}
			for start > 0 && classOf(d[start-1]) != space {
				start--
			}
		case in == killRowStart:
			l := layout()
			s, _ := row(l, cellIndex(at))
			if start = min(place(d, l, s, 0).Caret, lo); start == lo && s > 0 {
				start = place(d, l, s-1, 0).Caret // a row start reaches the row above's
			}
		default:
			l := layout()
			_, e := row(l, cellIndex(at))
			if end, _ = endOfRow(d, e); end == lo && lo < len(d) {
				_, e = row(l, e+1) // a row end reaches the next row's, newline included
				if end, _ = endOfRow(d, e); end == lo {
					end++ // a row that holds only a break goes whole
				}
			}
		}
		switch {
		case start == end:
			return m.moved(at)
		case in == deleteBack && lo == hi:
			return m.edit(d, at, start, end, nil, m.run == backspaceRun, backspaceRun)
		case in == deleteBack || in == deleteForward:
			return m.edit(d, at, start, end, nil, false, noRun)
		}
		// Right after another kill, a backward kill prepends to the slot and
		// a forward one appends.
		slot := slices.Clone(d[start:end])
		switch {
		case m.run == killRun && (in == killWordForward || in == killRowEnd):
			slot = slices.Concat(m.slot, slot)
		case m.run == killRun:
			slot = slices.Concat(slot, m.slot)
		}
		m, e := m.edit(d, at, start, end, nil, false, killRun)
		m.slot = slot
		return m, e
	}
	return m.motion(in, extend, d, at, layout)
}

// Insert replaces the selection with text, a paste or text the owner typed,
// as one undo step; empty text changes nothing. A Line turns breaks into
// spaces; Lines turns CR LF and a lone CR into LF.
func (m Memory) Insert(mode Mode, d Doc, at Cursor, text Doc) (Memory, Result) {
	m, at = m.begin(d, at)
	return m.insert(mode, d, at, text, false)
}

// Replace applies an explicit range as one undoable change. Owners use it
// for edits that name a position independently of the current selection.
func (m Memory) Replace(d Doc, at Cursor, start, end int, insert Doc) (Memory, Edited) {
	m, at = m.begin(d, at)
	return m.edit(d, at, start, end, insert, false, noRun)
}

// Clear empties d as one undoable edit. Undo restores it with the caret at
// its end.
func (m Memory) Clear(d Doc) (Memory, Result) {
	end := Cursor{Caret: len(d), Anchor: len(d)}
	m, _ = m.begin(d, end)
	if len(d) == 0 {
		return m.moved(end)
	}
	return m.edit(d, end, 0, len(d), nil, false, noRun)
}

// begin starts a claimed operation. A doc this memory did not leave was
// changed by another writer, and the steps, run, column and selection all
// describe a doc that is gone: dropping them keeps undo from splicing over
// atoms it never saw. The kill slot holds text, not positions, and stays.
func (m Memory) begin(d Doc, at Cursor) (Memory, Cursor) {
	if !m.Fresh(d) {
		m, at = Memory{slot: m.slot}, Cursor{Caret: at.Caret, Anchor: at.Caret}
	}
	// The core never sets End at 0 or after a break; an owner that moved the
	// caret itself may still hold one.
	at.End = at.End && at.Caret > 0 && !isNewline(d[at.Caret-1])
	m.base, m.start, m.end, m.put = d, 0, 0, nil
	return m, at
}

func (m Memory) moved(to Cursor) (Memory, Result) {
	m.run = noRun
	return m, Moved{To: to}
}

// edit replaces d[start:end] with insert, widened to whole clusters, as a new
// undo step, or with join folds it into the newest step if the two touch.
func (m Memory) edit(d Doc, at Cursor, start, end int, insert Doc, join bool, r run) (Memory, Edited) {
	start, end, insert, caret := cluster(d, start, end, insert)
	to := Cursor{Caret: caret, Anchor: caret}
	s := splice{start, slices.Clone(d[start:end]), insert, at, to}
	n := len(m.undo)
	// A join folds s into the run's own step, the newest, when the two touch;
	// d is that step's after-state.
	if join && start <= m.undo[n-1].start+len(m.undo[n-1].inserted) && end >= m.undo[n-1].start {
		t := m.undo[n-1]
		lo, hi := min(t.start, start), max(t.start+len(t.inserted), end)
		s.start, s.before = lo, t.before
		s.removed = slices.Concat(d[lo:t.start], t.removed, d[t.start+len(t.inserted):hi])
		s.inserted = slices.Concat(d[lo:start], insert, d[end:hi])
		n--
	}
	m.undo = append(slices.Clip(m.undo[max(0, n-depth+1):n]), s)
	m.redo, m.run = nil, r
	return m.leave(d, start, end, insert, to)
}

// leave returns the edit of d[start:end] to insert without the atoms it
// would replace with equal ones, and remembers the doc it leaves. Clip keeps
// a trimmed Insert from appending over a step's atoms.
func (m Memory) leave(d Doc, start, end int, insert Doc, to Cursor) (Memory, Edited) {
	for start < end && len(insert) > 0 && Same(d[start:start+1], insert[:1]) {
		start, insert = start+1, insert[1:]
	}
	for start < end && len(insert) > 0 && Same(d[end-1:end], insert[len(insert)-1:]) {
		end, insert = end-1, insert[:len(insert)-1]
	}
	insert = slices.Clip(insert)
	m.base, m.start, m.end, m.put = d, start, end, insert
	return m, Edited{Start: start, End: end, Insert: insert, To: to}
}

// insert replaces the selection with text. Typing joins the open typing run,
// except that a non-space after a typed space starts a new step. A Line has
// no breaks, and Lines spells each as LF, as the composer always has.
func (m Memory) insert(mode Mode, d Doc, at Cursor, text Doc, typed bool) (Memory, Result) {
	if len(text) == 0 {
		return m.moved(at)
	}
	brk := Atom{g: [...]string{Line: " ", Lines: "\n"}[mode]}
	text = slices.Clone(text)
	for i, a := range text {
		switch a.g {
		case "\r", "\n", "\r\n":
			text[i] = brk
		}
	}
	lo, hi := min(at.Caret, at.Anchor), max(at.Caret, at.Anchor)
	if !typed {
		return m.edit(d, at, lo, hi, text, false, noRun)
	}
	r := typedRun
	if classOf(text[len(text)-1]) == space {
		r = spacedRun
	}
	join := lo == hi && (m.run == typedRun || m.run == spacedRun && classOf(text[0]) == space)
	return m.edit(d, at, lo, hi, text, join, r)
}
