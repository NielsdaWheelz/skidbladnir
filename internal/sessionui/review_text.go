package sessionui

import (
	"cmp"
	"math/bits"
	"sort"
	"strings"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/charmbracelet/x/ansi"
	"github.com/clipperhouse/uax29/v2/graphemes"
)

// Offsets refer to the immutable block bytes. Wraps, gutter numbers and terminal
// escape sequences never enter an address. The caret is a boundary, including EOF.
type bookPos struct{ block, offset int }

func comparePos(a, b bookPos) int {
	return cmp.Or(cmp.Compare(a.block, b.block), cmp.Compare(a.offset, b.offset))
}

type blockSpan struct{ block, start, end int }
type bookRows []blockSpan
type reading struct {
	page api.ReviewPage
	// One displayed block can span several canonical page/block addresses.
	windows            map[int][]api.ReviewPart
	anchor, caret, top bookPos
	wrapWidth          int
	wrapped            map[int]rowStarts
	cells              []cellIndex
	// A retained window starts at WindowStart in the original block.
	mark *api.ReviewMark
}

// One byte per source byte records display width plus one at each grapheme
// start. Interior bytes are zero. Tabs take a position-dependent width.
const (
	controlCell byte = 253
	tabCell     byte = 254
	lineBreak   byte = 255
)

func clusterCell(raw string, w int) byte {
	switch raw {
	case "\n", "\r\n":
		return lineBreak
	case "\t":
		return tabCell
	}
	if strings.ContainsFunc(raw, unicode.IsControl) {
		return controlCell
	}
	return byte(w + 1)
}
func cellWidth(cell byte, x int) int {
	switch cell {
	case tabCell:
		return 4 - x%4
	case controlCell, lineBreak:
		return 1
	default:
		return int(cell) - 1
	}
}
func displayCell(raw string, cell byte, x int) (string, int) {
	w := cellWidth(cell, x)
	switch cell {
	case tabCell:
		return strings.Repeat(" ", w), w
	case controlCell, lineBreak:
		return "�", w
	default:
		return raw, w
	}
}
func nextByte(s string, at int) int {
	if at >= len(s) {
		return len(s)
	}
	g, _ := ansi.FirstGraphemeCluster(s[at:], ansi.GraphemeWidth)
	return at + len(g)
}
func prevByte(s string, at int) int {
	prev := 0
	for i := 0; i < at; i = nextByte(s, i) {
		prev = i
	}
	return prev
}

// Edits can join the graphemes on either side. The caret follows the joined
// character when the requested byte is inside it.
func fieldBoundary(text string, at int) int {
	if at >= len(text) {
		return len(text)
	}
	pos := 0
	for pos < at {
		pos = nextByte(text, pos)
	}
	return pos
}

type cellIndex []byte

func (cells cellIndex) next(at int) int {
	at++
	for at < len(cells) && cells[at] == 0 {
		at++
	}
	return at
}
func (cells cellIndex) previous(at int) int {
	at--
	for cells[at] == 0 {
		at--
	}
	return at
}
func appendCells(cells cellIndex, text string) cellIndex {
	start := len(cells)
	cells = append(cells, make([]byte, len(text))...)
	for i := 0; i < len(text); {
		raw, w := ansi.FirstGraphemeCluster(text[i:], ansi.GraphemeWidth)
		cells[start+i] = clusterCell(raw, w)
		i += len(raw)
	}
	return cells
}

func (b *reading) blockCells(n int) cellIndex {
	if b.cells[n] == nil {
		b.cells[n] = appendCells(nil, b.page.Blocks[n].VisibleText)
	}
	return b.cells[n]
}

// One bit marks each wrapped row's starting byte, including a trailing empty
// row. This costs the same for long lines and for one newline per byte.
type rowStarts []uint64

// before includes at. The first bit is always set.
func (rows rowStarts) before(at int) int {
	word := at / 64
	bitsHere := rows[word] & (^uint64(0) >> (63 - uint(at%64)))
	for bitsHere == 0 {
		word--
		bitsHere = rows[word]
	}
	return word*64 + 63 - bits.LeadingZeros64(bitsHere)
}
func (rows rowStarts) after(at int) int {
	at++
	for word := at / 64; word < len(rows); word++ {
		if found := rows[word] & (^uint64(0) << uint(at%64)); found != 0 {
			return word*64 + bits.TrailingZeros64(found)
		}
		at = 0
	}
	return -1
}

func (b *reading) blockRows(width, n int) rowStarts {
	if b.wrapped == nil || b.wrapWidth != width {
		b.wrapWidth, b.wrapped = width, make(map[int]rowStarts)
	}
	if rows := b.wrapped[n]; rows != nil {
		return rows
	}
	cells := b.blockCells(n)
	rows := make(rowStarts, len(cells)/64+1)
	rows[0] = 1
	x := 0
	for i, cell := range cells {
		switch cell {
		case 0:
			continue
		case lineBreak:
			i++
			if i < len(cells) && cells[i] == 0 { // CRLF
				i++
			}
			rows[i/64] |= 1 << uint(i%64)
			x = 0
		default:
			w := cellWidth(cell, x)
			if x > 0 && x+w > width {
				rows[i/64] |= 1 << uint(i%64)
				x = 0
				w = cellWidth(cell, 0)
			}
			x += w
		}
	}
	b.wrapped[n] = rows
	return rows
}

