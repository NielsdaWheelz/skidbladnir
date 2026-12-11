package sessionui

import (
	"reflect"
	"slices"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

// A code quote picks whole logical lines of one file in a read-only reader and
// holds the note beside them. The source verifies the lines and returns the
// chip; the hosting conversation alone can put it in a composer. Capture is a
// read: it changes no draft and reaches no provider.
type codeQuote struct {
	composer codeComposer        // the host composer these lines were picked for
	draft    []api.ReviewSegment // its contents when the selection began
	anchor   bookPos             // first byte of the line picked first; block -1 while none can be picked
	caret    bookPos             // first byte of the moving line
	drag     bool                // the pointer is extending the lines
	note     *field              // edited only by the shared bar
	sent     *codeQuoteAdmission // awaiting the source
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
	draft    *[]api.ReviewSegment
}

type codeQuoteAdmission struct {
	request  *api.ReviewCodeQuote
	expected api.ReviewComment
	source   diffReadStamp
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
	inserted bool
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
	input := newBarField(note)
	input.mode = textedit.Lines
	input.accept = func(value string) bool {
		return api.ValidPromptString(value) && api.PromptTextLength(value) <= 16000
	}
	m.quote = &codeQuote{composer: composer, anchor: lo, caret: hi, note: input}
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
	q.sent, q.drag = nil, false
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

	switch key.String() {
	case "esc", "q", "ctrl+c":
		m.quote = nil
	case "enter":
		m.owner.askCodeQuote()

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
	if q.sent != nil || len(m.rows) == 0 {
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

// quoteSelection pins the first bytes of complete source lines in reading order.
func (m *checkoutDiff) quoteSelection() (api.ReviewCodeQuote, int, string) {
	blocks := m.book.page.Blocks
	lo, hi := m.quote.lines()
	if lo.block < 0 || hi.block >= len(blocks) {
		return api.ReviewCodeQuote{}, 0, "select whole source lines of one file"
	}
	_, first := slices.BinarySearch(m.codeLines(lo.block), lo.offset)
	_, last := slices.BinarySearch(m.codeLines(hi.block), hi.offset)
	a, z := blocks[lo.block], blocks[hi.block]
	if !first || !last || !sameCodeFile(a.Source, z.Source) {
		return api.ReviewCodeQuote{}, 0, "select whole source lines of one file"
	}
	lines, size := 0, 0
	for n := lo.block; n <= hi.block; n++ {
		from, to := 0, len(blocks[n].VisibleText)
		if n == lo.block {
			from = lo.offset
		}
		if n == hi.block {
			_, to = codeLine(z.VisibleText, hi.offset)
		}
		for _, at := range m.codeLines(n) {
			if at >= from && at <= to {
				lines++
			}
		}
		size += api.PromptTextLength(blocks[n].VisibleText[from:to]) + 1
	}
	if size-1 > 32000 {
		return api.ReviewCodeQuote{}, 0, "select fewer lines · a quote holds at most 32,000 characters"
	}
	return api.ReviewCodeQuote{ID: newUUID(), Revision: m.book.page.CodeRevision,
		Start: api.ReviewCodePoint{Block: a.CodeIndex, Byte: a.StartByte + lo.offset},
		End:   api.ReviewCodePoint{Block: z.CodeIndex, Byte: z.StartByte + hi.offset}}, lines, ""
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
	note := func(label, text string) {
		for i, wrappedRow := range wrapped(label+text, max(1, m.width-6)) {
			lead := "  ╰ "
			if i > 0 {
				lead = "    "
			}
			if len(out) < room {
				out = append(out, screenLine{inserted: true, text: lead + m.ground.renderLine(line{{text: wrappedRow, role: faintRole}})})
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
				note(mark.label+" · ", mark.note)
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

// reveal keeps the moving source line on screen.
func (m *checkoutDiff) reveal() {
	q := m.quote
	if q == nil || q.caret.block < 0 {
		return
	}
	width := max(1, m.width-2)
	line := q.caret
	target := bookPos{line.block, m.book.blockRows(width, line.block).before(line.offset)}
	if comparePos(target, m.book.top) < 0 {
		m.book.top = target
	}
	for range max(1, m.height-3) {
		seen := false
		for _, shown := range m.screen() {
			seen = seen || !shown.inserted && shown.span.pos() == target
		}
		window := m.book.window(width, m.book.top, 1)
		at := window.rowOf(m.book.top)
		if seen || at+1 >= len(window) {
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
	case q.caret.block < 0:
		hint = "no source lines here · esc discard"
	}
	return hint
}
