package sessionui

import (
	tea "charm.land/bubbletea/v2"
	"cmp"
	"errors"
	"fmt"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
	"image/color"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

func (p *passageView) accept(r passageRead) tea.Cmd {
	if r.view != p || r.originEpoch != p.readEpoch() {
		return nil
	}
	if r.kind == passageLatest {
		p.latestReading = false
		if r.parked {
			// Keep the original editor and effects bound to their visit. The
			// read-only transcript can still follow the app on its new writer.
			p.parkedEpoch, p.workCurrent = r.page.Epoch, false
			p.fail("provider changed · following read-only · check the original action")
			if p.canKeepParkedDraft() {
				p.fail("provider changed · following read-only · /stash keeps your unsent draft")
			}
			if p.follow && !p.drag && (p.visible() || p.window.Conversation == nil) {
				p.showPage(r.page, true)
			}
			return p.tick()
		}
		if r.currentVisit && r.err == nil {
			p.parkedEpoch = ""
		}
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
		if command, _ := p.draftCommand(p.composerDraft()); profile.State == api.QuotaReady && command == commandUsage {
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
			p.workNotice, p.workNoticeFailed = "queued message changed · choose it again", true
			p.fail(p.workNotice)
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
		p.latestFailure, p.sourceProblem = "", ""
	}
	if r.err != nil {
		reason := "source offline"
		failureState := "offline"
		var failure *fleetclient.Failure
		if errors.As(r.err, &failure) {
			switch failure.Code {
			case "TerminalTargetChanged", "SessionNotFound", "SessionIdentityMismatch":
				if r.kind == passageLatest {
					if failure.Code == "TerminalTargetChanged" && p.local.Recipient != nil {
						failureState, reason = "source changed", "source changed · saved draft kept for its original session"
					}
				}
			case "ReviewPositionUnavailable":
				reason = "original position unavailable"
			case "PassageProtocolMismatch", "PassageWorkerMismatch", "ReviewSourceBusy", "ReviewWindowExpired", "ReviewWorkScopeUnavailable":
				failureState, reason = "unavailable", reviewError(r.err)
			}
		}
		if r.kind == passageLatest {
			p.workCurrent, p.latestFailure, p.sourceProblem = false, failureState, reason
			return p.tick()
		}
		p.fail(reason)
		return nil
	}
	switch r.kind {
	case passageLatest:
		previous, next := p.latest, &r.page
		wasCurrent := p.workCurrent
		p.workCurrent = next.Target != nil && next.Epoch != "" && next.Session == p.ref.SessionRef() &&
			next.Target.Session == next.Session && next.Target.PaneID == p.ref.PaneID
		sameLive := p.workCurrent && previous.Target != nil && *next.Target == *previous.Target
		samePane := next.Session == p.ref.SessionRef() && next.Session == previous.Session &&
			next.Target == nil && previous.Target == nil && next.Activity == "offline" && previous.Activity == "offline"
		same := (sameLive || samePane) && next.Conversation != nil && previous.Conversation != nil &&
			*next.Conversation == *previous.Conversation && next.Epoch != "" && next.Epoch == previous.Epoch
		previousOffer := previous.ResumeCompaction
		if !same || !wasCurrent {
			previousOffer = nil
		}
		if next.Unchanged || next.RetainBlocks != nil || next.BaseRevision != "" {
			valid := same && r.req.Since != "" && r.req.Since == previous.Revision
			switch {
			case next.Unchanged && valid && next.Revision == previous.Revision && next.RetainBlocks == nil && next.BaseRevision == "":
				p.receiveWorktreeDraft(next)
				if p.visible() && p.latest.WorkspaceCWD != next.WorkspaceCWD {
					p.browser.side.invalidate()
				}
				p.latest.Turns, p.latest.Clock = next.Turns, next.Clock
				p.latest.RecalledNotes = next.RecalledNotes
				p.latest.PromptSuggestion = next.PromptSuggestion
				p.latest.ResumeCompaction = next.ResumeCompaction
				p.observeCompaction(previousOffer)
				p.latest.Capabilities = next.Capabilities
				p.latest.WorkspaceCWD = next.WorkspaceCWD
				p.latest.ReadRevision = next.ReadRevision
				p.latest.Lifecycle = next.Lifecycle
				p.rememberRecipient()
				if p.visible() && p.follow && !p.drag {
					p.window.Turns, p.window.Clock = next.Turns, next.Clock
					p.window.ReadRevision = next.ReadRevision
					p.window.Lifecycle = next.Lifecycle
				}
				p.recheckDiff()
				if p.workCurrent && next.WorkspaceCWD != "" {
					p.cwd = next.WorkspaceCWD
				}
				return tea.Batch(p.receivedPage(previous), p.tick(), p.flushEditor())
			case p.workCurrent && !next.Unchanged && valid && r.req.Delta && next.BaseRevision == previous.Revision &&
				next.RetainBlocks != nil && *next.RetainBlocks >= 0 && *next.RetainBlocks <= len(previous.Blocks):
				next.Blocks = append(slices.Clone(previous.Blocks[:*next.RetainBlocks]), next.Blocks...)
			default:
				p.workCurrent = false
				p.latest.Revision = ""
				p.latestFailure, p.sourceProblem = "refreshing", "conversation window changed · refreshing"
				return p.tick()
			}
		}
		if r.page.Editor != nil && p.latest.Editor != nil && r.page.Epoch == p.latest.Epoch &&
			r.page.Editor.Revision < p.latest.Editor.Revision {
			r.page.Editor, r.page.EditorRevision = p.latest.Editor, p.latest.EditorRevision
		}
		if p.visible() {
			switch {
			case p.latest.WorkspaceCWD != r.page.WorkspaceCWD:
				p.browser.side.invalidate()
			case p.latest.Activity == "working" && r.page.Activity != "" && r.page.Activity != "working":
				p.browser.side.owe()
			}
		}
		p.latest = r.page
		if p.journal == "" && !p.localUnavailable && p.workCurrent && p.latest.Editor != nil {
			p.readLocal()
		}
		p.rememberRecipient()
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
		p.observeCompaction(previousOffer)
		var bindings tea.Cmd
		if p.visible() && p.follow && !p.drag {
			p.showPage(r.page, true)
			bindings = p.readBindings()
		}
		// A reader inspecting the latest window keeps addresses across deltas.
		// If the live page drops an endpoint, its frozen page still owns that text.
		if p.visible() && !p.follow && !p.drag && same && p.reveal == nil && p.window.WorkID == "" && p.window.Revision == previous.Revision {
			old := p.book
			if len(old.entries) > 0 {
				oldWindow := p.window
				p.showPage(*next, false)
				positions := []*transcriptPos{&p.book.top, &p.book.caret, &p.book.anchor}
				keep := true
				for k, pos := range []transcriptPos{old.top, old.caret, old.anchor} {
					was := old.page.Blocks[pos.block]
					i := slices.IndexFunc(p.book.page.Blocks, func(v api.ReviewBlock) bool {
						return v.Source == was.Source && v.ID == was.ID && v.StartByte == was.StartByte && len(v.VisibleText) >= pos.offset
					})
					if i < 0 {
						keep = false
						break
					}
					*positions[k] = transcriptPos{i, pos.place, pos.offset}
				}
				if keep {
					before, after := old.entries[old.top.block].turn, p.book.entries[p.book.top.block].turn
					if before.live && !after.live && old.turnDepth(before) >= depthWork {
						p.book.folds[after.key] = old.turnDepth(before)
					}
					if old.anchor != old.caret {
						p.regionRows()
						keep = p.book.selectedText() == old.selectedText()
					}
				}
				if !keep {
					p.window, p.book = oldWindow, old
				}
			}
		}

		var rendered tea.Cmd
		if p.visible() && p.follow && r.page.ReadRevision != "" && r.page.ReadRevision != p.readAttempted {
			rendered = func() tea.Msg { return passageRendered{p} }
		}
		if p.workCurrent && next.WorkspaceCWD != "" {
			p.cwd = next.WorkspaceCWD
		}
		return tea.Batch(p.receivedPage(previous), p.tick(), p.flushEditor(), bindings, rendered)
	case passageOlder, passageNewer:
		p.showPage(r.page, r.kind == passageOlder)
		return p.readBindings()
	case passageWorkLatest:
		if p.work != nil {
			if p.work.id != r.req.WorkID || !p.workScope(p.work.target, p.work.epoch) {
				return nil
			}
			p.work = nil
		}
		if p.reveal == nil {
			p.reveal = &passageReturn{p.book, p.window, p.focus, p.follow}
		}
		p.showPage(r.page, true)
		p.follow, p.focus = false, passageConversation
		if len(r.page.Blocks) == 0 && r.page.WorkInspection == nil {
			p.fail("no output retained for this work")
		}
	case passageSeal, passageJump:
		switch r.page.SeekState {
		case "finding":
			request := r.req
			seek := *request.Seek
			seek.Continuation = r.page.Continuation
			request.Seek = &seek
			return p.readPage(r.kind, request)
		case "found":
			if r.kind == passageSeal {
				return p.receiveSelection(r)
			}
			if r.kind == passageJump {
				before := passageReturn{p.book, p.window, p.focus, p.follow}
				p.showPage(r.page, false)
				if p.highlight(r.req.Seek.Parts) {
					if p.reveal == nil {
						p.reveal = &before
					}
					p.follow, p.focus = false, passageConversation

					return p.readBindings()
				}
				p.book, p.window = before.book, before.window
			}
		}
		p.fail("original position unavailable")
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
	old := p.book
	p.window = page
	page = capturedPage(page).page
	b := transcriptBook{page: page, entries: entries(page), cache: make(map[layoutKey]blockLayout), depth: old.depth, folds: old.folds, bodies: old.bodies}
	if b.folds == nil || p.book.page.Epoch != page.Epoch || p.book.page.WorkID != page.WorkID {
		b.folds = make(map[ledgerTurnKey]ledgerDepth)
		b.bodies = make(map[stepKey]bool)
	}
	for _, block := range page.Blocks {
		key := blockLayoutKey(block)
		if c, ok := old.cache[key]; ok {
			b.cache[key] = c
		}
	}
	p.book = b
	if atEnd && len(page.Blocks) > 0 {
		last := len(page.Blocks) - 1
		p.book.top = transcriptPos{last, bytesPlace, len(page.Blocks[last].VisibleText)}
	}

}

func (p *passageView) highlight(parts []api.ReviewAnchor) bool {
	if len(parts) == 0 {
		return false
	}
	var first, last transcriptPos
	picked := make(map[int]blockSpan)
	for i, part := range parts {
		found := false
		for j, block := range p.book.page.Blocks {
			a, z := part.StartByte-block.StartByte, part.EndByte-block.StartByte
			if block.Source != part.Source || a < 0 || z <= a || z > len(block.VisibleText) || part.Text != "" && block.VisibleText[a:z] != part.Text {
				continue
			}
			if i == 0 {
				first = transcriptPos{j, bytesPlace, a}
			}
			last = transcriptPos{j, bytesPlace, z}
			if old, ok := picked[j]; ok {
				a = old.start
			}
			picked[j] = blockSpan{j, a, z}
			found = true
			break
		}
		if !found {
			return false
		}
	}
	for i := range picked {
		b := &p.book
		e := b.entries[i]
		b.folds[e.turn.key] = depthWork
		if e.step != nil {
			b.bodies[e.step.key] = true
		}
	}
	p.book.laid = nil
	area := p.regionRows()
	// Find addresses provider bytes, including hidden syntax. Light the next cell.
	resolve := func(pos transcriptPos, after bool) transcriptPos {
		for _, r := range area {
			if r.at.block != pos.block || r.at.place != bytesPlace {
				continue
			}
			found := -1
			r.body.cells(func(_, _, a, z int, _ span) bool {
				if a < 0 {
					return true
				}
				if a >= pos.offset || z > pos.offset {
					found = a
					if after && a < pos.offset {
						found = z
					}
					return false
				}
				return true
			})
			if found >= 0 {
				pos.offset = found
				return pos
			}
		}
		return pos
	}
	p.book.anchor, p.book.caret = resolve(first, false), resolve(last, true)
	if p.book.anchor == p.book.caret {
		p.book.caret = p.adjacent(p.book.caret, 1)
	}
	p.book.top = p.book.anchor
	// Revealing a fold may expose additional text between two cited blocks.
	// Only the explicitly verified intervals belong to the saved excerpt.
	if len(picked) > 1 {
		p.book.verified = picked
	}
	return true
}

func (p *passageView) saveSelection() tea.Cmd {
	if p.book.anchor == p.book.caret && p.toggleEntry(p.book.caret) {
		return nil
	}
	return p.sealSelection(false)
}

func (p *passageView) sealSelection(toDraft bool) tea.Cmd {
	scope, ok := p.transcriptScope()
	if !ok {
		return nil
	}
	var parts []api.ReviewAnchor
	total := 0
	for selected := range p.book.selected {
		block := p.book.page.Blocks[selected.block]
		if block.Source.DisplayOnly || block.Source.ExportOnly {
			p.fail("this ledger row does not travel")
			return nil
		}
		if !block.Sealed || block.Source.Kind != "item" {
			p.fail("wait for the reply to finish")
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
	if len(parts) > api.ReviewSeekPartsLimit || total+len(parts)-1 > api.ReviewTextLimit {
		p.fail("select a shorter passage")
		return nil
	}
	cancel := p.cancelSeek()
	p.quoteDraft = nil
	if toDraft {
		editor, caret := p.editorText()
		p.quoteDraft = &readingDraft{editor, slices.Clone(*editor), *caret}
	}
	request := p.transcriptRequest(scope)
	request.Seek = &api.ReviewSeek{Seal: true, Parts: parts}
	return tea.Batch(cancel, p.readPage(passageSeal, request))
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
	area := p.regionRows()
	if len(area) == 0 {
		return nil
	}
	at := regionIndex(area, p.book.top)
	if p.follow && len(p.rows) > 0 {
		at = regionIndex(area, p.rows[0].pos())
	}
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
	index := max(0, min(len(area)-1, next))
	p.book.top = area[index].pos()
	p.follow = delta > 0 && next >= len(area)-1 && p.window.NewerCursor == "" && p.reveal == nil
	return nil
}

func (p *passageView) pointer(msg tea.MouseMsg) tea.Cmd {
	m := msg.Mouse()
	painted := p.pointerPainted
	p.pointerPainted = passageHit{}
	if p.work != nil {
		p.pointerPress = passageHit{}
		return nil
	}
	switch event := msg.(type) {
	case tea.MouseWheelMsg:
		if event.Button == tea.MouseWheelUp {
			return p.scroll(-3)
		}
		if event.Button == tea.MouseWheelDown {
			return p.scroll(3)
		}
	case tea.MouseClickMsg:
		p.pressedRead = readingButton{}
		p.pointerPress = passageHit{}
		p.pointerPressChanged = false
		if event.Button != tea.MouseLeft {
			return nil
		}
		if hit := passageHitAt(p.pointerHits, m.X, m.Y); hit.target.kind != 0 || painted.target.kind != 0 {
			if hit != painted {
				p.fail(listingChanged)
				return nil
			}
			p.pointerPress = painted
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
		if button := p.clickedRead; button.key != "" || readingButtonAt(p.readButtons, m.X, m.Y).key != "" {
			p.clickedRead = readingButton{}
			if button != readingButtonAt(p.readButtons, m.X, m.Y) || button.scope != p.readingScope() {
				return nil
			}
			p.pressedRead = button
			return nil
		}
		if m.X >= p.startX && m.X < p.startX+p.textW && m.Y >= p.composerY && p.composerY >= 0 {
			p.focus = passageEditor
			return nil
		}
		if m.Y < p.startY || m.Y >= p.startY+len(p.rows) || m.X < p.startX || m.X >= p.startX+p.textW {
			return nil
		}
		p.drag = true
		p.save = m.Mod&tea.ModAlt != 0
		row := p.rows[m.Y-p.startY]
		p.dragStart = p.regionAt(row, m.X-p.startX-ledgerMargin)
	case tea.MouseMotionMsg:
		if p.drag && len(p.rows) != 0 {
			row := p.rows[max(0, min(len(p.rows)-1, m.Y-p.startY))]
			p.book.verified = nil
			p.book.anchor, p.book.caret = p.dragStart, p.regionAt(row, m.X-p.startX-ledgerMargin)
		}
	case tea.MouseReleaseMsg:
		if pressed := p.pressedRead; pressed.key != "" {
			p.pressedRead = readingButton{}
			if event.Button == tea.MouseLeft && pressed == p.clickedRead && pressed == readingButtonAt(p.readButtons, m.X, m.Y) && pressed.scope == p.readingScope() {
				return p.useReadingButton(pressed)
			}
			if event.Button == tea.MouseLeft && pressed.y == m.Y && m.X >= pressed.x && m.X < pressed.x+pressed.width {
				p.fail("message changed · choose it again")
			}
			return nil
		}
		if pressed := p.pointerPress; pressed.target.kind != 0 {
			p.pointerPress = passageHit{}
			if event.Button != tea.MouseLeft || !pressed.contains(m.X, m.Y) {
				return nil
			}
			if p.pointerPressChanged || pressed != painted || pressed != passageHitAt(p.pointerHits, m.X, m.Y) {
				p.fail(listingChanged)
				return nil
			}
			switch pressed.target.kind {
			case pointerPassageBack:
				if p.previous != nil && p.previous == pressed.history {
					return p.back()
				}
			case pointerPassageModel:
				if p.modelScope() == pressed.target.modelScope {
					return p.openModel()
				}
			case pointerUsePrompt:
				if p.promptHit.text.RunID == pressed.target.value {
					cmd, _ := p.takePrompt(false)
					return cmd
				}
			case pointerAttachPasted:
				if pressed.target.paste != nil && pressed.target.paste == p.currentPastedFiles() {
					p.openAttachmentPicker()
					return p.preparePastedFiles()
				}
			}
			p.fail(listingChanged)
			return nil
		}
		if p.drag && event.Button == tea.MouseLeft {
			p.drag = false
			if len(p.rows) == 0 {
				return nil
			}
			row := p.rows[max(0, min(len(p.rows)-1, m.Y-p.startY))]
			end := p.regionAt(row, m.X-p.startX-ledgerMargin)
			if end == p.dragStart {
				p.book.anchor, p.book.verified, p.copy = p.book.caret, nil, ""
				return nil
			}
			p.book.anchor, p.book.caret, p.book.verified = p.dragStart, end, nil
			p.copy = p.book.selectedText()
			if p.copy == "" {
				return nil
			}
			p.book.top, p.follow, p.focus = p.rows[0].pos(), false, passageConversation
			if p.save {
				return p.saveSelection()
			}
		}
	}
	return nil
}

type passagePlace uint8

const (
	unplacedPlace passagePlace = iota
	foldPlace
	changesPlace
	linePlace
	captionPlace
	bytesPlace
)

type transcriptPos struct {
	block  int
	place  passagePlace
	offset int
}

func compareTranscript(a, b transcriptPos) int {
	return cmp.Or(cmp.Compare(a.block, b.block), cmp.Compare(a.place, b.place), cmp.Compare(a.offset, b.offset))
}

type transcriptRow struct {
	at      transcriptPos
	body    setRow
	head    line
	outcome string
	number  string
	indent  int
	strip   bool
	diff    byte
}

func (r transcriptRow) pos() transcriptPos { return r.at }

type blockLayout struct {
	text    string
	width   int
	preview int
	body    api.ReviewByteRange
	lines   []setLine
	rows    []setRow
}

type layoutKey struct {
	source api.ReviewSource
	id     string
	start  int
}

func blockLayoutKey(b api.ReviewBlock) layoutKey { return layoutKey{b.Source, b.ID, b.StartByte} }

type transcriptBook struct {
	page               api.ReviewPage
	entries            []entry
	anchor, caret, top transcriptPos
	// Only overrides are stored. A turn otherwise follows the global or activity default.
	verified map[int]blockSpan
	depth    ledgerDepth
	prefix   byte
	folds    map[ledgerTurnKey]ledgerDepth
	bodies   map[stepKey]bool
	cache    map[layoutKey]blockLayout
	laid     []transcriptRow
	width    int
	changes  bool
}

func (b *transcriptBook) sorted() (transcriptPos, transcriptPos) {
	if compareTranscript(b.anchor, b.caret) > 0 {
		return b.caret, b.anchor
	}
	return b.anchor, b.caret
}

func (b *transcriptBook) selectionRange(block int) (int, int) {
	lo, hi := b.sorted()
	if lo == hi || block < lo.block || block > hi.block {
		return -1, -1
	}
	if b.verified != nil {
		if s, ok := b.verified[block]; ok {
			return s.start, s.end
		}
		return -1, -1
	}
	a, z := 0, len(b.page.Blocks[block].VisibleText)
	if block == lo.block && lo.place == bytesPlace {
		a = lo.offset
	}
	if block == hi.block {
		if hi.place != bytesPlace {
			return -1, -1
		}
		z = hi.offset
	}
	return a, z
}

func (b *transcriptBook) selected(yield func(blockSpan) bool) {
	if b.anchor == b.caret {
		return
	}
	// Read only cells actually present in the layout, including across closed work.
	got := blockSpan{block: -1}
	flush := func() bool {
		if got.block < 0 {
			return true
		}
		block := b.page.Blocks[got.block]
		got.start, got.end = expandSelection(b.cache[blockLayoutKey(block)].lines, got.start, got.end)
		return yield(got)
	}
	for _, r := range b.laid {
		if r.at.place != bytesPlace {
			continue
		}
		lo, hi := b.selectionRange(r.at.block)
		if lo >= hi {
			continue
		}
		for _, run := range r.body.runs {
			a, z := max(lo, run.start), min(hi, run.end)
			if a >= z {
				continue
			}
			if got.block != r.at.block {
				if !flush() {
					return
				}
				got = blockSpan{r.at.block, a, z}
			} else {
				got.end = z
			}
		}
	}
	flush()
}
func (b *transcriptBook) selectedText() string {
	var text strings.Builder
	var previous api.ReviewSource
	for s := range b.selected {
		block := b.page.Blocks[s.block]
		if text.Len() != 0 && previous != block.Source {
			text.WriteByte('\n')
		}
		text.WriteString(block.VisibleText[s.start:s.end])
		previous = block.Source
	}
	return text.String()
}

// Parsed bytes and wrapped rows have a block's lifetime. A changed body
// window or a same-length replacement cannot reuse the previous projection.
// preview < 0 retains the last -preview source lines, not their wraps.
func (b *transcriptBook) blockLayout(i, width, preview int) blockLayout {
	block := b.page.Blocks[i]
	var extent api.ReviewByteRange
	if s := block.Step; s != nil && s.Body != nil {
		extent = *s.Body
	}
	key := blockLayoutKey(block)
	cached := b.cache[key]
	if cached.lines == nil || cached.text != block.VisibleText || cached.body != extent {
		cached = blockLayout{text: block.VisibleText, body: extent}
		if b.entries[i].step == nil {
			cached.lines = lines(block)
		} else {
			start := max(0, extent.StartByte-block.StartByte)
			end := min(len(block.VisibleText), extent.EndByte-block.StartByte)
			if end > start {
				cached.lines = plainLines(block.VisibleText[start:end], start)
				if f := b.entries[i].step; f != nil && (f.Verb == "edit" || f.Verb == "write") {
					setDiffLines(block, cached.lines)
				}
			}
		}
	}
	if cached.width != width || cached.preview != preview {
		cached.width, cached.preview = width, preview
		shown := cached.lines
		var before, after int
		if preview < 0 {
			if len(shown) > 1 && shown[len(shown)-1].runs[0].text == "" {
				shown = shown[:len(shown)-1]
			}
			before = max(0, len(shown)+preview)
			shown = shown[before:]
		} else if preview > 0 && len(shown) > preview {
			after = len(shown) - preview
			shown = shown[:preview]
		}
		cached.rows = rows(shown, width)
		if before != 0 {
			cached.rows = slices.Insert(cached.rows, 0, setRow{runs: []setRun{markRun(fmt.Sprintf("… %d earlier lines", before))}})
		}
		if after != 0 {
			cached.rows = append(cached.rows, setRow{runs: []setRun{markRun(fmt.Sprintf("… %d more lines", after))}})
		}
	}
	b.cache[key] = cached
	return cached
}

// Number a hunk from its declared ranges. A slice starting in a hunk
// retains its signs but cannot establish the preceding line numbers.
func setDiffLines(block api.ReviewBlock, lines []setLine) {
	old, remainingOld, next, remainingNew := 0, 0, 0, 0
	plainUntil, plainNumber := 0, 0
	plainSide := ""
	for i := range lines {
		row := &lines[i]
		run := &row.runs[0]
		text, at := run.text, block.StartByte+run.start
		run.role = faintRole
		if at >= plainUntil {
			plainSide = ""
		}
		for _, file := range block.CodeFiles {
			if at == file.StartByte {
				plainUntil, plainSide, plainNumber = file.EndByte, file.PlainSide, 1
				break
			}
		}
		a, z, sign := "", "", ""
		switch {
		case plainSide == "new":
			z, sign = strconv.Itoa(plainNumber), "+"
			run.role = mossRole
			plainNumber++
		case plainSide == "old":
			a, sign = strconv.Itoa(plainNumber), "-"
			run.role = emberRole
			plainNumber++
		case strings.HasPrefix(text, "@@"):
			old, remainingOld, next, remainingNew, _ = checkout.HunkRange(text)
		case strings.HasPrefix(text, "+"):
			if remainingNew > 0 {
				z = strconv.Itoa(next)
				next++
				remainingNew--
			}
			if z != "" || !strings.HasPrefix(text, "+++ ") {
				run.role = mossRole
			}
		case strings.HasPrefix(text, "-"):
			if remainingOld > 0 {
				a = strconv.Itoa(old)
				old++
				remainingOld--
			}
			if a != "" || !strings.HasPrefix(text, "--- ") {
				run.role = emberRole
			}
		case strings.HasPrefix(text, " ") || text == "":
			if remainingOld > 0 && remainingNew > 0 {
				a, z = strconv.Itoa(old), strconv.Itoa(next)
				old++
				next++
				remainingOld--
				remainingNew--
			}
		}
		if a != "" || z != "" {
			gutter := fmt.Sprintf("%4s %4s %s", a, z, sign)
			row.tabBase = len(gutter)
			if sign == "" {
				row.tabBase++ // Hunk lines carry their own leading diff sign.
			}
			row.hang = row.tabBase
			row.runs = append([]setRun{markRun(gutter)}, row.runs...)
		}
	}
}
func (b *transcriptBook) turnDepth(t *ledgerTurn) ledgerDepth {
	if d := b.folds[t.key]; d != 0 {
		return d
	}
	if b.depth != 0 {
		return b.depth
	}
	if t.live {
		return depthWork
	}
	return depthTalk
}

func (b *transcriptBook) layout(width int, changes bool) []transcriptRow {
	width = min(100, max(1, width))
	if b.laid != nil && b.width == width && b.changes == changes {
		return b.laid
	}
	b.width, b.changes = width, changes
	var longest int64
	for _, e := range b.entries {
		longest = max(longest, e.turn.millis)
	}
	unit := max(1, (longest+23)/24)
	var all []transcriptRow
	for i, e := range b.entries {
		block := b.page.Blocks[i]
		if block.Unplaced && (i == 0 || !b.page.Blocks[i-1].Unplaced) {
			all = append(all, transcriptRow{at: transcriptPos{i, unplacedPlace, 0},
				head: line{{text: "unplaced · order unknown", role: faintRole}}})
		}
		d := b.turnDepth(e.turn)
		turn := e.turn
		if i == turn.header {
			glyph := "▸ "
			if d >= depthWork {
				glyph = "▾ "
			}
			head := line{{text: glyph, role: quietRole}, {text: turn.author, bold: true}}
			start, a := time.Parse(time.RFC3339Nano, turn.StartedAt)
			end, z := time.Parse(time.RFC3339Nano, turn.EndedAt)
			clock, c := time.Parse(time.RFC3339Nano, b.page.Clock)
			label := "unknown time"
			switch took := turn.Took; {
			case took != nil && took.Millis >= 0 && took.Millis <= int64((1<<63-1)/time.Millisecond):
				label = elapsedLabel(time.Duration(took.Millis) * time.Millisecond)
			case a == nil && turn.live && c == nil && !clock.Before(start):
				label = elapsedLabel(clock.Sub(start))
			case a == nil && z == nil && !end.Before(start):
				label = elapsedLabel(end.Sub(start))
			}
			if turn.live {
				label = "working · " + label
			} else if turn.State == "failed" || turn.State == "stopped" {
				label = string(turn.State) + " · " + label
			}
			if d == depthOutline {
				label += fmt.Sprintf(" · %d steps", turn.steps)
			} else if turn.tally != "" {
				label += " · " + turn.tally
			}
			head = append(head, span{text: " · " + label, role: quietRole})
			if d == depthOutline {
				var elapsed int64
				head = append(head, span{text: "  "})
				for _, f := range turn.ticks {
					ink := quietRole
					switch {
					case f.RequestID != "":
						ink = goldRole
					case f.State == "failed":
						ink = emberRole
					case f.Verb == "think":
						ink = faintRole
					case f.Verb == "edit" || f.Verb == "write":
						ink = mossRole
					case f.Verb == "run":
						ink = inkRole
					}
					if f.Took == nil {
						head = append(head, span{text: "·", role: ink})
					} else {
						cells := (elapsed+f.Took.Millis)/unit - elapsed/unit
						head = append(head, span{text: strings.Repeat("▬", int(cells)), role: ink})
						elapsed += f.Took.Millis
					}
				}
			}
			outcome := ""
			if turn.changed {
				outcome = fmt.Sprintf("+%d −%d", turn.added, turn.removed)
			} else if d == depthOutline && !turn.live {
				outcome = "no changes"
			}
			all = append(all, transcriptRow{at: transcriptPos{i, foldPlace, 0}, head: head, outcome: outcome})
		}
		if changes && e.changes && d >= depthWork {
			all = append(all, transcriptRow{at: transcriptPos{i, changesPlace, 0}, head: line{{text: turnChangesLabel, role: frostRole}}, indent: 2})
		}
		var preview, indent int
		outcome, number := "", ""
		if f := e.step; f != nil {
			if d < depthWork && !e.essential() {
				continue
			}
			open, explicit := b.bodies[f.key]
			if !explicit && f.hasBody {
				switch {
				case f.Verb == "run" && e.state() == "running":
					open, preview = true, -3
				case f.Verb == "run" && e.state() == "failed":
					open, preview = true, -5
				case turn.live && (f.Verb == "edit" || f.Verb == "write"):
					open = true
				case d == depthAll || e.state() == "failed" && (f.Verb == "call" || f.Verb == "sys"):
					open, preview = true, 12
				}
			}
			if i == f.first {
				head, figure := e.heading()
				sign := "  "
				switch {
				case f.RequestID != "":
					sign = "? "
				case open:
					sign = "▾ "
				case f.hasBody:
					sign = "▸ "
				}
				all = append(all, transcriptRow{at: transcriptPos{i, linePlace, 0}, head: append(line{{text: sign, role: quietRole}}, head...), outcome: figure, indent: 2})
				if open && head.width()+5+min(width/2, ansi.StringWidth(figure)) > width {
					object := f.Object
					if f.Verb == api.ReviewRun && block.Step.Input != nil {
						input := block.Step.Input
						lo, hi := input.StartByte-block.StartByte, input.EndByte-block.StartByte
						if lo >= 0 && lo < hi && hi <= len(block.VisibleText) {
							object = displaytext.SingleLine(block.VisibleText[lo:hi])
						}
					}
					for n, text := range wrapped(object, max(1, width-6)) {
						all = append(all, transcriptRow{at: transcriptPos{i, captionPlace, n}, head: line{{text: text, role: faintRole}}, indent: 6})
					}
				}
			}
			if !open {
				continue
			}
			indent = 6
		} else if isStrip(block) {
			outcome = voiceFigure(block.Step)
			if d == depthOutline {
				preview = 1
				if e.prompt != 0 {
					number = strconv.Itoa(e.prompt) + " "
					indent = len(number)
				}
			}
		} else if reply(block) {
			if d == depthOutline {
				continue
			}
			indent = 2
		} else {
			continue
		}
		room := max(1, width-indent)
		if outcome != "" {
			room = max(1, room-min(room/2, ansi.StringWidth(outcome))-1)
		}
		outline := isStrip(block) && d == depthOutline
		if outline {
			room = max(1, room-1)
		}
		list := b.blockLayout(i, room, preview).rows
		if outline && len(list) > 1 {
			list = []setRow{{runs: append(slices.Clone(list[0].runs), markRun("…"))}}
		}
		previous := 0
		for j, set := range list {
			start, end := set.bounds()
			if start < 0 {
				start = previous
			} else {
				previous = end
			}
			row := transcriptRow{at: transcriptPos{i, bytesPlace, max(0, start)}, body: set, strip: isStrip(block), indent: indent, number: number}
			if j == 0 {
				row.outcome = outcome
			}
			if f := e.step; f != nil && (f.Verb == "edit" || f.Verb == "write") {
				for _, run := range set.runs {
					if run.start < 0 {
						continue
					}
					if run.role == mossRole {
						row.diff = '+'
					} else if run.role == emberRole {
						row.diff = '-'
					}
					break
				}
			}
			all = append(all, row)
		}
		if reply(block) && d >= depthWork && (i+1 == len(b.entries) || b.entries[i+1].turn != turn) {
			if meta := turnMeta(turn); meta != "" {
				all = append(all, transcriptRow{at: transcriptPos{i, bytesPlace, len(block.VisibleText)}, head: line{{text: meta, role: faintRole}}, indent: 2})
			}
		}
	}
	b.laid = all
	return all
}

func voiceFigure(step *api.ReviewStep) string {
	var words []string
	if step != nil {
		if step.Actor != nil {
			if step.Actor.Kind == api.ReviewOwner {
				words = append(words, "you")
			} else if step.Actor.Name != "" {
				words = append(words, displaytext.SingleLine(step.Actor.Name))
			}
			if step.Actor.Device != "" {
				words = append(words, displaytext.SingleLine(step.Actor.Device))
			}
		}
		if step.At != nil {
			if at, err := time.Parse(time.RFC3339Nano, step.At.Value); err == nil {
				return strings.Join(append(words, at.Local().Format("15:04")), " · ")
			}
		}
	}
	return strings.Join(append(words, "unknown time"), " · ")
}

func turnMeta(t *ledgerTurn) string {
	var words []string
	for _, label := range []string{t.Model, t.Effort} {
		if label != "" {
			words = append(words, displaytext.SingleLine(label))
		}
	}
	if u := t.Usage; u != nil {
		if u.Input != nil {
			words = append(words, fmt.Sprintf("%d in", *u.Input))
		}
		if u.Output != nil {
			words = append(words, fmt.Sprintf("%d out", *u.Output))
		}
		if u.ContextPercent != nil {
			words = append(words, fmt.Sprintf("%d%% context", *u.ContextPercent))
		}
	}
	start, a := time.Parse(time.RFC3339Nano, t.StartedAt)
	end, z := time.Parse(time.RFC3339Nano, t.EndedAt)
	if a == nil && z == nil {
		words = append(words, start.Local().Format("15:04")+"–"+end.Local().Format("15:04"))
	}
	return strings.Join(words, " · ")
}

func (p *passageView) regionRows() []transcriptRow {
	changes := p.canReadDiff("edits") && p.window.Epoch == p.latest.Epoch && p.window.Conversation != nil &&
		p.latest.Conversation != nil && *p.window.Conversation == *p.latest.Conversation
	return p.book.layout(max(1, p.textW-p.ledgerSideWidth()-ledgerMargin-2), changes)
}

func regionIndex(rows []transcriptRow, at transcriptPos) int {
	return max(0, sort.Search(len(rows), func(i int) bool { return compareTranscript(rows[i].at, at) > 0 })-1)
}
func (p *passageView) regionAt(r transcriptRow, x int) transcriptPos {
	pos := r.at
	if pos.place != bytesPlace {
		return pos
	}
	x -= r.indent
	a, z := r.body.bounds()
	if a < 0 {
		return pos
	}
	if off := r.body.byteAt(x); off >= 0 {
		pos.offset = off
		return pos
	}
	pos.offset = z
	r.body.cells(func(col, _, at, _ int, _ span) bool {
		if col >= x && at >= 0 {
			pos.offset = at
			return false
		}
		return true
	})
	return pos
}
func (p *passageView) toggleEntry(pos transcriptPos) bool {
	b := &p.book
	if pos.block < 0 || pos.block >= len(b.entries) {
		return false
	}
	e := b.entries[pos.block]
	switch pos.place {
	case foldPlace:
		if pos.block != e.turn.header {
			return false
		}
		depth := depthWork
		if b.turnDepth(e.turn) >= depthWork {
			depth = depthTalk
		}
		b.folds[e.turn.key] = depth
	case linePlace:
		f := e.step
		if f == nil || !f.hasBody {
			return false
		}
		open, explicit := b.bodies[f.key]
		if !explicit {
			open = e.turn.live && (f.Verb == "edit" || f.Verb == "write") || b.turnDepth(e.turn) == depthAll ||
				f.Verb == "run" && e.state() == "running" || e.state() == "failed" && (f.Verb == "run" || f.Verb == "call" || f.Verb == "sys")
		}
		b.bodies[f.key] = !open
	default:
		return false
	}
	p.reflowLedger(pos, false)
	return true
}

func (p *passageView) reflowLedger(at transcriptPos, chooseNearest bool) {
	b := &p.book
	// The old paint is still the geometry of the key the person pressed.
	y := regionIndex(p.rows, at)
	b.laid = nil
	area := p.regionRows()
	if len(area) == 0 {
		return
	}
	i := regionIndex(area, at)
	if chooseNearest {
		if b.depth == depthOutline && at.block >= 0 && at.block < len(b.page.Blocks) && reply(b.page.Blocks[at.block]) {
			i = regionIndex(area, transcriptPos{b.entries[at.block].turn.header, foldPlace, 0})
		}
		at = area[i].at
	}
	b.anchor, b.caret, b.top, b.verified = at, at, area[max(0, i-y)].at, nil
	p.follow, p.copy = false, ""
}

func (p *passageView) adjacent(pos transcriptPos, dir int) transcriptPos {
	area := p.regionRows()
	if len(area) == 0 {
		return pos
	}
	for i := regionIndex(area, pos); i >= 0 && i < len(area); i += dir {
		r := area[i]
		if r.at.place != bytesPlace {
			if compareTranscript(r.at, pos)*dir > 0 {
				return r.at
			}
			continue
		}
		candidate := pos
		r.body.cells(func(_, _, at, _ int, _ span) bool {
			if at < 0 {
				return true
			}
			next := transcriptPos{r.at.block, bytesPlace, at}
			if compareTranscript(next, pos)*dir > 0 {
				candidate = next
				return dir < 0
			}
			return true
		})
		if candidate != pos {
			return candidate
		}
		// The last selectable cell has an exclusive end for shift-right at EOF.
		if dir > 0 && (i+1 == len(area) || area[i+1].at.block != r.at.block) {
			_, end := r.body.bounds()
			if end > pos.offset && r.at.block == pos.block {
				return transcriptPos{r.at.block, bytesPlace, end}
			}
		}
	}
	return pos
}
func (p *passageView) moveCaret(key string) {
	area := p.regionRows()
	if len(area) == 0 {
		return
	}
	b := &p.book
	plain := strings.TrimPrefix(key, "shift+")
	selecting := plain != key
	dir := 1
	if plain == "up" || plain == "left" {
		dir = -1
	}
	pos := b.caret
	if selecting && pos.place != bytesPlace {
		for i := regionIndex(area, pos); i < len(area) && area[i].at.block == pos.block; i++ {
			r := area[i]
			if lo, _ := r.body.bounds(); r.at.place == bytesPlace && lo >= 0 {
				pos = r.at
				b.anchor = pos
				break
			}
		}
		if pos.place != bytesPlace {
			return
		}
	}
	switch {
	case plain == "up" || plain == "down":
		for i := regionIndex(area, pos) + dir; i >= 0 && i < len(area); i += dir {
			r := area[i]
			if selecting && r.at.block != pos.block {
				break
			}
			if first, _ := r.body.bounds(); r.at.place != bytesPlace || first >= 0 {
				pos = r.at
				break
			}
		}
	case selecting:
		next := p.adjacent(pos, dir)
		if next.block == pos.block && next.place == bytesPlace {
			pos = next
		}
	default:
		return
	}
	p.follow = false
	b.caret, b.verified = pos, nil
	if len(p.rows) > 0 {
		top := regionIndex(area, p.rows[0].at)
		at := regionIndex(area, pos)
		b.top = area[min(at, max(top, at-len(p.rows)+1))].at
	} else {
		b.top = pos
	}
	if !selecting {
		b.anchor = pos
	}
	p.copy = b.selectedText()
}

func (p *passageView) liveStep() string {
	current := p.book.entries
	if p.window.Revision != p.latest.Revision || p.window.WorkID != "" {
		current = entries(p.latest)
	}
	for i := len(current) - 1; i >= 0; i-- {
		e := current[i]
		if e.step != nil && e.state() == "running" {
			return strings.TrimSpace(string(e.step.Verb) + " " + e.step.Object)
		}
	}
	return "working"
}

const ledgerMargin = 4

func (p *passageView) paintRegion(height int, ownsKeys bool, place func(int, int, int, string)) {
	area := p.regionRows()
	if len(area) == 0 || height <= 0 {
		return
	}
	top := regionIndex(area, p.book.top)
	if p.follow {
		top = max(0, len(area)-height)
	} else if p.revealMessage {
		i := regionIndex(area, p.book.caret)
		top = min(i, max(top, i-height+1))
		p.book.top = area[top].at
	}
	p.revealMessage = false
	p.rows = area[top:min(top+height, len(area))]
	width := p.textW - p.ledgerSideWidth()
	cursor := -1
	if ownsKeys && p.focus == passageConversation {
		cursor = regionIndex(area, p.book.caret)
	}
	for j, row := range p.rows {
		i, y := row.at.block, p.startY+j
		lip := " "
		if top+j == cursor {
			lip = "▌"
		}
		block := p.book.page.Blocks[i]
		e := p.book.entries[i]
		hasText := row.at.place == bytesPlace && len(row.body.runs) > 0
		if !p.blurred && p.window.WorkID == "" && hasText {
			if p.follow {
				p.readPainted = p.window.ReadRevision
			}
			if life := p.window.Lifecycle; life != nil && life.Read != nil && block.Sealed && block.Source.Turn == life.LatestRunID && reply(block) {
				p.appPainted = life.CompletedRevision
			}
		}
		var bg color.Color
		full := line{{text: lip, role: goldRole}, {text: " "}}
		mark := span{text: "  "}
		own := row.strip && block.Step != nil && block.Step.Actor != nil && block.Step.Actor.Kind == api.ReviewOwner
		if row.strip {
			bg = p.ground.raise
			if row.at.offset == 0 {
				mark = span{text: "› ", role: quietRole}
				if own {
					mark.role, mark.bold = goldRole, true
				}
			}
		} else if row.diff == '+' {
			bg = p.ground.add
		}
		full = append(full, span{text: row.number, role: faintRole}, mark, span{text: strings.Repeat(" ", row.indent-len(row.number))})
		content := row.head
		if hasText {
			a, z := p.book.selectionRange(i)
			content = row.body.cut(a, z)
			for k := range content {
				if own {
					content[k].bold = true
				} else if e.step != nil {
					content[k].italic = e.step.Verb == "think"
					if content[k].role == inkRole {
						content[k].role = faintRole
					}
				}
			}
			binding := p.bindings[api.ReviewBindingItem{Turn: block.Source.Turn, Item: block.Source.Item}]
			if row.strip && len(binding.Markers) > 0 && len(binding.Markers) == len(binding.Citations) {
				content = nil
				row.body.cells(func(x, w, start, end int, s span) bool {
					s.inverse = start >= 0 && start >= a && start < z
					s.bold = own
					for k, offset := range binding.Markers {
						first := offset - block.StartByte
						label := fmt.Sprintf("[%d]", k+1)
						if first >= 0 && first+len(label) <= len(block.VisibleText) && start >= first && start < first+len(label) && block.VisibleText[first:first+len(label)] == label {
							s.under = ansi.UnderlineSingle
							p.chips = append(p.chips, passageChip{x: p.startX + ledgerMargin + row.indent + x, y: y, width: w, citation: binding.Citations[k]})
							break
						}
					}
					content = append(content, s)
					return true
				})
			}
		}
		switch row.at.place {
		case changesPlace:
			p.addReadingButton("t", i, p.startX+ledgerMargin+row.indent, y, min(width-ledgerMargin-row.indent, ansi.StringWidth(turnChangesLabel)))
		case foldPlace:
			p.addReadingButton("fold", i, p.startX, y, width)
		case linePlace:
			if e.step != nil && e.step.RequestID != "" {
				p.addReadingButton("request", i, p.startX, y, width)
			} else if e.step != nil && e.step.hasBody {
				p.addReadingButton("step", i, p.startX, y, width)
			}
		}
		content = frameLine(content, row.outcome, max(1, p.book.width-row.indent))
		if row.outcome != "" && len(content) > 0 {
			if row.at.place == linePlace && e.step != nil && (e.state() == "failed" || e.step.RequestID != "") {
				content[len(content)-1].role = emberRole
			}
		}
		full = append(full, content...)
		place(p.startX, y, width, p.ground.renderLine(full.filled(bg, width)))
	}
}
