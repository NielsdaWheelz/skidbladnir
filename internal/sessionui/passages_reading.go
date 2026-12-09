package sessionui

import (
	"context"
	"errors"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/charmbracelet/x/ansi"
)

const turnChangesLabel = "this turn’s changes"

// A native edits read takes the recorded turn and, for child work, its own scope.
func recordedTurn(page api.ReviewPage, b api.ReviewBlock) (api.ReviewWork, bool) {
	s := b.Source
	if s.Kind != "item" || !api.ValidReviewWorkID(s.Turn) || page.Conversation == nil ||
		!page.Conversation.MatchesAccount(s.Provider, s.Account) || s.Thread != page.Conversation.Thread {
		return api.ReviewWork{}, false
	}
	work := page.WorkID
	if work == "" && !mainBlock(b) {
		if !api.ValidReviewWorkID(b.WorkID) {
			return api.ReviewWork{}, false
		}
		work = b.WorkID
	}
	return api.ReviewWork{Kind: "turn", ID: s.Turn, ParentID: work}, true
}

type readingDraft struct {
	editor   *[]api.ReviewSegment
	segments []api.ReviewSegment
	caret    int
}

func (p *passageView) receiveSelection(r passageRead) tea.Cmd {
	destination := p.quoteDraft
	p.quoteDraft = nil
	c := r.page.Citation
	scope, ok := p.transcriptScope()
	if !ok || r.req.Conversation == nil || scope.conversation != *r.req.Conversation || scope.epoch != r.req.Epoch ||
		r.page.Conversation == nil || *r.page.Conversation != scope.conversation || r.page.Epoch != scope.epoch ||
		r.page.Session != scope.session || c == nil || c.Route != scope.session || c.WorkID != scope.work ||
		review.ValidateSegments([]api.ReviewSegment{{Citation: c}}) != nil || len(c.Parts) != len(r.req.Seek.Parts) {
		p.fail("original selection unavailable")
		return nil
	}
	var text strings.Builder
	for i, wanted := range r.req.Seek.Parts {
		actual := c.Parts[i]
		if actual.Source != wanted.Source || actual.StartByte != wanted.StartByte || actual.EndByte != wanted.EndByte {
			p.fail("original selection changed")
			return nil
		}
		if i > 0 && wanted.Source != c.Parts[i-1].Source {
			text.WriteByte('\n')
		}
		text.WriteString(wanted.Text)
	}
	if c.Text != text.String() {
		p.fail("original selection changed")
		return nil
	}

	if destination != nil {
		editor, caret := p.editorText()
		current := editor == destination.editor && *caret == destination.caret && slices.EqualFunc(*editor, destination.segments, passageSameSegment) &&
			p.latest.Conversation != nil && *p.latest.Conversation == scope.conversation && p.latest.Epoch == scope.epoch
		if current {
			cmd, inserted := p.replaceEditor(*caret, *caret, []api.ReviewSegment{{Citation: c}})
			if inserted {
				p.book.anchor, p.book.verified, p.copy, p.focus = p.book.caret, nil, "", passageEditor
				return cmd
			}
		}
		p.fail("draft changed or unavailable · quote kept in selections")
	} else {
		p.focus = passageShelf
	}
	p.shelf = append(p.shelf, *c)
	p.row = len(p.shelf) - 1
	p.book.anchor, p.book.verified, p.copy = p.book.caret, nil, ""
	return nil
}

// Bind a painted control to its transcript and selection. A repaint may put a
// different message, or another excerpt of the same message, under the mouse.
type readingButton struct {
	key                 string
	x, y, width, block  int
	scope               transcriptScope
	source              api.ReviewSource
	id, body, selection string
	anchor, caret       transcriptPos
}

func (p *passageView) readingScope() transcriptScope {
	scope, _ := p.transcriptScope()
	return scope
}

func (p *passageView) addReadingButton(key string, block, x, y, width int) {
	b := p.book.page.Blocks[block]
	p.readButtons = append(p.readButtons, readingButton{key: key, block: block, x: x, y: y, width: width, scope: p.readingScope(),
		source: b.Source, id: b.ID, body: b.VisibleText, anchor: p.book.anchor, caret: p.book.caret, selection: p.copy})
}

func readingButtonAt(buttons []readingButton, x, y int) readingButton {
	for _, b := range buttons {
		if b.y == y && x >= b.x && x < b.x+b.width {
			return b
		}
	}
	return readingButton{}
}

