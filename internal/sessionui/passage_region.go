package sessionui

import (
	tea "charm.land/bubbletea/v2"
	"errors"
	"fmt"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
	"slices"
	"strings"
)

func (p *passageView) accept(r passageRead) tea.Cmd {
	if r.view != p {
		return nil
	}
	if r.kind == passageLatest {
		p.latestReading = false
	}
	if r.kind == passageOlder || r.kind == passageNewer {
		p.reading = false
	}
	if (r.kind == passageOlder || r.kind == passageNewer || r.kind == passageWorkLatest || r.kind == passageQueueEdit || r.kind == passageUsageLimits) && r.window != p.windowGeneration {
		return nil
	}
	if r.kind == passageUsageLimits {
		if p.work == nil || p.work.detail != "usage limits" {
			return nil
		}
		profile := r.page.UsageLimits
		if r.err != nil || profile == nil || r.page.Target == nil || p.latest.Target == nil ||
			*r.page.Target != *p.latest.Target || r.page.Conversation == nil || r.req.Conversation == nil ||
			*r.page.Conversation != *r.req.Conversation || r.req.Epoch != r.page.Epoch || p.latest.Epoch != r.page.Epoch ||
			profile.Key != r.page.Target.Profile || profile.Provider != r.page.Target.Foreground.Provider {
			p.work.limits = []string{"allowance unavailable for this account"}
			return nil
		}
		p.work.limits = ConversationUsageLines(*profile, p.browser.now)
		if profile.State == api.QuotaReady && strings.EqualFold(api.TrimPromptText(p.plainComposerText()), "/usage-limits") {
			words, _ := p.editorText()
			return p.changeEditor(0, passageDraftSize(*words), nil)
		}
		return nil
	}
	if r.req.Seek != nil {
		if p.seekRequest == nil || r.req.Seek != p.seekRequest.Seek {
			return nil
		}
		p.seekCancel()
		p.seekRequest, p.seekCancel = nil, nil
	}
	if r.err == nil && (!p.matchesWorkPage(r.page, r.req) ||
		(r.kind == passageWorkLatest || r.kind == passageQueueEdit) && (p.latest.Epoch != r.req.Epoch || p.latest.Conversation == nil ||
			r.req.Conversation == nil || *p.latest.Conversation != *r.req.Conversation)) {
		r.err = &fleetclient.Failure{Code: "ReviewWorkScopeUnavailable", Message: "work output identity changed"}
	}
	if r.kind == passageQueueEdit {
		if p.work == nil || p.work.confirm == nil || p.work.confirm.offer.Target != r.req.WorkID {
			return nil
		}
		row := r.page.QueuedMessage
		if r.err != nil || row == nil {
			p.work.confirm = nil
			p.workNotice = "queued message changed · choose it again"
			return nil
		}
		confirm := p.work.confirm
		confirm.queueBase = row.Digest
		confirm.form.values = map[string]string{"text": row.Text}
		confirm.form.caret = len(row.Text)
		if row.RichEdit {
			confirm.openQueueEdit(*row)
		}
		return nil
	}
	if r.kind == passageLatest {
		p.latestFailure = ""
		if r.err != nil {
			p.latestFailure = "offline"
		}
	}
	if r.err != nil {
		if r.kind == passageLatest {
			p.workCurrent = false
		}
		var failure *fleetclient.Failure
		if errors.As(r.err, &failure) {
			switch failure.Code {
			case "TerminalTargetChanged", "SessionNotFound", "SessionIdentityMismatch":
				if r.kind == passageLatest {
					p.checkoutTargetGone()
				}
				p.notice = "source offline"
			case "ReviewPositionUnavailable":
				p.notice = "original position unavailable"
			case "PassageProtocolMismatch", "PassageWorkerMismatch", "ReviewSourceBusy", "ReviewWindowExpired", "ReviewWorkScopeUnavailable":
				if r.kind == passageLatest {
					p.latestFailure = "unavailable"
				}
				p.notice = failure.Message
			default:
				p.notice = "source offline"
			}
		}
		if r.kind == passageLatest {
			return p.tick()
		}
		return nil
	}
	switch r.kind {
	case passageLatest:
		previous, next := p.latest, &r.page
		p.workCurrent = next.Target != nil && next.Epoch != "" && next.Session == p.ref.SessionRef() &&
			next.Target.Session == next.Session && next.Target.PaneID == p.ref.PaneID
		sameLive := p.workCurrent && previous.Target != nil && *next.Target == *previous.Target
		samePane := next.Session == p.ref.SessionRef() && next.Session == previous.Session &&
			next.Target == nil && previous.Target == nil && next.Activity == "offline" && previous.Activity == "offline"
		same := (sameLive || samePane) && next.Conversation != nil && previous.Conversation != nil &&
			*next.Conversation == *previous.Conversation && next.Epoch != "" && next.Epoch == previous.Epoch
		if next.Unchanged || next.RetainBlocks != nil || next.BaseRevision != "" {
			valid := same && r.req.Since != "" && r.req.Since == previous.Revision
			switch {
			case next.Unchanged && valid && next.Revision == previous.Revision && next.RetainBlocks == nil && next.BaseRevision == "":
				p.receiveWorktreeDraft(next)
				p.latest.RecalledNotes = next.RecalledNotes
				p.latest.PromptSuggestion = next.PromptSuggestion
				p.latest.Capabilities = next.Capabilities
				p.latest.WorkspaceCWD = next.WorkspaceCWD
				p.latest.ReadRevision = next.ReadRevision
				p.latest.Lifecycle = next.Lifecycle
				if p.visible() && p.follow && !p.drag {
					p.window.ReadRevision = next.ReadRevision
					p.window.Lifecycle = next.Lifecycle
				}
				p.recheckDiff()
				checkout := p.refreshWorkspace(next.WorkspaceCWD)
				if checkout == nil {
					checkout = p.checkoutAfterLatest(false)
				}
				return tea.Batch(p.tick(), p.flushEditor(), checkout)
			case p.workCurrent && !next.Unchanged && valid && r.req.Delta && next.BaseRevision == previous.Revision &&
				next.RetainBlocks != nil && *next.RetainBlocks >= 0 && *next.RetainBlocks <= len(previous.Blocks):
				next.Blocks = append(slices.Clone(previous.Blocks[:*next.RetainBlocks]), next.Blocks...)
			default:
				p.workCurrent = false
				p.latest.Revision = ""
				p.notice = "conversation window changed · refreshing"
				return p.tick()
			}
		}
		if p.notice == "conversation window changed · refreshing" || p.notice == "source offline" {
			p.notice = ""
		}
		if r.page.Editor != nil && p.latest.Editor != nil && r.page.Epoch == p.latest.Epoch &&
			r.page.Editor.Revision < p.latest.Editor.Revision {
			r.page.Editor, r.page.EditorRevision = p.latest.Editor, p.latest.EditorRevision
		}
		finished := p.latest.Activity == "working" && r.page.Activity != "" && r.page.Activity != "working"
		p.latest = r.page
		if p.answer != nil && p.answer.ResponseMode == "message" && p.answerManaged && next.Activity != "offline" {
			p.answerManaged = p.currentMessageQuestion()
		}
		if picker := p.attachmentPicker; picker != nil && picker.cancelCapture != nil &&
			(!sameLive || next.Epoch != previous.Epoch || picker.question != nil && !p.questionAllowsFiles()) {
			picker.cancelCapture()
		}
		p.pruneQuestions()
		p.recheckDiff()
		p.observeEditor(r.page.Editor)
		p.receiveWorktreeDraft(&r.page)
		var bindings tea.Cmd
		if p.visible() && p.follow && !p.drag {
			p.showPage(r.page, true)
			bindings = p.readBindings()
		}
		var rendered tea.Cmd
		if p.visible() && p.follow && r.page.ReadRevision != "" && r.page.ReadRevision != p.readAttempted {
			rendered = func() tea.Msg { return passageRendered{p} }
		}
		checkout := p.refreshWorkspace(r.page.WorkspaceCWD)
		if checkout == nil {
			checkout = p.checkoutAfterLatest(finished)
		}
		return tea.Batch(p.tick(), p.flushEditor(), bindings, checkout, rendered)
	case passageOlder, passageNewer:
		p.showPage(r.page, r.kind == passageOlder)
		return p.readBindings()
	case passageWorkLatest:
		if p.work != nil {
			if p.work.id != r.req.WorkID {
				return nil
			}
			p.work = nil
		}
		if p.reveal == nil {
			p.reveal = &passageReturn{p.book, p.window, p.focus, p.follow}
		}
		p.showPage(r.page, true)
		p.follow, p.focus, p.notice = false, passageConversation, ""
		if len(r.page.Blocks) == 0 && r.page.WorkInspection == nil {
			p.notice = "no output retained for this work"
		}
	case passageSeal, passageJump:
		switch r.page.SeekState {
		case "finding":
			request := r.req
			seek := *request.Seek
			seek.Continuation = r.page.Continuation
			request.Seek = &seek
			p.notice = "finding original…"
			return p.readPage(r.kind, request)
		case "found":
			if r.kind == passageSeal && r.page.Citation != nil && r.page.Citation.WorkID == r.req.WorkID {
				p.shelf = append(p.shelf, *r.page.Citation)
				p.row, p.focus = len(p.shelf)-1, passageShelf
				p.notice = ""
				return nil
			}
			if r.kind == passageJump {
				before := passageReturn{p.book, p.window, p.focus, p.follow}
				p.showPage(r.page, false)
				if p.highlight(r.req.Seek.Parts) {
					if p.reveal == nil {
						p.reveal = &before
					}
					p.follow, p.focus = false, passageConversation
					p.notice = ""
					return p.readBindings()
				}
				p.book, p.window = before.book, before.window
			}
		}
		p.notice = "original position unavailable"
	}
	return nil
}

