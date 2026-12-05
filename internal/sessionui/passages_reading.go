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
		p.notice = "original selection unavailable"
		return nil
	}
	var text strings.Builder
	for i, wanted := range r.req.Seek.Parts {
		actual := c.Parts[i]
		if actual.Source != wanted.Source || actual.StartByte != wanted.StartByte || actual.EndByte != wanted.EndByte {
			p.notice = "original selection changed"
			return nil
		}
		if i > 0 && wanted.Source != c.Parts[i-1].Source {
			text.WriteByte('\n')
		}
		text.WriteString(wanted.Text)
	}
	if c.Text != text.String() {
		p.notice = "original selection changed"
		return nil
	}
	p.notice = ""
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
		p.notice = "draft changed or unavailable · quote kept in selections"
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
	case "output":
		p.toggleEntry(transcriptPos{block: b.block, place: bytesPlace})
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
	if p.book.anchor != p.book.caret {
		if p.copy == "" {
			return bottom
		}
		actions = []readingAction{{"c", "copy"}, {"q", "quote"}, {"a", "collect quote"}}
	} else {
		if p.selectedDetailBlock() != nil {
			actions = append(actions, readingAction{"d", "inspect"})
		}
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
	switch key {
	case "up", "down":
		dir := -1
		if key == "down" {
			dir = 1
		}
		return true, p.findMessage(p.window, p.book.caret.block+dir, dir, false)
	case "c", "q", "a":
		if p.book.anchor == p.book.caret || p.copy == "" {
			return false, nil
		}
		if key == "c" {
			return true, p.copyText()
		}
		return true, p.sealSelection(key == "q")
	case "t", "enter":
		if key == "enter" && (p.book.caret.place != changesPlace || p.book.anchor != p.book.caret) {
			return false, nil
		}
		if key == "enter" && (p.book.caret.block >= len(p.book.entries) || !p.book.entries[p.book.caret.block].changes) {
			return false, nil
		}
		if b := p.selectedLiveBlock(); b != nil {
			if turn, ok := recordedTurn(p.window, *b); ok {
				return true, p.openPassageDiff("edits", turn)
			}
		}
		return true, nil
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
	return p.findMessage(page, start, -1, previousUser)
}

func messageIndex(blocks []api.ReviewBlock, start, dir int, user bool, skip api.ReviewSource) int {
	for i := start; i >= 0 && i < len(blocks); i += dir {
		b := blocks[i]
		if b.Source != skip && b.Source.Kind == "item" && (b.Source.IsPrompt() || !user && b.Source.IsReply()) {
			return i
		}
	}
	return -1
}

func (p *passageView) selectMessage(page api.ReviewPage, i int) {
	if page.Revision != p.window.Revision || page.OlderCursor != p.window.OlderCursor || page.NewerCursor != p.window.NewerCursor || page.Epoch != p.window.Epoch {
		p.showPage(page, false)
	}
	b := &p.book
	pos := transcriptPos{i, bytesPlace, 0}
	e := b.entries[i]
	if e.work && e.over {
		b.folds[b.page.Blocks[e.stretch].ID] = true
		b.laid = nil
	}
	area := p.regionRows()
	if len(area) == 0 {
		return
	}
	index := regionIndex(area, pos)
	for index < len(area)-1 && area[index].spacer {
		index++
	}
	pos = area[index].at
	top := regionIndex(area, b.top)
	if p.follow && len(p.rows) > 0 {
		top = regionIndex(area, p.rows[0].at)
	}
	if index < top {
		top = index
	}
	if size := max(1, len(p.rows)); index >= top+size {
		top = index - size + 1
	}
	b.anchor, b.caret, b.top, b.verified = pos, pos, area[top].at, nil
	p.focus, p.follow, p.copy = passageConversation, false, ""
}

type readingMessageResult struct {
	view    *passageView
	request *api.ReviewPageRequest
	scope   transcriptScope
	page    api.ReviewPage
	index   int
	err     error
}

func (p *passageView) findMessage(page api.ReviewPage, start, dir int, user bool) tea.Cmd {
	cancel := p.cancelSeek()
	var skip api.ReviewSource
	if p.focus == passageConversation && p.book.caret.block >= 0 && p.book.caret.block < len(p.book.page.Blocks) && !user {
		skip = p.book.page.Blocks[p.book.caret.block].Source
	}
	if i := messageIndex(page.Blocks, start, dir, user, skip); i >= 0 {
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
			from := len(result.page.Blocks) - 1
			next := result.page.OlderCursor
			if dir > 0 {
				from, next = 0, result.page.NewerCursor
			}
			result.index = messageIndex(result.page.Blocks, from, dir, user, skip)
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
		p.notice = reviewError(result.err)
		return nil
	}
	if result.index >= 0 {
		p.showPage(result.page, false)
		p.selectMessage(result.page, result.index)
		return p.readBindings()
	}
	return nil
}
