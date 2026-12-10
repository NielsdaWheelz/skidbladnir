package sessionui

import (
	"reflect"
	"slices"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

// A code quote picks whole logical lines of one file in a read-only reader and
// holds the note beside them. The source verifies the lines and returns the
// chip; the hosting conversation alone can put it in a composer. Capture is a
// read: it changes no draft and reaches no provider.
type codeQuote struct {
	composer codeComposer         // the host composer these lines were picked for
	draft    []api.ReviewSegment  // its contents when the selection began
	anchor   bookPos              // first byte of the line picked first; block -1 while none can be picked
	caret    bookPos              // first byte of the moving line
	drag     bool                 // the pointer is extending the lines
	noting   bool                 // the note field holds the keys
	note     field                // the note
	sent     *api.ReviewCodeQuote // awaiting the source
}

// codeComposer names one composer of one live session: its draft or its
// separate note. A chip enters only the composer its lines were picked for.
type codeComposer struct {
	target   api.ReviewTarget
	epoch    string
	editor   string
	revision int64
	caret    int
	note     bool
	followUp bool
}

func (c codeComposer) name() string {
	if c.note {
		return "note"
	}
	return "draft"
}

// codeMark shows a note beneath the lines of a captured or saved quote.
type codeMark struct {
	id         string
	start, end bookPos // first bytes of the first and last line
	label      string
	note       string
}

// codeQuoteResult is a source's answer to a quote request: the chip of a
// capture, or the current lines of a saved one.
type codeQuoteResult struct {
	statusOperation
	view    *checkoutDiff
	request api.ReviewPageRequest
	page    api.ReviewPage
	err     error
}

type screenLine struct {
	span     blockSpan // a text row, or the row a note line hangs beneath
	text     string    // a saved note
	editor   line      // the editable note's painted spans
	inserted bool
	field    bool // the note's caret is visible on this row
}

// codeLine returns the logical line holding byte at: its first byte and the end
// of its text before the line break. The break belongs to the line it ends.
func codeLine(text string, at int) (int, int) {
	start := strings.LastIndexByte(text[:at], '\n') + 1
	if end := strings.IndexByte(text[at:], '\n'); end >= 0 {
		return start, at + end
	}
	return start, len(text)
}

// sameCodeFile reports whether two blocks show one file. The hunks of a patch
// differ only in their position.
func sameCodeFile(a, b api.ReviewSource) bool {
	a.Hunk, a.OldStart, a.OldCount, a.NewStart, a.NewCount = "", 0, 0, 0, 0
	b.Hunk, b.OldStart, b.OldCount, b.NewStart, b.NewCount = "", 0, 0, 0, 0
	return a == b
}

// codeLines lists the first bytes of a block's whole source lines. A window
// edge can cut a line and patch framing is not source: neither may anchor.
func (m *checkoutDiff) codeLines(n int) []int {
	if lines, known := m.codeRows[n]; known {
		return lines
	}
	page := m.book.page
	block := page.Blocks[n]
	var lines []int
	if m.saved == nil && page.CodeRevision != "" {
		workspace := m.workspace
		if workspace == "" {
			workspace = m.request.WorkspaceCWD
		}
		cut := block.MoreInItem || n == len(page.Blocks)-1 && (page.ClippedAfter || m.request.Kind != "edits" && page.NewerCursor != "")
		lines = review.CodeLineBytes(block, workspace, cut)
	}
	if m.codeRows == nil {
		m.codeRows = make(map[int][]int)
	}
	m.codeRows[n] = lines
	return lines
}

func (m *checkoutDiff) canQuote() bool {
	return m.saved == nil && m.book.page.CodeRevision != "" &&
		slices.ContainsFunc(m.book.page.Blocks, func(block api.ReviewBlock) bool { return block.CodeIndex > 0 })
}

// codeLineNear returns the source line at pos, else the nearest one in the direction of step.
func (m *checkoutDiff) codeLineNear(pos bookPos, step int) (bookPos, bool) {
	for n := pos.block; n >= 0 && n < len(m.book.page.Blocks); n += step {
		lines := m.codeLines(n)
		at := 0
		if step < 0 {
			at = len(lines) - 1
		}
		if n == pos.block {
			at = sort.SearchInts(lines, pos.offset)
			if step < 0 && (at == len(lines) || lines[at] > pos.offset) {
				at--
			}
		}
		if at >= 0 && at < len(lines) {
			return bookPos{n, lines[at]}, true
		}
	}
	return bookPos{}, false
}

// locate finds the displayed line of a source byte of the page's revision.
func (m *checkoutDiff) locate(point api.ReviewCodePoint) (bookPos, bool) {
	for n, block := range m.book.page.Blocks {
		if at := point.Byte - block.StartByte; point.Block > 0 && block.CodeIndex == point.Block && at >= 0 && at < len(block.VisibleText) {
			start, _ := codeLine(block.VisibleText, at)
			return bookPos{n, start}, true
		}
	}
	return bookPos{}, false
}

// source is the request that produced the displayed book.
func (m *checkoutDiff) source() api.ReviewPageRequest {
	request := m.request
	request.Cursor = m.cursor
	if request.Kind == "edits" {
		request.Latest = m.cursor == ""
	}
	return request
}

// ask sends a quote request to a source. The host receives the answer.
func (m *checkoutDiff) ask(request api.ReviewPageRequest) tea.Cmd {
	operation := m.windowStatus().begin()
	return func() tea.Msg {
		page, err := m.read(request)
		return codeQuoteResult{statusOperation: operation, view: m, request: request, page: page, err: err}
	}
}

// mark places a chip's note beneath its lines when this reader shows the read
// the chip names, at the chip's revision. The chip carries that read itself, so
// one captured on another device is marked like one captured here.
func (m *checkoutDiff) mark(chip *api.ReviewComment, label string) {
	origin, shown := chip.Source.Code, m.source()
	if origin == nil || chip.Revision != m.book.page.CodeRevision ||
		slices.ContainsFunc(m.marks, func(mark codeMark) bool { return mark.id == chip.ID }) ||
		!reflect.DeepEqual(origin.Request(shown.Target, shown.Epoch, shown.Conversation), shown) {
		return
	}
	start, first := m.locate(origin.Start)
	end, last := m.locate(origin.End)
	if first && last {
		m.marks = append(m.marks, codeMark{id: chip.ID, start: start, end: end, label: label, note: chip.Comment})
	}
}

// lines returns the first and last picked line in reading order.
func (q *codeQuote) lines() (bookPos, bookPos) {
	if comparePos(q.anchor, q.caret) > 0 {
		return q.caret, q.anchor
	}
	return q.anchor, q.caret
}

// startQuote picks whole lines for the host composer: the pointer selection
// narrowed to its source lines, else the first source line on screen.
func (m *checkoutDiff) startQuote(composer codeComposer, note string) {
	blocks := m.book.page.Blocks
	if m.loading || m.saved != nil {
		return
	}
	if !m.canQuote() {
		m.windowStatus().fail("this source cannot anchor quoted lines")
		return
	}
	first := m.book.top
	last := bookPos{len(blocks) - 1, len(blocks[len(blocks)-1].VisibleText)}
	picked := false
	if m.copied != "" {
		for span := range m.book.selected {
			if !picked {
				first = bookPos{span.block, span.start}
			}
			last, picked = bookPos{span.block, span.end - 1}, true
		}
	}
	first.offset, _ = codeLine(blocks[first.block].VisibleText, first.offset)
	lo, found := m.codeLineNear(first, 1)
	hi := lo
	if picked {
		var ends bool
		hi, ends = m.codeLineNear(last, -1)
		found = found && ends && comparePos(lo, hi) <= 0
	}
	switch {
	case !found:
		m.windowStatus().fail("no source lines here to add")
		return
	case !sameCodeFile(blocks[lo.block].Source, blocks[hi.block].Source):
		m.windowStatus().fail("a quote covers one file · select lines of one file")
		return
	}
	m.quote = &codeQuote{composer: composer, anchor: lo, caret: hi,
		note: newField(note, textedit.Lines, func(value string) bool {
			return api.ValidPromptString(value) && api.PromptTextLength(value) <= 16000
		})}
	m.copied, m.drag = "", false
	m.windowStatus().begin()
	m.reveal()
}

// requote keeps the note when the lines beneath it were replaced.
func (m *checkoutDiff) requote() {
	q := m.quote
	if q == nil {
		return
	}
	q.noting, q.sent, q.drag = false, nil, false
	q.anchor = bookPos{block: -1}
	if line, found := m.codeLineNear(bookPos{}, 1); found {
		q.anchor = line
	}
	q.caret = q.anchor
	m.windowStatus().fail("the source changed · select the lines again")
}

func (m *checkoutDiff) quoteKey(key tea.KeyPressMsg) tea.Cmd {
	q := m.quote
	if q.sent != nil {
		if key.String() == "esc" {
			q.sent = nil
		}
		return nil
	}

	if key.String() == "ctrl+c" {
		switch {
		case q.noting && len(q.note.doc) != 0:
			q.note.clear()
			if m.owner != nil {
				m.owner.browser.selectField(nil)
			}
			m.windowStatus().publish(statusReceipt{"cleared · cmd+z restores"})
			m.reveal()
		case len(q.note.doc) != 0:
			m.windowStatus().publish(statusReceipt{"esc closes"})
		default:
			m.quote = nil
		}
		return nil
	}

	if q.noting {
		result := q.note.key(tea.Key(key))
		if result.handled {
			m.reveal()
			if m.owner != nil {
				return m.owner.browser.fieldEffect(&q.note, result)
			}
			if result.copy != "" {
				return m.windowStatus().copy(m.ctx, result.copy, "quote note")
			}
			return nil
		}
		switch key.String() {
		case "esc":
			q.noting = false
			if m.owner != nil {
				m.owner.browser.selectField(nil)
			}
		case "enter":
			return m.sendQuote()
		}
		return nil
	}
	switch key.String() {
	case "esc", "q":
		m.quote = nil
	case "enter":
		if q.caret.block >= 0 {
			q.noting = true
			m.reveal()
		}
	case "up", "down", "shift+up", "shift+down":
		blocks := m.book.page.Blocks
		step := 1
		if strings.HasSuffix(key.String(), "up") {
			step = -1
		}
		extend := strings.HasPrefix(key.String(), "shift+")
		var next bookPos
		var found bool
		if q.caret.block >= 0 {
			next, found = m.codeLineNear(bookPos{q.caret.block, q.caret.offset + step}, step)
		} else if next, found = m.codeLineNear(bookPos{}, 1); found {
			q.anchor, extend = next, false // nothing was picked yet: take the first line loaded since
		}
		switch {
		case !found:
			if step > 0 && !m.loading && m.request.Kind != "edits" && m.book.page.NewerCursor != "" {
				return m.fetch(m.book.page.NewerCursor)
			}
		case extend && !sameCodeFile(blocks[q.anchor.block].Source, blocks[next.block].Source):
			m.windowStatus().fail("a quote covers one file")
		default:
			q.caret = next
			if !extend {
				q.anchor = next
			}
			m.reveal()
		}
	}
	return nil
}

func (m *checkoutDiff) quotePointer(message tea.MouseMsg) {
	q := m.quote
	if q.noting && q.sent == nil && m.owner != nil {
		mouse := message.Mouse()
		m.owner.browser.fieldPointer(message, hitField(m.quoteHits, mouse.X, mouse.Y), m.quoteHits)
		return
	}
	if q.noting || q.sent != nil || len(m.rows) == 0 {
		return
	}
	row, exact := m.rowAt(message.Mouse().Y)
	blocks := m.book.page.Blocks
	start, _ := codeLine(blocks[row.block].VisibleText, row.start)
	line := bookPos{row.block, start}
	_, source := slices.BinarySearch(m.codeLines(row.block), start)
	switch event := message.(type) {
	case tea.MouseClickMsg:
		if event.Button == tea.MouseLeft && exact && source {
			q.anchor, q.caret, q.drag = line, line, true

		}
	case tea.MouseMotionMsg:
		if q.drag && source && sameCodeFile(blocks[q.anchor.block].Source, blocks[line.block].Source) {
			q.caret = line
		}
	case tea.MouseReleaseMsg:
		q.drag = false
	}
}

// sendQuote asks the source to verify the picked lines at the displayed
// revision. Each endpoint is the first byte of a grapheme inside its line.
func (m *checkoutDiff) sendQuote() tea.Cmd {
	q := m.quote
	blocks := m.book.page.Blocks
	lo, hi := q.lines()
	_, first := slices.BinarySearch(m.codeLines(lo.block), lo.offset)
	_, last := slices.BinarySearch(m.codeLines(hi.block), hi.offset)
	if !first || !last || !sameCodeFile(blocks[lo.block].Source, blocks[hi.block].Source) {
		q.noting = false
		m.windowStatus().fail("select whole source lines of one file")
		return nil
	}
	a, z := blocks[lo.block], blocks[hi.block]
	_, end := codeLine(z.VisibleText, hi.offset)
	size := 0
	for n := lo.block; n <= hi.block; n++ {
		from, to := 0, len(blocks[n].VisibleText)
		if n == lo.block {
			from = lo.offset
		}
		if n == hi.block {
			to = end
		}
		size += api.PromptTextLength(blocks[n].VisibleText[from:to]) + 1
	}
	note := strings.TrimSpace(q.note.text())
	switch {
	case size-1 > 32000: // the source's bound on an excerpt
		q.noting = false
		m.windowStatus().fail("select fewer lines · a quote holds at most 32,000 characters")
		return nil
	case note == "":
		m.windowStatus().fail("write a note for these lines")
		return nil
	}
	q.sent = &api.ReviewCodeQuote{ID: newUUID(), Revision: m.book.page.CodeRevision, Comment: note,
		Start: api.ReviewCodePoint{Block: a.CodeIndex, Byte: a.StartByte + lo.offset},
		End:   api.ReviewCodePoint{Block: z.CodeIndex, Byte: z.StartByte + hi.offset}}
	request := m.source()
	request.CodeQuote = q.sent
	return m.ask(request)
}

// verifiedQuote accepts only the answer to the request asked: a valid chip that
// names this very read and these two points, whose saved rows begin and end
// with the complete lines picked here.
func (m *checkoutDiff) verifiedQuote(chip api.ReviewComment, asked api.ReviewPageRequest) bool {
	sent, origin := asked.CodeQuote, chip.Source.Code
	asked.CodeQuote = nil
	lo, hi := m.quote.lines()
	shown := func(pos bookPos) string {
		text := m.book.page.Blocks[pos.block].VisibleText
		_, end := codeLine(text, pos.offset)
		return text[pos.offset:end]
	}
	rows := strings.Split(chip.Excerpt, "\n")
	return chip.Valid() && chip.ID == sent.ID && chip.Revision == sent.Revision && chip.Comment == sent.Comment &&
		origin != nil && origin.Start == sent.Start && origin.End == sent.End &&
		reflect.DeepEqual(origin.Request(asked.Target, asked.Epoch, asked.Conversation), asked) &&
		rows[0] == shown(lo) && rows[len(rows)-1] == shown(hi)
}

// screen lists the text rows from the top with each note beneath its lines.
func (m *checkoutDiff) screen() []screenLine {
	if len(m.book.page.Blocks) == 0 {
		return nil
	}
	start, end := m.bodyBounds()
	width, room := max(1, m.width-2), max(1, end-start)
	window := m.book.window(width, m.book.top, room)
	var out []screenLine
	note := func(row blockSpan, label, text string) {
		for i, wrappedRow := range wrapped(label+text, max(1, m.width-6)) {
			lead := "  ╰ "
			if i > 0 {
				lead = "    "
			}
			if len(out) < room {
				out = append(out, screenLine{span: row, inserted: true, text: lead + m.ground.renderLine(line{{text: wrappedRow, role: faintRole}})})
			}
		}
	}
	for _, row := range window[window.rowOf(m.book.top):] {
		if len(out) >= room {
			break
		}
		out = append(out, screenLine{span: row})
		start, end := codeLine(m.book.page.Blocks[row.block].VisibleText, row.start)
		if m.book.blockRows(width, row.block).before(end) != row.start {
			continue // the logical line continues on the next row
		}
		line := bookPos{row.block, start}
		for _, mark := range m.marks {
			if mark.end == line {
				note(row, mark.label+" · ", mark.note)
			}
		}
		if q := m.quote; q != nil && q.caret.block >= 0 {
			if _, last := q.lines(); last == line && q.noting {
				for _, painted := range appendAnswerRows(nil, &q.note, "  ╰ note · ", m.width, room-len(out), true, nil) {
					hasCaret := slices.ContainsFunc(painted, func(part span) bool { return part.field != nil && part.field.caret >= 0 })
					out = append(out, screenLine{span: row, inserted: true, editor: painted, field: hasCaret})
				}
			} else if last == line && len(q.note.doc) != 0 {
				note(row, "note kept · ", q.note.text())
			}
		}
	}
	return out
}

// rowAt returns the text row painted on screen line y, else the nearest one above it.
func (m *checkoutDiff) rowAt(y int) (blockSpan, bool) {
	if len(m.rows) == 0 {
		return blockSpan{}, false
	}
	start, _ := m.bodyBounds()
	y -= start
	at := max(0, sort.SearchInts(m.rowsY, y+1)-1)
	return m.rows[at], m.rowsY[at] == y
}

// reveal scrolls until the moving line, or the open note field beneath the last line, is on screen.
func (m *checkoutDiff) reveal() {
	q := m.quote
	if q == nil || q.caret.block < 0 {
		return
	}
	width := max(1, m.width-2)
	line := q.caret
	if q.noting {
		_, line = q.lines()
	}
	target := bookPos{line.block, m.book.blockRows(width, line.block).before(line.offset)}
	if comparePos(target, m.book.top) < 0 {
		m.book.top = target
	}
	for range max(1, m.height-3) {
		seen, field := false, !q.noting
		for _, shown := range m.screen() {
			seen = seen || !shown.inserted && shown.span.pos() == target
			field = field || shown.field
		}
		window := m.book.window(width, m.book.top, 1)
		at := window.rowOf(m.book.top)
		if seen && field || at+1 >= len(window) {
			return
		}
		m.book.top = window[at+1].pos()
	}
	m.book.top = target
}

// gutter marks the rows of the picked range and of shown quotes. A hunk header
// between two picked hunks is saved with them.
func (m *checkoutDiff) gutter(row blockSpan) string {
	inside := func(start, end bookPos) bool {
		_, last := codeLine(m.book.page.Blocks[end.block].VisibleText, end.offset)
		return comparePos(start, row.pos()) <= 0 && comparePos(row.pos(), bookPos{end.block, last}) <= 0
	}
	if q := m.quote; q != nil && q.caret.block >= 0 {
		if lo, hi := q.lines(); inside(lo, hi) {
			return m.ground.renderLine(line{{text: "▌", bold: true}})
		}
	}
	for _, mark := range m.marks {
		if inside(mark.start, mark.end) {
			return m.ground.renderLine(line{{text: "│", role: faintRole}})
		}
	}
	if m.owner != nil && row.pos() == m.book.top {
		return m.ground.renderLine(line{{text: "›", bold: true, role: goldRole}})
	}
	return " "
}

func (m *checkoutDiff) quoteFooter() string {
	q := m.quote
	hint := "↑↓ line · shift+↑↓ extend · enter comment · esc cancel"
	switch {
	case q.sent != nil:
		hint = "esc stop waiting"
	case q.noting:
		hint = "enter add to " + q.composer.name() + " · shift+enter new line · esc back to lines"
	case q.caret.block < 0:
		hint = "no source lines here · esc discard"
		if len(q.note.doc) != 0 {
			hint = "note kept · " + displaytext.SingleLine(q.note.text()) + " · " + hint
		}
	}
	return hint
}
