package sessionui

import (
	"context"
	"maps"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type scrollDirection int

const (
	earlier scrollDirection = -1
	later   scrollDirection = 1
)

func (d scrollDirection) label() string {
	if d == earlier {
		return "earlier"
	}
	return "newer"
}

func (d scrollDirection) retry() string {
	if d == earlier {
		return "up"
	}
	return "down"
}

type scrollCursor string

func (d scrollDirection) edge(page api.ReviewPage) scrollCursor {
	if d == earlier {
		return scrollCursor(page.OlderCursor)
	}
	return scrollCursor(page.NewerCursor)
}

type scrollFlight struct {
	scope  transcriptScope
	live   *api.LiveTarget
	edge   scrollCursor
	cancel context.CancelFunc
}

type scrollWaiting interface {
	scrollSeam
	pending() *scrollDebt
}

type scrollSeam interface{ seam() }

type scrollDebt struct {
	ticket  *scrollFlight
	dir     scrollDirection
	rows    int
	cycle   transcriptCursorCycle
	bridged bool
}

type adjacentScroll struct{ scrollDebt }

type bridgeScroll struct {
	scrollDebt
	newer api.ReviewPage
}

type failedScroll struct {
	dir    scrollDirection
	reason string
}

func (*adjacentScroll) seam() {}
func (*bridgeScroll) seam()   {}
func (failedScroll) seam()    {}

func (s *adjacentScroll) pending() *scrollDebt { return &s.scrollDebt }
func (s *bridgeScroll) pending() *scrollDebt   { return &s.scrollDebt }

// A nil reading transcript follows the live projection. A reading transcript
// owns its top and any pending seam. Selection remains a source-byte operation.
type readingTranscript struct {
	top          *rowAnchor
	chunks       []scrollChunk
	seam         scrollSeam
	liveRevision string
	newBelow     int // -1 when the latest window no longer overlaps
}

type scrollChunk struct {
	page     api.ReviewPage
	overlaps bool
	folded   bool
}

type scrollReply struct {
	view   *passageView
	ticket *scrollFlight
	page   api.ReviewPage
	err    error
}

func (p *passageView) following() bool { return p.reading == nil }

func (p *passageView) cancelScroll() {
	if p.reading == nil {
		return
	}
	if op, ok := p.reading.seam.(scrollWaiting); ok {
		op.pending().ticket.cancel()
	}
	p.reading.seam = nil
}

func (p *passageView) setTranscriptHeight(h int) {
	p.transcriptHeight = h
	if h == 0 {
		p.cancelScroll()
	} else if p.reading != nil {
		if op, ok := p.reading.seam.(scrollWaiting); ok {
			op.pending().rows = min(op.pending().rows, h)
		}
	}
}

func (p *passageView) viewportTop(rows []transcriptRow, h int) int {
	bottom := max(0, len(rows)-h)
	if p.following() {
		return bottom
	}
	if p.reading.top != nil {
		if i, ok := p.book.resolveRow(rows, *p.reading.top); ok {
			return min(i, bottom)
		}
		a := p.reading.top
		if a.row != nil && a.row.at.block < len(p.book.page.Blocks) && a.block == &p.book.page.Blocks[a.row.at.block] {
			return min(p.book.nearestRow(rows, a.row.at), bottom)
		}
	}
	return 0
}

func (p *passageView) holdTop(rows []transcriptRow, i int) {
	if p.reading == nil {
		p.reading = &readingTranscript{chunks: []scrollChunk{{page: p.window}}}
		latest := p.latestSnapshot()
		if sameTranscript(p.window, latest) && p.window.Revision == latest.Revision {
			p.reading.liveRevision = latest.Revision
		}
		p.countNewBelow()
	}
	if len(rows) != 0 {
		at := p.book.anchorRow(rows, max(0, min(i, len(rows)-1)))
		p.reading.top = &at
	}
}

func (p *passageView) readerReturn() *passageReturn {
	p.cancelScroll()
	book := p.book
	book.folds, book.bodies = maps.Clone(book.folds), maps.Clone(book.bodies)
	var reading *readingTranscript
	if p.reading != nil {
		place := *p.reading
		reading = &place
	}
	return &passageReturn{book, p.window, p.focus, reading, p.copy}
}

func (p *passageView) restoreReader(saved *passageReturn) {
	p.cancelScroll()
	p.book, p.window, p.focus, p.reading, p.copy = saved.book, saved.window, saved.focus, saved.reading, saved.copy
	if p.following() {
		p.showLive(p.latestSnapshot())
	} else {
		p.countNewBelow()
	}
}

func (p *passageView) canGoLive() bool {
	return p.window.WorkID == "" && p.answer == nil && p.local.Switch == nil &&
		(p.focus == passageConversation || p.focus == passagePending || p.focus == passageEditor && p.child == nil && !p.note)
}

func (p *passageView) goLive() {
	p.cancelScroll()
	p.reading = nil
	p.showLive(p.latestSnapshot())
}

func (p *passageView) showLive(page api.ReviewPage) {
	old := p.book
	p.showPage(page)
	if sameTranscript(old.page, p.book.page) {
		if old.anchor != old.caret {
			p.regionRows()
		}
		p.book.restoreSelection(old)
	}
	p.copy = p.book.selectedText()
}

func (p *passageView) latestSnapshot() api.ReviewPage {
	if p.parkedRoot != nil {
		return *p.parkedRoot
	}
	return p.latest
}

func (p *passageView) countNewBelow() {
	r := p.reading
	if r == nil {
		return
	}
	r.newBelow = 0
	latest := p.latestSnapshot()
	if latest.Revision == "" || !sameTranscript(p.window, latest) ||
		p.window.Revision == latest.Revision && p.window.NewerCursor == "" && !p.window.ClippedAfter {
		return
	}
	suffix, ok := scrollOverlap(p.window, latest)
	if !ok {
		r.newBelow = -1
		return
	}
	for _, block := range suffix {
		// The suffix may begin with the rest of a reply already on screen.
		if block.StartByte == 0 && (block.Role == api.ReviewPrompt || block.Role == api.ReviewReply) {
			r.newBelow++
		}
	}
}

func (p *passageView) readAt(page api.ReviewPage, end bool) {
	p.cancelScroll()
	p.reading = &readingTranscript{chunks: []scrollChunk{{page: page}}}
	p.showPage(page)
	p.copy = ""
	if end {
		rows := p.regionRows()
		p.holdTop(rows, len(rows)-1)
	}
}

func (p *passageView) scroll(delta int) tea.Cmd {
	if p.window.WorkInspection != nil {
		p.inspectionTop = max(0, p.inspectionTop+delta)
		return nil
	}
	if p.transcriptHeight == 0 || delta == 0 || p.drag {
		return nil
	}
	dir := later
	if delta < 0 {
		dir, delta = earlier, -delta
	}
	if p.following() && dir == later {
		return nil
	}
	if p.reading != nil {
		if seam, ok := p.reading.seam.(scrollWaiting); ok && seam.pending().dir == dir {
			debt := seam.pending()
			debt.rows = min(p.transcriptHeight, debt.rows+delta)
			return nil
		}
		p.cancelScroll()
	}
	return p.advance(dir, delta, scrollDebt{}, true)
}

type scrollDestination uint8

const (
	scrollHere scrollDestination = iota
	scrollRemote
	scrollLive
	scrollBridge
	scrollUnavailable
)

// scrollMotion is independent of provider timing and terminal input.
func scrollMotion(top, bottom int, dir scrollDirection, rows int, cursor scrollCursor, clipped, live, bridge bool) (int, int, scrollDestination) {
	next := max(0, min(bottom, top+int(dir)*rows))
	remaining := rows - int(dir)*(next-top)
	switch {
	case dir == later && next == bottom && live:
		return next, remaining, scrollLive
	case remaining == 0:
		return next, 0, scrollHere
	case cursor != "":
		return next, remaining, scrollRemote
	case bridge:
		return next, remaining, scrollBridge
	case clipped:
		return next, remaining, scrollUnavailable
	default:
		return next, remaining, scrollHere
	}
}

func (p *passageView) advance(dir scrollDirection, rows int, debt scrollDebt, bridge bool) tea.Cmd {
	area := p.regionRows()
	top := p.viewportTop(area, p.transcriptHeight)
	bottom := max(0, len(area)-p.transcriptHeight)
	latest := p.latestSnapshot()
	sameRoot := sameTranscript(p.window, latest) && p.window.WorkID == ""
	liveEnd := sameRoot && latest.Revision != "" && p.window.NewerCursor == "" && !p.window.ClippedAfter &&
		p.reading != nil && p.reading.liveRevision == latest.Revision
	cursor := dir.edge(p.window)
	clipped := dir == earlier && (p.window.ClippedBefore || p.window.OmittedBefore) || dir == later && p.window.ClippedAfter
	next, remaining, dest := scrollMotion(top, bottom, dir, rows, cursor, clipped, liveEnd, bridge && dir == later && sameRoot)
	if dest == scrollHere && next == top && p.following() {
		return nil
	}
	p.holdTop(area, next)
	debt.dir, debt.rows = dir, min(remaining, p.transcriptHeight)
	switch dest {
	case scrollLive:
		p.goLive()
	case scrollRemote:
		if dir == earlier && p.window.OmittedBefore {
			return p.scrollFailure(dir, "source text omitted")
		}
		return p.readScroll(p.window, cursor, &adjacentScroll{debt})
	case scrollBridge:
		return p.bridgeLatest(debt)
	case scrollUnavailable:
		if dir == earlier && p.window.OmittedBefore {
			return p.scrollFailure(dir, "source text omitted")
		}
		if !scrollWitness(p.window) {
			return p.scrollFailure(dir, scrollUpgrade)
		}
		return p.scrollFailure(dir, "position unavailable")
	}
	return nil
}

func sameTranscript(a, b api.ReviewPage) bool {
	return a.Session == b.Session && a.WorkID == b.WorkID && a.Epoch != "" && a.Epoch == b.Epoch &&
		a.Conversation != nil && b.Conversation != nil && *a.Conversation == *b.Conversation
}

func (p *passageView) scrollFailure(dir scrollDirection, reason string) tea.Cmd {
	p.reading.seam = failedScroll{dir, reason}
	return nil
}

func scrollWitness(page api.ReviewPage) bool {
	return slices.Contains(page.Capabilities, api.ReviewScrollProtocol)
}

const scrollUpgrade = "update the session host to read more history"

func (p *passageView) readScroll(origin api.ReviewPage, cursor scrollCursor, seam scrollWaiting) tea.Cmd {
	debt := seam.pending()
	if !scrollWitness(origin) {
		return p.scrollFailure(debt.dir, scrollUpgrade)
	}
	scope, ok := p.transcriptScope()
	if !ok || !sameTranscript(p.window, origin) {
		return p.scrollFailure(debt.dir, "source changed")
	}
	ctx, cancel := context.WithCancel(p.ctx)
	ticket := &scrollFlight{scope: scope, live: p.live, edge: cursor, cancel: cancel}
	debt.ticket = ticket
	p.reading.seam = seam
	req := p.transcriptRequest(scope)
	req.Cursor = string(cursor)
	client := p.client
	return func() tea.Msg {
		defer cancel()
		if ticket.live != nil {
			var page api.ReviewPage
			err := client.ReviewLivePage(ctx, *ticket.live, req, &page)
			return scrollReply{p, ticket, page, err}
		}
		page, err := transcriptRead(ctx, client, scope, req)
		return scrollReply{p, ticket, page, err}
	}
}

func (p *passageView) settleScroll(reply scrollReply) tea.Cmd {
	if reply.view != p || p.reading == nil || p.transcriptHeight == 0 {
		return nil
	}
	seam, ok := p.reading.seam.(scrollWaiting)
	if !ok || seam.pending().ticket != reply.ticket {
		return nil
	}
	debt := *seam.pending()
	p.cancelScroll()
	if reply.err != nil {
		return p.scrollFailure(debt.dir, reviewError(reply.err))
	}
	page := reply.page
	if !scrollWitness(page) {
		return p.scrollFailure(debt.dir, scrollUpgrade)
	}
	if scope, ok := p.transcriptScope(); !ok || scope != reply.ticket.scope || p.live != reply.ticket.live || !sameTranscript(p.window, page) ||
		page.Unchanged || page.BaseRevision != "" || page.RetainBlocks != nil ||
		page.WorkID != "" && slices.ContainsFunc(page.Blocks, func(block api.ReviewBlock) bool { return block.WorkID != page.WorkID }) {
		return p.scrollFailure(debt.dir, "source changed")
	}
	if bridge, ok := seam.(*bridgeScroll); ok {
		return p.settleBridge(bridge, page)
	}
	cursor := debt.dir.edge(page)
	if cursor != "" && debt.cycle.repeated(string(reply.ticket.edge), string(cursor)) {
		return p.scrollFailure(debt.dir, "history cursor repeated")
	}
	before, after := p.window, page
	if debt.dir == earlier {
		before, after = page, p.window
	}
	if !scrollAdjacent(before, after) {
		return p.scrollFailure(debt.dir, "source text omitted")
	}
	chunks := slices.Clone(p.reading.chunks)
	chunk := scrollChunk{page: page}
	if debt.dir == earlier {
		chunks = slices.Insert(chunks, 0, chunk)
	} else {
		chunks = append(chunks, chunk)
	}
	hadRows := len(p.regionRows()) != 0
	fill, installed := p.installScrollChunks(chunks, debt.dir == earlier)
	if !installed {
		return p.scrollFailure(debt.dir, "original position unavailable")
	}
	if debt.dir == earlier && !hadRows {
		rows := p.regionRows()
		if len(rows) != 0 {
			p.holdTop(rows, max(0, len(rows)-p.transcriptHeight))
			fill = debt.rows
		}
	}
	return p.continueScroll(debt, fill)
}

func (p *passageView) continueScroll(debt scrollDebt, fill int) tea.Cmd {
	p.proveLiveEdge()
	cmd := p.advance(debt.dir, max(0, debt.rows-fill), debt, !debt.bridged)
	p.trimScroll(debt.dir)
	return cmd
}

func scrollAdjacent(before, after api.ReviewPage) bool {
	if after.OmittedBefore {
		return false
	}
	if len(before.Blocks) == 0 || len(after.Blocks) == 0 {
		return true
	}
	last, first := before.Blocks[len(before.Blocks)-1], after.Blocks[0]
	if last.Source == first.Source && last.ID == first.ID {
		return first.Continues(last)
	}
	return !last.MoreInItem && first.StartByte == 0
}

func (p *passageView) proveLiveEdge() {
	latest := p.latestSnapshot()
	if p.window.NewerCursor == "" && !p.window.ClippedAfter {
		if suffix, ok := scrollOverlap(p.window, latest); ok && len(suffix) == 0 {
			p.reading.liveRevision = latest.Revision
		}
	}
}

func (p *passageView) bridgeLatest(debt scrollDebt) tea.Cmd {
	debt.bridged = true
	latest := p.latestSnapshot()
	if !scrollWitness(latest) {
		return p.scrollFailure(later, scrollUpgrade)
	}
	if _, ok := scrollOverlap(p.window, latest); ok {
		return p.installBridge(debt, latest, nil)
	}
	if latest.OmittedBefore {
		return p.scrollFailure(later, "source text omitted")
	}
	if latest.OlderCursor == "" {
		return p.scrollFailure(later, "original position unavailable")
	}
	return p.readScroll(latest, scrollCursor(latest.OlderCursor), &bridgeScroll{debt, latest})
}

func (p *passageView) settleBridge(seam *bridgeScroll, page api.ReviewPage) tea.Cmd {
	debt := seam.scrollDebt
	if _, ok := scrollOverlap(p.window, page); ok {
		if !scrollAdjacent(page, seam.newer) {
			return p.scrollFailure(later, "source text omitted")
		}
		return p.installBridge(debt, page, &seam.newer)
	}
	switch {
	case page.OmittedBefore:
		return p.scrollFailure(later, "source text omitted")
	case page.OlderCursor == "" || scrollPassed(p.window, page):
		return p.scrollFailure(later, "original position unavailable")
	case debt.cycle.repeated(string(debt.ticket.edge), page.OlderCursor):
		return p.scrollFailure(later, "history cursor repeated")
	}
	return p.readScroll(page, scrollCursor(page.OlderCursor), &bridgeScroll{debt, page})
}

func (p *passageView) installBridge(debt scrollDebt, match api.ReviewPage, newer *api.ReviewPage) tea.Cmd {
	chunks := append(slices.Clone(p.reading.chunks), scrollChunk{page: match, overlaps: true})
	if newer != nil {
		chunks = append(chunks, scrollChunk{page: *newer})
	}
	fill, ok := p.installScrollChunks(chunks, false)
	if !ok {
		return p.scrollFailure(later, "original position unavailable")
	}
	debt.cycle = transcriptCursorCycle{}
	return p.continueScroll(debt, fill)
}

type transcriptItem struct {
	source api.ReviewSource
	id     string
}

func itemOf(block api.ReviewBlock) transcriptItem { return transcriptItem{block.Source, block.ID} }

// Overlap is evidence for independently obtained snapshots. A witnessed cursor
// reply is already adjacent, including at a boundary between different items.
func scrollOverlap(before, after api.ReviewPage) ([]api.ReviewBlock, bool) {
	if len(before.Blocks) == 0 || !sameTranscript(before, after) {
		return nil, false
	}
	last := before.Blocks[len(before.Blocks)-1]
	end := last.StartByte + len(last.VisibleText)
	found := -1
	for i, block := range after.Blocks {
		if last.Unplaced || block.Unplaced || block.Source != last.Source || block.ID != last.ID {
			continue
		}
		start := max(last.StartByte, block.StartByte)
		empty := last.Sealed && last.Source.Kind == "item" && len(last.VisibleText) == 0 && len(block.VisibleText) == 0 && block.StartByte == end
		if !empty && (start >= end || end > block.StartByte+len(block.VisibleText)) {
			continue
		}
		if found >= 0 || last.VisibleText[start-last.StartByte:] != block.VisibleText[start-block.StartByte:end-block.StartByte] {
			return nil, false
		}
		found = i
	}
	if found < 0 {
		return nil, false
	}
	// Check each shared interval once, in source order. A page can divide
	// one item at different byte offsets from its independent observation.
	indices := make(map[transcriptItem][]int)
	for i, block := range after.Blocks[:found+1] {
		key := itemOf(block)
		indices[key] = append(indices[key], i)
	}
	at, boundary := found+1, 0
	for i := len(before.Blocks) - 1; i >= 0; i-- {
		prev := before.Blocks[i]
		for _, j := range slices.Backward(indices[itemOf(prev)]) {
			next := after.Blocks[j]
			a := max(prev.StartByte, next.StartByte)
			z := min(prev.StartByte+len(prev.VisibleText), next.StartByte+len(next.VisibleText))
			if z <= a {
				continue
			}
			if j > at || j == at && z > boundary || prev.Unplaced || next.Unplaced ||
				prev.VisibleText[a-prev.StartByte:z-prev.StartByte] != next.VisibleText[a-next.StartByte:z-next.StartByte] {
				return nil, false
			}
			at, boundary = j, a
		}
	}
	block := after.Blocks[found]
	start := end - block.StartByte
	if start == len(block.VisibleText) {
		return after.Blocks[found+1:], true
	}
	block.StartByte, block.VisibleText = end, block.VisibleText[start:]
	return append([]api.ReviewBlock{block}, after.Blocks[found+1:]...), true
}

func scrollPassed(before, after api.ReviewPage) bool {
	if len(before.Blocks) == 0 || len(after.Blocks) == 0 {
		return false
	}
	anchor, last := before.Blocks[len(before.Blocks)-1], after.Blocks[len(after.Blocks)-1]
	return !anchor.Unplaced && !last.Unplaced && anchor.Source == last.Source && anchor.ID == last.ID &&
		last.StartByte+len(last.VisibleText) < anchor.StartByte+len(anchor.VisibleText)
}

func scrollProjection(chunks []scrollChunk) (api.ReviewPage, bool) {
	page := chunks[0].page
	if len(chunks) > 1 {
		page.Blocks = slices.Clone(page.Blocks)
		page.Turns = slices.Clone(page.Turns)
		page.Gaps = slices.Clone(page.Gaps)
	}
	for _, chunk := range chunks[1:] {
		next := chunk.page
		blocks := next.Blocks
		if chunk.overlaps {
			var ok bool
			blocks, ok = scrollOverlap(page, next)
			if !ok {
				return api.ReviewPage{}, false
			}
		}
		page.Blocks = append(page.Blocks, blocks...)
		page.NewerCursor, page.ClippedAfter, page.Revision = next.NewerCursor, next.ClippedAfter, next.Revision
		page.Clock, page.CurrentRoot = next.Clock, next.CurrentRoot
		page.Turns = append(page.Turns, next.Turns...)
		for _, reason := range next.Gaps {
			if !slices.Contains(page.Gaps, reason) {
				page.Gaps = append(page.Gaps, reason)
			}
		}
	}
	return page, true
}

func (p *passageView) installScrollChunks(chunks []scrollChunk, prepending bool) (fill int, installed bool) {
	page, ok := scrollProjection(chunks)
	if !ok {
		return 0, false
	}
	anchor := p.reading.top
	y := 0
	rows := p.regionRows()
	top := p.viewportTop(rows, p.transcriptHeight)
	visible := min(len(rows)-top, p.transcriptHeight)
	if visible > 0 {
		at := p.book.anchorRow(rows, top)
		anchor = &at
	}
	if prepending {
		for i := top; i < min(len(rows), top+p.transcriptHeight); i++ {
			if rows[i].at.place == bytesPlace {
				at := p.book.anchorRow(rows, i)
				anchor, y = &at, i-top
				break
			}
		}
	}
	old, window, below := p.book, p.window, p.reading.newBelow
	p.showPage(page)
	rows = p.regionRows()
	if anchor != nil {
		i, ok := p.book.resolveRow(rows, *anchor)
		if !ok {
			p.book, p.window, p.reading.newBelow = old, window, below
			return 0, false
		}
		p.holdTop(rows, i-y)
		if prepending {
			fill = max(0, i-y-max(0, len(rows)-p.transcriptHeight))
		}
	}
	if !prepending {
		top := p.viewportTop(rows, p.transcriptHeight)
		fill = max(0, min(len(rows)-top, p.transcriptHeight)-visible)
	}
	p.reading.chunks = chunks
	p.book.restoreSelection(old)
	p.copy = p.book.selectedText()
	return fill, true
}

func (p *passageView) trimScroll(edge scrollDirection) {
	if p.reading == nil || len(p.reading.chunks) < 3 {
		return
	}
	rows := p.regionRows()
	top := p.viewportTop(rows, p.transcriptHeight)
	chunks := p.reading.chunks
	lo, hi := trimScrollRange(chunks, &p.book, rows[top:min(len(rows), top+p.transcriptHeight)], edge)
	if lo > 0 || hi < len(chunks) {
		p.installScrollChunks(slices.Clone(chunks[lo:hi]), false)
	}
	if compact := compactFolded(p.reading.chunks, &p.book); compact != nil {
		p.installScrollChunks(compact, false)
	}
}