func (p *passageView) useReadingButton(b readingButton) tea.Cmd {
	if b.block < 0 || b.block >= len(p.book.page.Blocks) {
		return nil
	}
	row := p.book.page.Blocks[b.block]
	if row.ID != b.id || row.Source != b.source || row.VisibleText != b.body {
		return nil
	}
	switch b.key {
	case "fold":
		p.toggleEntry(transcriptPos{block: b.block, place: foldPlace})
		return nil
	case "step":
		p.toggleEntry(transcriptPos{block: b.block, place: linePlace})
		return nil
	case "request":
		if row.Step != nil {
			for _, q := range p.pageInteractions() {
				if q.RequestID == row.Step.RequestID && p.latest.Epoch == b.scope.epoch {
					return p.openLedgerDetail(&q, ledgerInput)
				}
			}
		}
		return nil
	}
	if b.key == "t" {
		if turn, ok := recordedTurn(p.window, row); ok && p.latest.Conversation != nil && p.window.Conversation != nil &&
			*p.latest.Conversation == *p.window.Conversation && p.latest.Epoch == p.window.Epoch {
			return p.openPassageDiff("edits", turn)
		}
		return nil
	}
	if p.book.anchor != b.anchor || p.book.caret != b.caret || p.copy != b.selection {
		return nil
	}
	_, cmd := p.messageKey(b.key)
	return cmd
}

type readingAction struct{ key, label string }

func (p *passageView) paintReadingActions(bottom int, stage func(int, string)) int {
	if p.focus != passageConversation || len(p.book.page.Blocks) == 0 || p.drag {
		return bottom
	}
	var actions []readingAction
	if p.book.anchor != p.book.caret || p.book.detached != nil {
		if p.copy == "" {
			return bottom
		}
		actions = []readingAction{{"c", "copy"}, {"q", "quote"}, {"a", "collect quote"}}
	} else {
		actions = append(actions, readingAction{"i", "inspect"})
		if p.selectedPrompt() != nil {
			actions = append(actions, readingAction{"e", "edit from here"})
		}
		if p.selectedForkTurn() != "" {
			actions = append(actions, readingAction{"f", "fork here"})
		}
		if p.selectedOutputBlock() != nil {
			actions = append(actions, readingAction{"o", "output actions"})
		}
		if p.selectedApp() != nil && localAppViewerAvailable() {
			actions = append(actions, readingAction{"v", "open app"})
		}
	}
	if len(actions) == 0 {
		return bottom
	}
	// Wrap whole labels so their printed cells and pointer targets agree.
	var rows []string
	var buttons []readingButton
	for _, a := range actions {
		label := a.key + " " + a.label
		if len(rows) == 0 || ansi.StringWidth(rows[len(rows)-1])+3+len(label) > p.textW {
			rows = append(rows, "  ")
		}
		i := len(rows) - 1
		if rows[i] != "  " {
			rows[i] += " · "
		}
		x := ansi.StringWidth(rows[i])
		buttons = append(buttons, readingButton{key: a.key, x: x, y: i, width: min(len(label), p.textW-x)})
		rows[i] += label
	}
	if bottom-len(rows) <= p.startY {
		return bottom
	}
	bottom -= len(rows)
	for i, row := range rows {
		stage(bottom+i, row)
	}
	for _, b := range buttons {
		p.addReadingButton(b.key, p.book.caret.block, p.startX+b.x, bottom+b.y, b.width)
	}
	return bottom
}

