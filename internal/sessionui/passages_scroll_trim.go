package sessionui

import (
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// trimScrollRange returns the contiguous interval that can still paint this
// screen. Keep all fragments of visible items, including any bridge prefix
// they share. The same source bytes can take several pages to reflow.
func trimScrollRange(chunks []scrollChunk, book *transcriptBook, visible []transcriptRow, edge scrollDirection) (int, int) {
	count := len(chunks)
	if count <= 3 || len(visible) == 0 {
		return 0, count
	}
	first, last := visible[0].at.block, visible[len(visible)-1].at.block
	turns := make(map[*ledgerTurn]bool)
	steps := make(map[*stepFacts]bool)
	for _, r := range visible {
		e := book.entries[r.at.block]
		switch r.at.place {
		case foldPlace, turnMetaPlace:
			// The heading's tally and duration include steps outside this block.
			turns[e.turn] = true
		case linePlace, captionPlace, changesPlace:
			if e.step != nil {
				steps[e.step] = true
			}
		}
	}
	needed := make(map[transcriptItem]bool)
	for i, e := range book.entries {
		if first <= i && i <= last || turns[e.turn] || steps[e.step] {
			needed[itemOf(book.page.Blocks[i])] = true
		}
	}
	lo, hi := count, 0
	for i, chunk := range chunks {
		if slices.ContainsFunc(chunk.page.Blocks, func(block api.ReviewBlock) bool { return needed[itemOf(block)] }) {
			lo, hi = min(lo, i), i+1
		}
	}
	if lo >= hi {
		return 0, count
	}
	lo = max(0, lo-1)
	hi = min(count, hi+1)
	if edge == earlier {
		lo = 0
	}
	if edge == later {
		hi = count
	}
	// Preserve the proof for an overlapping first chunk. Keep a valid return
	// cursor on each evicted edge so reversing can still reach that history.
	for lo > 0 && (chunks[lo].folded || chunks[lo].overlaps || chunks[lo].page.OlderCursor == "") {
		lo--
	}
	for hi < count && (chunks[hi-1].folded || chunks[hi-1].page.NewerCursor == "") {
		hi++
	}
	return lo, hi
}

// A completely hidden interior page contributes turn and step facts but no
// cells. Keep its cursors and those facts. Both raw neighbors must be able to
// reread that interval if the user subsequently opens the fold.
func compactFolded(chunks []scrollChunk, book *transcriptBook) []scrollChunk {
	if len(chunks) < 3 {
		return nil
	}
	hidden := make(map[layoutKey]bool, len(book.page.Blocks))
	for _, block := range book.page.Blocks {
		hidden[blockLayoutKey(block)] = true
	}
	for _, row := range book.laid {
		delete(hidden, blockLayoutKey(book.page.Blocks[row.at.block]))
	}
	var compact []scrollChunk
	for i := 1; i < len(chunks)-1; i++ {
		chunk := chunks[i]
		if chunk.folded || chunk.overlaps || chunks[i+1].overlaps ||
			chunks[i-1].page.NewerCursor == "" || chunk.page.OlderCursor == "" ||
			chunk.page.NewerCursor == "" || chunks[i+1].page.OlderCursor == "" || len(chunk.page.Blocks) == 0 {
			continue
		}
		if slices.ContainsFunc(chunk.page.Blocks, func(b api.ReviewBlock) bool {
			return b.StartByte != 0 || b.MoreInItem || !hidden[blockLayoutKey(b)]
		}) {
			continue
		}
		chunk.folded = true
		chunk.page.Blocks = slices.Clone(chunk.page.Blocks)
		for i := range chunk.page.Blocks {
			chunk.page.Blocks[i].VisibleText = ""
		}
		if compact == nil {
			compact = slices.Clone(chunks)
		}
		compact[i] = chunk
	}
	return compact
}

// Opening a fold needs real source blocks. Keep the raw run at the heading
// and expose its witnessed edges so normal scrolling can replay hidden pages.
func (p *passageView) reopenScrollFold(pos transcriptPos) (transcriptPos, bool) {
	if p.reading == nil || pos.block < 0 || pos.block >= len(p.book.page.Blocks) ||
		!slices.ContainsFunc(p.reading.chunks, func(c scrollChunk) bool { return c.folded }) {
		return pos, true
	}
	block := p.book.page.Blocks[pos.block]
	chunks := p.reading.chunks
	index := slices.IndexFunc(chunks, func(c scrollChunk) bool {
		return !c.folded && slices.ContainsFunc(c.page.Blocks, func(part api.ReviewBlock) bool {
			return part.Source == block.Source && part.ID == block.ID
		})
	})
	if index < 0 {
		return pos, false
	}
	lo, hi := index, index+1
	for lo > 0 && !chunks[lo-1].folded {
		lo--
	}
	for hi < len(chunks) && !chunks[hi].folded {
		hi++
	}
	// A cursor can replay its own chain. Keep both sides of every
	// independent splice, since its interval may have no reverse cursor.
	for i, chunk := range chunks {
		if chunk.overlaps && (i <= lo || i >= hi) {
			return pos, false
		}
	}
	raw := slices.Clone(chunks[lo:hi])
	page, ok := scrollProjection(raw)
	if !ok {
		return pos, false
	}
	old, window, below := p.book, p.window, p.reading.newBelow
	p.showPage(page)
	p.regionRows()
	if at, ok := p.book.remapPosition(old, pos); ok {
		p.reading.chunks = raw
		p.reading.top = nil
		return at, true
	}
	p.book, p.window, p.reading.newBelow = old, window, below
	return pos, false
}
