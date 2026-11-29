package sessionui

import (
	"cmp"
	"slices"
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

type bookLine struct{ block, start, end int }
type reading struct {
	page api.ReviewPage
	// One displayed block can span several canonical page/block addresses.
	windows       map[int][]api.ReviewPart
	anchor, caret bookPos
	top           int
	// A retained window starts at WindowStart in the original block.
	mark *api.ReviewMark
}

func displayCluster(raw string, x int) (string, int) {
	if raw == "\t" {
		n := 4 - x%4
		return strings.Repeat(" ", n), n
	}
	if strings.ContainsFunc(raw, unicode.IsControl) {
		return "�", 1
	}
	return raw, ansi.StringWidth(raw)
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
func (b reading) rows(width int) []bookLine {
	var rows []bookLine
	for n, block := range b.page.Blocks {
		s := block.VisibleText
		start, x := 0, 0
		for i := 0; i < len(s); {
			j := nextByte(s, i)
			raw := s[i:j]
			if raw == "\n" || raw == "\r\n" {
				rows = append(rows, bookLine{n, start, i})
				start, x = j, 0
			} else {
				_, w := displayCluster(raw, x)
				if x > 0 && x+w > width {
					rows = append(rows, bookLine{n, start, i})
					start, x = i, 0
					_, w = displayCluster(raw, x)
				}
				x += w
			}
			i = j
		}
		rows = append(rows, bookLine{n, start, len(s)})
	}
	return rows
}
func (b reading) atX(row bookLine, x int) bookPos {
	s := b.page.Blocks[row.block].VisibleText
	cells := 0
	for i := row.start; i < row.end; {
		j := nextByte(s, i)
		_, w := displayCluster(s[i:j], cells)
		if cells+w > x {
			return bookPos{row.block, i}
		}
		cells += w
		i = j
	}
	return bookPos{row.block, row.end}
}
func (b reading) rowOf(rows []bookLine, p bookPos) int {
	i := slices.IndexFunc(rows, func(row bookLine) bool { return row.block > p.block || row.block == p.block && row.start > p.offset })
	if i < 0 {
		return max(0, len(rows)-1)
	}
	return max(0, i-1)
}
func (b reading) sorted() (bookPos, bookPos) {
	if comparePos(b.anchor, b.caret) > 0 {
		return b.caret, b.anchor
	}
	return b.anchor, b.caret
}
func (b reading) parts() []api.ReviewPart {
	a, z := b.sorted()
	var out []api.ReviewPart
	for i, blk := range b.page.Blocks {
		if i < a.block || i > z.block {
			continue
		}
		lo, hi := 0, len(blk.VisibleText)
		if i == a.block {
			lo = a.offset
		}
		if i == z.block {
			hi = z.offset
		}
		for _, p := range b.addresses(i) {
			p.StartByte = max(p.StartByte, blk.StartByte+lo)
			p.EndByte = min(p.EndByte, blk.StartByte+hi)
			if p.EndByte > p.StartByte {
				out = append(out, p)
			}
		}
	}
	return out
}
func (b reading) selectedText() string {
	a, z := b.sorted()
	var pieces []string
	for i, blk := range b.page.Blocks {
		if i < a.block || i > z.block {
			continue
		}
		lo, hi := 0, len(blk.VisibleText)
		if i == a.block {
			lo = a.offset
		}
		if i == z.block {
			hi = z.offset
		}
		if hi > lo {
			pieces = append(pieces, blk.VisibleText[lo:hi])
		}
	}
	return strings.Join(pieces, "\n")
}

func retained(mark api.ReviewMark) reading {
	s := mark.Snapshot
	b := reading{page: api.ReviewPage{Session: s.Session, TabLabel: s.TabLabel, WorkspaceLabel: s.WorkspaceLabel}, mark: &mark, windows: make(map[int][]api.ReviewPart)}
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

// A draft counts graphemes in text and one position per reference. Splitting
// and joining at that boundary keeps both neighbors when a chip is inserted.
func segmentSize(seg api.ReviewSegment) int {
	if seg.Reference != nil {
		return 1
	}
	if seg.Text == nil {
		return 0
	}
	n := 0
	for i := 0; i < len(*seg.Text); i = nextByte(*seg.Text, i) {
		n++
	}
	return n
}
func draftSize(parts []api.ReviewSegment) int {
	n := 0
	for _, p := range parts {
		n += segmentSize(p)
	}
	return n
}
func textSegment(s string) api.ReviewSegment { return api.ReviewSegment{Text: &s} }
func splitSegments(parts []api.ReviewSegment, at int) (left, right []api.ReviewSegment) {
	for i, p := range parts {
		n := segmentSize(p)
		if at >= n {
			left = append(left, p)
			at -= n
			continue
		}
		if at > 0 && p.Text != nil {
			j := 0
			for range at {
				j = nextByte(*p.Text, j)
			}
			left = append(left, textSegment((*p.Text)[:j]))
			right = append(right, textSegment((*p.Text)[j:]))
			i++
		}
		right = append(right, parts[i:]...)
		break
	}
	return
}
func compactText(parts []api.ReviewSegment) []api.ReviewSegment {
	var out []api.ReviewSegment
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
func editSegments(d api.ReviewDraft, lo, hi int, insert ...api.ReviewSegment) api.ReviewDraft {
	left, _ := splitSegments(d.Segments, lo)
	_, right := splitSegments(d.Segments, hi)
	left = compactText(append(left, insert...))
	d.Caret = draftSize(left)
	d.Segments = compactText(append(left, right...))
	d.Caret = min(d.Caret, draftSize(d.Segments))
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
				if same {
					tail.EndByte = part.EndByte
				} else {
					addresses = append(addresses, part)
				}
				b.windows[n-1] = addresses
				last.VisibleText += block.VisibleText
				continue
			}
		}
		if page.ID != b.page.ID {
			b.windows[n] = []api.ReviewPart{part}
		}
		b.page.Blocks = append(b.page.Blocks, block)
	}
	b.page.NextCursor, b.page.ClippedAfter = page.NextCursor, page.ClippedAfter
	b.page.MoreInCapture = page.MoreInCapture
	b.page.Capabilities = page.Capabilities
}