func (p *passageView) messageKey(key string) (bool, tea.Cmd) {
	if p.focus != passageConversation || p.window.WorkInspection != nil {
		return false, nil
	}
	b := &p.book
	prefix := b.prefix
	b.prefix = 0
	if prefix != 0 && (key == "f" || key == "u") {
		dir := 1
		if prefix == '[' {
			dir = -1
		}
		match := findFailure
		if key == "u" {
			match = findPrompt
		}
		return true, p.findMessage(b.page, b.caret.block+dir, dir, match)
	}
	switch key {
	case "[", "]":
		b.prefix = key[0]
		return true, nil
	case "1", "2", "3", "4":
		p.reflowLedger(b.caret, true, func() {
			b.depth = ledgerDepth(key[0] - '0')
			clear(b.folds)
			clear(b.bodies)
		})
		return true, nil
	case "up", "down", "left", "right", "shift+up", "shift+down", "shift+left", "shift+right":
		p.moveCaret(key)
		return true, nil
	case "space":
		p.toggleEntry(b.caret)
		return true, nil
	case "c", "y", "q", "a":
		if (b.anchor != b.caret || b.detached != nil) && p.copy != "" {
			if key == "c" || key == "y" {
				return true, p.copyText()
			}
			return true, p.sealSelection(key == "q")
		}
		if key == "y" || key == "q" {
			return true, p.ledgerRowText(key == "q")
		}
		return false, nil
	case "enter":
		if b.anchor != b.caret || b.detached != nil {
			return true, p.saveSelection()
		}
		if b.caret.place == foldPlace {
			p.toggleEntry(b.caret)
			return true, nil
		}
		if b.caret.place != changesPlace {
			if block := p.selectedLiveBlock(); block != nil && block.Step != nil && block.Step.Verb == api.ReviewAsk && block.Step.Child != "" && p.latest.Target != nil {
				return true, p.inspectTask(*p.latest.Target, p.latest.Epoch, block.Step.Child)
			}
			return true, p.openLedgerDetail(nil, ledgerOutput)
		}
		fallthrough
	case "t":
		if block := p.selectedLiveBlock(); block != nil {
			if turn, ok := recordedTurn(p.window, *block); ok {
				return true, p.openPassageDiff("edits", turn)
			}
		}
		return true, nil
	case "i":
		return true, p.openLedgerDetail(nil, ledgerInput)
	case "d":
		return true, p.openDetail()
	case "e":
		return true, p.openPromptEdit()
	case "f":
		return true, p.forkSelectedTurn()
	case "o":
		if b := p.selectedOutputBlock(); b != nil {
			p.outputActions = &passageOutputActions{block: *b, target: *p.latest.Target, epoch: p.latest.Epoch}
		}
		return true, nil
	case "v":
		return true, p.openMCPApp()
	}
	return false, nil
}

func (p *passageView) ledgerRowText(quote bool) tea.Cmd {
	area := p.regionRows()
	if len(area) == 0 {
		return nil
	}
	b := &p.book
	r := area[regionIndex(area, b.caret)]
	lo, hi := r.body.bounds()
	if lo < 0 {
		if quote {
			p.fail("open the row to select its source text")
			return nil
		}
		var content strings.Builder
		for _, part := range r.head {
			content.WriteString(part.text)
		}
		if r.outcome != "" {
			content.WriteString(" · " + r.outcome)
		}
		return p.browser.status.copy(p.ctx, strings.TrimSpace(content.String()), "row")
	}
	if !quote {
		block := b.page.Blocks[r.at.block]
		return p.browser.status.copy(p.ctx, block.VisibleText[lo:hi], "row")
	}
	b.anchor, b.caret, b.verified = r.at, transcriptPos{r.at.block, bytesPlace, hi}, nil
	p.copy = b.selectedText()
	return p.sealSelection(true)
}

func (p *passageView) focusMessage(previousUser bool) tea.Cmd {
	if p.window.WorkInspection != nil {
		if !previousUser {
			p.focus = passageConversation
		}
		return nil
	}
	page := p.window
	start := len(page.Blocks) - 1
	if previousUser && p.latest.Conversation != nil && page.WorkID == "" {
		page = p.latest
		start = len(page.Blocks) - 1
	} else if len(p.rows) > 0 {
		start = p.rows[len(p.rows)-1].at.block
	}
	match := findTalk
	if previousUser {
		match = findPrompt
	}
	return p.findMessage(page, start, -1, match)
}

type readingMatch uint8

const (
	findTalk readingMatch = iota
	findPrompt
	findFailure
)

func messageIndex(blocks []api.ReviewBlock, start, dir int, match readingMatch, skip api.ReviewBlock) int {
	for i := start; i >= 0 && i < len(blocks); i += dir {
		b := blocks[i]
		switch match {
		case findTalk:
			if b.Source != skip.Source && (isStrip(b) || reply(b)) {
				return i
			}
		case findPrompt:
			if isStrip(b) && b.Source != skip.Source {
				return i
			}
		case findFailure:
			if b.Step != nil && b.Step.State == api.ReviewFailed &&
				(skip.Step == nil || b.Step.ID != skip.Step.ID || b.Source.Turn != skip.Source.Turn || b.Source.NativeThread != skip.Source.NativeThread) {
				return i
			}
		}
	}
	return -1
}