func (p *passageView) matchesWorkPage(page api.ReviewPage, request api.ReviewPageRequest) bool {
	if page.WorkID != request.WorkID {
		return false
	}
	if inspect := page.WorkInspection; inspect != nil && (request.WorkID == "" || !request.Latest ||
		!inspect.Matches(request.WorkID) || len(page.Blocks) != 0 || page.Citation != nil ||
		page.OlderCursor != "" || page.NewerCursor != "") {
		return false
	}
	return request.WorkID == "" || page.Session == p.ref.SessionRef() &&
		request.Conversation != nil && page.Conversation != nil && *request.Conversation == *page.Conversation &&
		(request.Epoch == "" || page.Epoch == request.Epoch) &&
		!slices.ContainsFunc(page.Blocks, func(block api.ReviewBlock) bool { return block.WorkID != request.WorkID })
}

func (p *passageView) showPage(page api.ReviewPage, atEnd bool) {
	if p.window.WorkID != page.WorkID || page.WorkInspection == nil {
		p.inspectionTop = 0
	}
	p.window = page
	p.book = capturedPage(page)
	if atEnd && len(p.book.page.Blocks) > 0 {
		last := len(p.book.page.Blocks) - 1
		p.book.top = bookPos{last, len(p.book.page.Blocks[last].VisibleText)}
	}
}