// window returns up to radius rows on either side of the row containing p.
func (b *reading) window(width int, p bookPos, radius int) bookRows {
	if len(b.page.Blocks) == 0 {
		return nil
	}
	n := p.block
	index := b.blockRows(width, n)
	start := index.before(p.offset)
	before := 0
	for before < radius {
		if start > 0 {
			start = index.before(start - 1)
		} else {
			if n == 0 {
				break
			}
			n--
			index = b.blockRows(width, n)
			start = index.before(len(b.page.Blocks[n].VisibleText))
		}
		before++
	}
	count := before + radius + 1
	rows := make(bookRows, 0, count)
	for len(rows) < count {
		text := b.page.Blocks[n].VisibleText
		next := index.after(start)
		end := next
		if next < 0 {
			end = len(text)
		} else if text[next-1] == '\n' {
			end--
			if end > start && text[end-1] == '\r' {
				end--
			}
		}
		rows = append(rows, blockSpan{n, start, end})
		if next >= 0 {
			start = next
			continue
		}
		n++
		if n == len(b.page.Blocks) {
			break
		}
		index = b.blockRows(width, n)
		start = 0
	}
	return rows
}
func (r blockSpan) pos() bookPos { return bookPos{r.block, r.start} }
func (b *reading) atX(row blockSpan, x int) bookPos {
	index := b.blockCells(row.block)
	cells := 0
	for i := row.start; i < row.end; {
		j := index.next(i)
		w := cellWidth(index[i], cells)
		if cells+w > x {
			return bookPos{row.block, i}
		}
		cells += w
		i = j
	}
	return bookPos{row.block, row.end}
}
func (rows bookRows) rowOf(p bookPos) int {
	i := sort.Search(len(rows), func(i int) bool { return comparePos(rows[i].pos(), p) > 0 })
	return max(0, i-1)
}
func (b reading) sorted() (bookPos, bookPos) {
	if comparePos(b.anchor, b.caret) > 0 {
		return b.caret, b.anchor
	}
	return b.anchor, b.caret
}

// selected yields the nonempty display-block byte ranges from anchor to caret, in reading order.
func (b reading) selected(yield func(blockSpan) bool) {
	a, z := b.sorted()
	start := a.offset
	for i := a.block; i <= z.block && i < len(b.page.Blocks); i++ {
		end := len(b.page.Blocks[i].VisibleText)
		if i == z.block {
			end = z.offset
		}
		if start < end && !yield(blockSpan{i, start, end}) {
			break
		}
		start = 0
	}
}
func (b reading) hasSelection() bool {
	for range b.selected {
		return true
	}
	return false
}
func (b reading) parts() []api.ReviewPart {
	var out []api.ReviewPart
	for span := range b.selected {
		start := b.page.Blocks[span.block].StartByte
		for _, p := range b.addresses(span.block) {
			p.StartByte = max(p.StartByte, start+span.start)
			p.EndByte = min(p.EndByte, start+span.end)
			if p.EndByte > p.StartByte {
				out = append(out, p)
			}
		}
	}
	return out
}
func (b reading) selectedText() string {
	var pieces []string
	for span := range b.selected {
		pieces = append(pieces, b.page.Blocks[span.block].VisibleText[span.start:span.end])
	}
	return strings.Join(pieces, "\n")
}

func retained(mark api.ReviewMark) reading {
	s := mark.Snapshot
	b := reading{page: api.ReviewPage{Session: s.Session, TabLabel: s.TabLabel, WorkspaceLabel: s.WorkspaceLabel}, mark: &mark, windows: make(map[int][]api.ReviewPart), cells: make([]cellIndex, len(s.Parts))}
	for i, p := range s.Parts {
		b.page.Blocks = append(b.page.Blocks, api.ReviewBlock{ID: p.BlockID, StartByte: p.WindowStart, Source: p.Source, VisibleText: p.WindowText})
		b.windows[i] = []api.ReviewPart{{PageID: p.PageID, BlockID: p.BlockID, StartByte: p.WindowStart, EndByte: p.WindowStart + len(p.WindowText)}}
		if i == 0 {
			b.anchor = bookPos{i, p.StartByte - p.WindowStart}
			b.page.ClippedBefore = p.ClippedBefore
		}
		b.caret = bookPos{i, p.EndByte - p.WindowStart}
		b.page.ClippedAfter = p.ClippedAfter
	}
	return b
}

type draftSegment struct {
	Text      *string         `json:"text,omitempty"`
	Reference *api.ReviewMark `json:"reference,omitempty"`
}

type editorDraft struct {
	Revision int            `json:"revision"`
	Segments []draftSegment `json:"segments"`
	Caret    int            `json:"caret"`
}

