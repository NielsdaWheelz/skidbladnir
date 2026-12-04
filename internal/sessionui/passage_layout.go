package sessionui

import (
	"cmp"
	"math/bits"
	"sort"
	"strings"
	"unicode"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/charmbracelet/x/ansi"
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
	page               api.ReviewPage
	anchor, caret, top bookPos
	wrapWidth          int
	wrapped            map[int]rowStarts
	cells              []cellIndex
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
	block := b.page.Blocks[n]
	prose := block.Source.IsPrompt() || block.Source.IsReply() || block.Warning || block.Source.ItemKind == "error"
	x, rowStart, wordStart, wordX := 0, 0, 0, 0
	for i, cell := range cells {
		switch cell {
		case 0:
			continue
		case lineBreak:
			i = cells.next(i)
			rows[i/64] |= 1 << uint(i%64)
			x, rowStart = 0, i
		default:
			space := block.VisibleText[i] == ' ' || cell == tabCell
			w := cellWidth(cell, x)
			if x > 0 && x+w > width {
				start := i
				if prose && !space && wordStart > rowStart {
					start = wordStart
					x -= wordX
				} else {
					x = 0
				}
				rows[start/64] |= 1 << uint(start%64)
				rowStart = start
				w = cellWidth(cell, x)
			}
			x += w
			if space {
				wordStart, wordX = cells.next(i), x
			}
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
func (b reading) selectedText() string {
	var pieces []string
	for span := range b.selected {
		pieces = append(pieces, b.page.Blocks[span.block].VisibleText[span.start:span.end])
	}
	return strings.Join(pieces, "\n")
}

func capturedPage(page api.ReviewPage) reading {
	blocks := make([]api.ReviewBlock, 0, len(page.Blocks))
	for _, block := range page.Blocks {
		if n := len(blocks); n > 0 && (block.Continues(blocks[n-1]) ||
			block.Source.Kind != "item" && block.Source.Kind != "pane-output" && block.StartByte > 0 && block.Source == blocks[n-1].Source &&
				block.StartByte == blocks[n-1].StartByte+len(blocks[n-1].VisibleText)) {
			previous := &blocks[n-1]
			previous.VisibleText += block.VisibleText
			if block.Detail != nil && (previous.Detail == nil || *block.Detail == *previous.Detail) && (len(block.LinkedFiles) > 0 || block.LinkedFileNotice != "") {
				previous.Detail = block.Detail
				if block.LinkedFileNotice != "" {
					previous.LinkedFileNotice = block.LinkedFileNotice
				}
				// Source fragments carry the original, ascending link indices. A repeated
				// prefix is already present. Append only the newly visible tail.
				last := -1
				if n := len(previous.LinkedFiles); n > 0 {
					last = previous.LinkedFiles[n-1].Index
				}
				for i, link := range block.LinkedFiles {
					if link.Index > last {
						previous.LinkedFiles = append(previous.LinkedFiles[:len(previous.LinkedFiles):len(previous.LinkedFiles)], block.LinkedFiles[i:]...)
						break
					}
				}
			}
		} else {
			blocks = append(blocks, block)
		}
	}
	page.Blocks = blocks
	return reading{page: page, cells: make([]cellIndex, len(blocks))}
}