func (p *passageView) highlight(parts []api.ReviewAnchor) bool {
	var first, last bookPos
	for i, part := range parts {
		found := false
		for j, block := range p.book.page.Blocks {
			end := block.StartByte + len(block.VisibleText)
			if block.Source != part.Source || part.StartByte < block.StartByte || part.EndByte > end {
				continue
			}
			if i == 0 {
				first = bookPos{j, part.StartByte - block.StartByte}
			}
			last = bookPos{j, part.EndByte - block.StartByte}
			found = true
			break
		}
		if !found {
			return false
		}
	}
	p.book.anchor, p.book.caret, p.book.top = first, last, first
	return len(parts) != 0
}

func (p *passageView) saveSelection() tea.Cmd {
	var parts []api.ReviewAnchor
	total := 0
	for selected := range p.book.selected {
		block := p.book.page.Blocks[selected.block]
		if !block.Sealed || block.Source.Kind != "item" {
			p.notice = "wait for the reply to finish"
			return nil
		}
		excerpt := block.VisibleText[selected.start:selected.end]
		total += len(excerpt)
		parts = append(parts, api.ReviewAnchor{
			Source: block.Source, StartByte: block.StartByte + selected.start,
			EndByte: block.StartByte + selected.end, Text: excerpt,
		})
	}
	if len(parts) == 0 {
		return nil
	}
	if total+len(parts)-1 > api.ReviewTextLimit {
		p.notice = "select a shorter passage"
		return nil
	}
	cancel := p.cancelSeek()
	p.notice = "saving passage…"
	return tea.Batch(cancel, p.read(passageSeal, "", &api.ReviewSeek{Seal: true, Parts: parts}))
}