func (p *passageView) selectMessage(page api.ReviewPage, i int) {
	if page.Revision != p.window.Revision || page.OlderCursor != p.window.OlderCursor || page.NewerCursor != p.window.NewerCursor || page.Epoch != p.window.Epoch {
		p.readAt(page, false)
	}
	b := &p.book
	selected := page.Blocks[i]
	i = slices.IndexFunc(b.page.Blocks, func(v api.ReviewBlock) bool {
		return v.Source == selected.Source && v.ID == selected.ID
	})
	if i < 0 {
		return
	}
	place := bytesPlace
	e := b.entries[i]
	if reply(selected) && b.turnDepth(e.turn) == depthOutline {
		i, place = e.turn.header, foldPlace
	} else if e.step != nil {
		i, place = e.step.first, linePlace
	}
	area := p.regionRows()
	if len(area) == 0 || i < 0 {
		return
	}
	index := slices.IndexFunc(area, func(row transcriptRow) bool {
		return row.at.block == i && row.at.place == place
	})
	if index < 0 {
		index = regionIndex(area, transcriptPos{i, place, 0})
	}
	pos := area[index].at
	top := p.viewportTop(area, p.transcriptHeight)
	if index < top {
		top = index
	}
	if size := max(1, p.transcriptHeight); index >= top+size {
		top = index - size + 1
	}
	b.anchor, b.caret, b.verified = pos, pos, nil
	p.cancelScroll()
	p.holdTop(area, top)
	p.focus, p.copy = passageConversation, ""
}

type readingMessageResult struct {
	view    *passageView
	request *api.ReviewPageRequest
	scope   transcriptScope
	page    api.ReviewPage
	index   int
	err     error
}

func (p *passageView) findMessage(page api.ReviewPage, start, dir int, match readingMatch) tea.Cmd {
	p.cancelScroll()
	cancel := p.cancelSeek()
	var skip api.ReviewBlock
	if p.focus == passageConversation && p.book.caret.block >= 0 && p.book.caret.block < len(p.book.page.Blocks) {
		skip = p.book.page.Blocks[p.book.caret.block]
	}
	if i := messageIndex(page.Blocks, start, dir, match, skip); i >= 0 {
		p.selectMessage(page, i)
		return cancel
	}
	cursor := page.OlderCursor
	if dir > 0 {
		cursor = page.NewerCursor
	}
	scope, ok := p.transcriptScope()
	if cursor == "" || !ok || page.Conversation == nil || *page.Conversation != scope.conversation || scope.epoch != page.Epoch {
		return cancel
	}
	if !scrollWitness(page) {
		p.fail(scrollUpgrade)
		return cancel
	}
	request := p.transcriptRequest(scope)
	request.Cursor = cursor
	ctx, stop := context.WithCancel(p.ctx)
	p.seekRequest, p.seekCancel = &request, stop
	client := p.client
	return tea.Batch(cancel, func() tea.Msg {
		defer stop()
		result := readingMessageResult{view: p, request: &request, scope: scope, index: -1}
		req := request
		var cycle transcriptCursorCycle
		for {
			result.page, result.err = transcriptRead(ctx, client, scope, req)
			if result.err != nil {
				return result
			}
			if !scrollWitness(result.page) {
				result.err = errors.New(scrollUpgrade)
				return result
			}
			from := len(result.page.Blocks) - 1
			next := result.page.OlderCursor
			if dir > 0 {
				from, next = 0, result.page.NewerCursor
			}
			result.index = messageIndex(result.page.Blocks, from, dir, match, skip)
			if result.index >= 0 || next == "" {
				return result
			}
			if cycle.repeated(req.Cursor, next) {
				result.err = errors.New("history cursor repeated")
				return result
			}
			req.Cursor = next
		}
	})
}

func (p *passageView) receiveMessage(result readingMessageResult) tea.Cmd {
	if p != result.view || p.seekRequest != result.request {
		return nil
	}
	p.seekCancel()
	p.seekRequest, p.seekCancel = nil, nil
	if p.readingScope() != result.scope {
		return nil
	}
	if result.err != nil {
		p.fail(reviewError(result.err))
		return nil
	}
	if result.index >= 0 {
		p.readAt(result.page, false)
		p.selectMessage(result.page, result.index)
		return p.readBindings()
	}
	return nil
}