func (draft editorDraft) literal() (string, error) {
	if draft.Revision <= 0 {
		return "", review.ErrInvalid
	}
	var text strings.Builder
	for _, s := range draft.Segments {
		if (s.Text == nil) == (s.Reference == nil) {
			return "", review.ErrInvalid
		}
		if s.Text != nil {
			text.WriteString(*s.Text)
		} else {
			m := s.Reference
			if !api.ValidUUID(m.ID) || m.Revision <= 0 || m.Number <= 0 {
				return "", review.ErrInvalid
			}
			if err := review.ValidateSnapshot(m.Snapshot); err != nil {
				return "", err
			}
			text.WriteString(review.RenderMark(*m))
		}
		if text.Len() > api.ReviewTextLimit {
			return "", review.ErrOversize
		}
	}
	return text.String(), nil
}

// A draft counts graphemes in text and one position per reference. Splitting
// and joining at that boundary keeps both neighbors when a chip is inserted.
func segmentSize(seg draftSegment) int {
	if seg.Reference != nil {
		return 1
	}
	if seg.Text == nil {
		return 0
	}
	n := 0
	for clusters := graphemes.FromString(*seg.Text); clusters.Next(); {
		n++
	}
	return n
}
func draftSize(parts []draftSegment) int {
	n := 0
	for _, p := range parts {
		n += segmentSize(p)
	}
	return n
}
func textSegment(s string) draftSegment { return draftSegment{Text: &s} }
func splitSegments(parts []draftSegment, at int) (left, right []draftSegment) {
	for i, p := range parts {
		n := segmentSize(p)
		if at >= n {
			left = append(left, p)
			at -= n
			continue
		}
		if at > 0 && p.Text != nil {
			clusters := graphemes.FromString(*p.Text)
			for range at {
				clusters.Next()
			}
			j := clusters.End()
			left = append(left, textSegment((*p.Text)[:j]))
			right = append(right, textSegment((*p.Text)[j:]))
			i++
		}
		right = append(right, parts[i:]...)
		break
	}
	return
}
func compactText(parts []draftSegment) []draftSegment {
	var out []draftSegment
	for _, p := range parts {
		if p.Text != nil {
			if *p.Text == "" {
				continue
			}
			if len(out) > 0 && out[len(out)-1].Text != nil {
				out[len(out)-1] = textSegment(*out[len(out)-1].Text + *p.Text)
				continue
			}
		}
		out = append(out, p)
	}
	return out
}
func editSegments(d editorDraft, lo, hi int, insert ...draftSegment) editorDraft {
	left, right := splitSegments(d.Segments, lo)
	if hi != lo {
		_, right = splitSegments(d.Segments, hi)
	}
	left = compactText(append(left, insert...))
	// The suffix can extend the last prefix grapheme. Its ordinal remains valid.
	d.Caret = draftSize(left)
	d.Segments = compactText(append(left, right...))
	d.Revision++
	return d
}

func (b reading) addresses(i int) []api.ReviewPart {
	if windows := b.windows[i]; len(windows) > 0 {
		return windows
	}
	block := b.page.Blocks[i]
	return []api.ReviewPart{{PageID: b.page.ID, BlockID: block.ID, StartByte: block.StartByte, EndByte: block.StartByte + len(block.VisibleText)}}
}
func capturedPage(page api.ReviewPage) reading {
	page.ClippedBefore = page.ClippedBefore || page.OmittedBefore
	b := reading{page: page}
	b.page.Blocks = nil
	b.appendPage(page)
	return b
}
func (b *reading) appendPage(page api.ReviewPage) {
	if b.windows == nil {
		b.windows = make(map[int][]api.ReviewPart)
	}
	for _, block := range page.Blocks {
		n := len(b.page.Blocks)
		part := api.ReviewPart{PageID: page.ID, BlockID: block.ID, StartByte: block.StartByte, EndByte: block.StartByte + len(block.VisibleText)}
		if n > 0 {
			last := &b.page.Blocks[n-1]
			addresses := b.addresses(n - 1)
			tail := &addresses[len(addresses)-1]
			same := tail.PageID == part.PageID && tail.BlockID == part.BlockID && tail.EndByte == part.StartByte
			if same || block.Continues(*last) {
				delete(b.wrapped, n-1)
				if same {
					tail.EndByte = part.EndByte
				} else {
					addresses = append(addresses, part)
				}
				b.windows[n-1] = addresses
				cells := b.blockCells(n - 1)
				seam := len(cells)
				if seam > 0 {
					seam = cells.previous(seam)
				}
				last.VisibleText += block.VisibleText
				b.cells[n-1] = appendCells(cells[:seam], last.VisibleText[seam:])
				continue
			}
		}
		if page.ID != b.page.ID {
			b.windows[n] = []api.ReviewPart{part}
		}
		b.page.Blocks = append(b.page.Blocks, block)
		b.cells = append(b.cells, appendCells(nil, block.VisibleText))
	}
	b.page.NextCursor, b.page.ClippedAfter = page.NextCursor, page.ClippedAfter
	b.page.MoreInCapture = page.MoreInCapture
	b.page.Capabilities = page.Capabilities
}