func (p *passageView) jump(citation api.ReviewCitation) tea.Cmd {
	if len(citation.Parts) == 0 {
		return nil
	}
	p.sendAfterEdit = nil
	cancel := p.cancelSeek()
	p.windowGeneration++
	source := citation.Parts[0].Source
	if source.Kind == "terminal" && p.latest.Conversation != nil {
		p.detail = &passageDetail{title: "terminal excerpt · " + citation.Route.Handle() + " pane " + displaytext.SingleLine(source.PaneID), conversation: *p.latest.Conversation, epoch: p.latest.Epoch, block: &api.ReviewBlock{VisibleText: citation.Text}}
		return cancel
	}
	scope := p.latest.Conversation
	if scope == nil || !scope.MatchesAccount(source.Provider, source.Account) || source.Thread != scope.Thread {
		return tea.Batch(cancel, p.resolveCitation(citation))
	}
	p.notice = "finding original…"
	return tea.Batch(cancel, p.readScoped(passageJump, "", &api.ReviewSeek{Parts: citation.Parts}, citation.WorkID))
}

func (p *passageView) scroll(delta int) tea.Cmd {
	if p.window.WorkInspection != nil {
		p.inspectionTop = max(0, p.inspectionTop+delta)
		return nil
	}
	if len(p.book.page.Blocks) == 0 || p.drag {
		return nil
	}
	area := p.book.window(p.textW-p.speakerWidth(), p.book.top, max(1, min(p.height, absDelta(delta))))
	at := area.rowOf(p.book.top)
	next := at + delta
	if !p.reading {
		switch {
		case next < 0 && p.window.OlderCursor != "":
			p.follow = false
			return p.read(passageOlder, p.window.OlderCursor, nil)
		case next > len(area)-1 && p.window.NewerCursor != "":
			p.follow = false
			return p.read(passageNewer, p.window.NewerCursor, nil)
		}
	}
	p.book.top = area[max(0, min(len(area)-1, next))].pos()
	p.follow = delta > 0 && next >= len(area)-1 && p.window.NewerCursor == "" && p.reveal == nil
	return nil
}

func absDelta(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func (p *passageView) pointer(msg tea.MouseMsg) tea.Cmd {
	hit := p.gitHit
	p.gitHit = nil
	m := msg.Mouse()
	painted := p.familyShelf.painted
	p.familyShelf.painted = passageHit{}
	if p.work != nil || p.answer != nil {
		p.familyShelf.press = passageHit{}
		return nil
	}
	switch event := msg.(type) {
	case tea.MouseWheelMsg:
		if p.familyShelf.tree != nil && p.onShelf(m.X) {
			if event.Button == tea.MouseWheelDown {
				return p.treeKey("down")
			}
			if event.Button == tea.MouseWheelUp {
				return p.treeKey("up")
			}
			return nil
		}
		if event.Button == tea.MouseWheelUp {
			return p.scroll(-3)
		}
		if event.Button == tea.MouseWheelDown {
			return p.scroll(3)
		}
	case tea.MouseClickMsg:
		p.familyShelf.press = passageHit{}
		p.familyShelf.pressChanged = false
		if event.Button != tea.MouseLeft {
			return nil
		}
		if p.promptClick.text.RunID != "" {
			if p.promptClick == p.promptHit {
				cmd, _ := p.takePrompt(false)
				return cmd
			}
			return nil
		}
		if hit := hitFamily(p.familyShelf.hits, m.X, m.Y); hit.target.kind != 0 || painted.target.kind != 0 {
			if hit != painted {
				p.notice = listingChanged
				return nil
			}
			p.familyShelf.press = painted
			return nil
		}
		if p.familyShelf.tree != nil {
			if !p.onShelf(m.X) {
				p.familyShelf.tree = nil
			}
			return nil
		}
		if hit != nil {
			if hit.generation != p.gitReview || p.checkout == nil || p.checkout.Folder != hit.folder || p.checkout.Repository == nil || !p.onShelf(m.X) {
				return nil
			}
			repo := p.checkout.Repository
			if hit.file.Path == "" && m.Y == p.gitHeadingY && repo.Changed > 0 {
				return p.checkoutReview(nil)
			}
			if file, ok := p.gitFiles[m.Y]; ok && file == hit.file && slices.ContainsFunc(repo.Files, func(row checkout.SizedFile) bool { return row.File == file }) {
				return p.checkoutReview(&file)
			}
			return nil
		}
		for _, chip := range p.chips {
			if m.Y == chip.y && m.X >= chip.x && m.X < chip.x+chip.width {
				if chip.quote != nil {
					p.openCodeQuote(*chip.quote)
					return nil
				}
				return p.jump(chip.citation)
			}
		}
		if p.copy != "" && m.X >= p.startX && m.X < p.startX+4 && m.Y == p.copyY {
			return p.copyText()
		}
		if p.onShelf(m.X) && m.Y >= p.shelfY && m.Y < p.shelfY+p.shelfRows {
			p.row, p.focus = p.shelfFirst+m.Y-p.shelfY, passageShelf
			p.familyShelf.selected = pointerTarget{}
			if m.X < p.shelfX+3 {
				return p.jump(p.shelf[p.row])
			}
			return nil
		}
		if p.onShelf(m.X) {
			return nil
		}
		if m.X >= p.startX && m.X < p.startX+p.textW && m.Y >= p.composerY && p.composerY >= 0 {
			p.focus = passageEditor
			return nil
		}
		if m.Y < p.startY || m.Y >= p.startY+len(p.rows) || m.X < p.startX+p.speakerWidth() || m.X >= p.startX+p.textW {
			return nil
		}
		p.drag = true
		p.save = m.Mod&tea.ModAlt != 0
		p.book.anchor = p.book.atX(p.rows[m.Y-p.startY], m.X-p.startX-p.speakerWidth())
		p.book.caret = p.book.anchor
		if p.selectedApp() != nil || p.selectedDetailBlock() != nil || p.selectedForkTurn() != "" || p.selectedOutputBlock() != nil {
			p.focus = passageConversation
		}
		p.copy = ""
	case tea.MouseMotionMsg:
		if p.drag && len(p.rows) != 0 {
			row := p.rows[max(0, min(len(p.rows)-1, m.Y-p.startY))]
			p.book.caret = p.book.atX(row, max(0, m.X-p.startX-p.speakerWidth()))
		}
	case tea.MouseReleaseMsg:
		if pressed := p.familyShelf.press; pressed.target.kind != 0 {
			p.familyShelf.press = passageHit{}
			if event.Button != tea.MouseLeft || !pressed.contains(m.X, m.Y) {
				return nil
			}
			p.paint()
			if p.familyShelf.pressChanged || pressed != painted || pressed != hitFamily(p.familyShelf.hits, m.X, m.Y) {
				p.notice = listingChanged
				return nil
			}
			return p.activateFamily(pressed.target)
		}
		if p.drag && event.Button == tea.MouseLeft {
			p.drag = false
			if len(p.rows) != 0 {
				row := p.rows[max(0, min(len(p.rows)-1, m.Y-p.startY))]
				p.book.caret = p.book.atX(row, max(0, m.X-p.startX-p.speakerWidth()))
			}
			// Keep the painted rows under the pointer until the release has been read.
			p.copy = p.book.selectedText()
			if (p.focus == passageConversation || p.copy != "") && len(p.rows) != 0 {
				p.book.top = p.rows[0].pos()
				p.follow = false
			}
			if p.save {
				return p.saveSelection()
			}
		}
	}
	return nil
}

func (p *passageView) moveCaret(key string) {
	if len(p.book.page.Blocks) == 0 {
		return
	}
	caret := p.book.caret
	plain := strings.TrimPrefix(key, "shift+")
	if plain == "up" || plain == "down" {
		rows := p.book.window(p.textW-p.speakerWidth(), caret, 1)
		at := rows.rowOf(caret)
		step := -1
		if plain == "down" {
			step = 1
		}
		caret = rows[max(0, min(len(rows)-1, at+step))].pos()
	} else {
		text := p.book.page.Blocks[caret.block].VisibleText
		if plain == "left" {
			if caret.offset > 0 {
				caret.offset = prevByte(text, caret.offset)
			} else if caret.block > 0 {
				caret.block--
				caret.offset = len(p.book.page.Blocks[caret.block].VisibleText)
			}
		} else if caret.offset < len(text) {
			caret.offset = nextByte(text, caret.offset)
		} else if caret.block+1 < len(p.book.page.Blocks) {
			caret.block++
			caret.offset = 0
		}
	}
	p.book.caret, p.book.top, p.follow = caret, caret, false
	if plain == key {
		p.book.anchor = caret
	}
}

func (p *passageView) speakerWidth() int {
	if p.textW < 32 {
		return 0
	}
	return 8
}

func (p *passageView) line(row blockSpan, y int) string {
	block := p.book.page.Blocks[row.block]
	index := p.book.blockCells(row.block)
	lo, hi := p.book.sorted()
	selected := p.drag || p.copy != "" || p.reveal != nil || p.jumpBack || p.focus == passageConversation
	style := ansi.Style{}.Reverse(true)
	var text strings.Builder
	var binding api.ReviewBinding
	if p.window.WorkID == "" {
		binding = p.bindings[api.ReviewBindingItem{Turn: block.Source.Turn, Item: block.Source.Item}]
	}
	column := 0
	for start := row.start; start < row.end; {
		end := index.next(start)
		shown, width := displayCell(block.VisibleText[start:end], index[start], column)
		if selected && comparePos(lo, bookPos{row.block, start}) <= 0 && comparePos(bookPos{row.block, start}, hi) < 0 {
			shown = style.Styled(shown)
		}
		if len(binding.Markers) == len(binding.Citations) {
			for i, marker := range binding.Markers {
				relative := marker - block.StartByte
				if relative < 0 {
					continue
				}
				label := fmt.Sprintf("[%d]", i+1)
				if start >= relative && start < relative+len(label) && relative+len(label) <= len(block.VisibleText) &&
					block.VisibleText[relative:relative+len(label)] == label {
					shown = ansi.Style{}.UnderlineStyle(ansi.UnderlineSingle).Styled(shown)
					p.chips = append(p.chips, passageChip{x: p.startX + p.speakerWidth() + column, y: y, width: width, citation: binding.Citations[i]})
					break
				}
			}
		}
		text.WriteString(shown)
		column += width
		start = end
	}
	rendered := text.String()
	if block.Source.Kind == "pane-output" && block.Source.ItemKind == "sessionBoundary" {
		return ansi.Style{}.Faint().Italic(true).Styled(rendered)
	}
	if block.Source.IsPrompt() {
		return ansi.Style{}.Bold().Styled(rendered)
	}
	if block.Source.Kind == "item" && !block.Source.IsReply() {
		return ansi.Style{}.Faint().Styled(rendered)
	}
	return rendered
}

func (p *passageView) paintRegion(height int, place func(int, int, int, string)) {
	dim := ansi.Style{}.Faint()
	window := p.book.window(p.textW-p.speakerWidth(), p.book.top, height-1)
	top := window.rowOf(p.book.top)
	if p.follow {
		top = max(0, len(window)-height)
	}
	// Card captions map to the end of the source span. They never
	// enter the selectable text or move a later conversation item.
	var captions map[int]string
	for _, span := range window[top:min(len(window), top+height)] {
		p.rows = append(p.rows, span)
		block := p.book.page.Blocks[span.block]
		if q := block.MessageQuestion; q != nil && !block.MoreInItem && span.end == len(block.VisibleText) {
			if captions == nil {
				captions = make(map[int]string)
			}
			captions[len(p.rows)] = messageQuestionCardLabel(q)
			p.rows = append(p.rows, blockSpan{span.block, span.end, span.end})
		}
	}
	skipped := 0
	if p.follow {
		skipped = max(0, len(p.rows)-height)
	}
	p.rows = p.rows[skipped:min(len(p.rows), skipped+height)]
	if p.follow {
		p.startY += height - len(p.rows)
	}
	if len(p.rows) > 0 && !p.blurred && p.window.WorkID == "" && p.follow {
		p.readPainted = p.window.ReadRevision
		if lifecycle := p.window.Lifecycle; lifecycle != nil && lifecycle.Read != nil {
			for _, span := range p.rows {
				block := p.book.page.Blocks[span.block]
				if block.Sealed && block.Source.Turn == lifecycle.LatestRunID && (block.Source.ItemKind == "assistant" || block.Source.ItemKind == "agentMessage" || block.Source.ItemKind == "plan") {
					p.appPainted = lifecycle.CompletedRevision
					break
				}
			}
		}
	}
	for row, span := range p.rows {
		y := p.startY + row
		gutter := p.speakerWidth()
		if caption := captions[skipped+row]; caption != "" {
			place(p.startX+gutter, y, p.textW-gutter, dim.Styled(caption))
			continue
		}
		if gutter > 0 && span.start == 0 {
			block := p.book.page.Blocks[span.block]
			source := block.Source
			label := ""
			switch {
			case block.Warning:
				label = "warning"
			case source.IsPrompt():
				label = "you"
			case source.IsReply():
				label = strings.ToLower(source.Provider)
			case source.ItemKind == "warning" || source.ItemKind == "error":
				label = source.ItemKind
			}
			place(p.startX, y, gutter-1, dim.Styled(label))
		}
		place(p.startX+gutter, y, p.textW-gutter, p.line(span, y))
	}
}
