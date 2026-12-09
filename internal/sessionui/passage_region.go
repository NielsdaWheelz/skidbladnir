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
			p.composerFence++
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
			p.sourceProblem = reason
			if r.composerFence == p.composerFence && r.composerBase == p.latest.ComposerSequence {
				p.workCurrent, p.latestFailure = false, failureState
				p.composerFence++
			}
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
		if sameLive && same && (r.composerFence != p.composerFence || next.ComposerSequence < previous.ComposerSequence) {
			copyComposerControls(next, previous)
			p.workCurrent = wasCurrent
		}
		previousOffer := previous.ResumeCompaction
		if !same || !wasCurrent {
			previousOffer = nil
		}
		if next.Unchanged || next.RetainBlocks != nil || next.BaseRevision != "" {
			valid := same && r.req.Since != "" && r.req.Since == previous.Revision
			switch {
			case next.Unchanged && valid && next.Revision == previous.Revision && next.RetainBlocks == nil && next.BaseRevision == "":
				keepEditorRevision(next, previous)
				copyComposerControls(&p.latest, *next)
				p.observeEditor(p.latest.Editor)
				p.receiveWorktreeDraft(next)
				if p.visible() && p.latest.WorkspaceCWD != next.WorkspaceCWD {
					p.browser.side.invalidate()
				}
				p.latest.Turns, p.latest.Clock = next.Turns, next.Clock
				p.latest.RecalledNotes = next.RecalledNotes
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
				p.workCurrent = sameLive && same && wasCurrent
				p.latest.Revision = ""
				p.latestFailure, p.sourceProblem = "refreshing", "conversation window changed · refreshing"
				return tea.Batch(p.read(passageLatest, "", nil), p.pollComposer())
			}
		}
		if !same {
			p.composerFence++
		}
		keepEditorRevision(next, previous)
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
				if keep && old.anchor != old.caret {
					keep = p.book.selectedText() == old.selectedText()
				}
				if !keep {
					p.window, p.book = oldWindow, old
				} else {
					before, after := old.entries[old.top.block], p.book.entries[p.book.top.block]
					if !before.over && after.over {
						p.book.folds[p.book.page.Blocks[after.stretch].ID] = true
					}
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
	b := transcriptBook{page: page, entries: entries(page), cache: make(map[string]blockLayout), folds: old.folds, bodies: old.bodies}
	if b.folds == nil || p.book.page.Epoch != page.Epoch || p.book.page.WorkID != page.WorkID {
		b.folds = make(map[string]bool)
		b.bodies = make(map[string]bool)
	}
	for _, block := range page.Blocks {
		if c, ok := old.cache[block.ID]; ok {
			b.cache[block.ID] = c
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
		if e.work {
			b.folds[b.page.Blocks[e.stretch].ID] = true
		}
		if e.step != nil {
			b.bodies[e.step.ID] = true
		} else if b.page.Blocks[i].Source.Kind == "pane-output" {
			b.bodies[b.page.Blocks[i].ID] = true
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
	for area[index].spacer && delta != 0 {
		if delta > 0 && index+1 < len(area) {
			index++
			continue
		}
		if delta < 0 && index > 0 {
			index--
			continue
		}
		break
	}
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
		if row.spacer {
			p.drag = false
			return nil
		}
		p.dragStart = p.regionAt(row, m.X-p.startX-2)
	case tea.MouseMotionMsg:
		if p.drag && len(p.rows) != 0 {
			row := p.rows[max(0, min(len(p.rows)-1, m.Y-p.startY))]
			p.book.verified = nil
			p.book.anchor, p.book.caret = p.dragStart, p.regionAt(row, m.X-p.startX-2)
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
			end := p.regionAt(row, m.X-p.startX-2)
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
	changesPlace passagePlace = iota
	foldPlace
	linePlace
	bytesPlace
	requestPlace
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
	question *api.ReviewInteraction
	activity passageActivity
	at       transcriptPos
	body     setRow
	head     line
	outcome  string
	spacer   bool
	strip    bool
	diff     byte
}

func (r transcriptRow) pos() transcriptPos { return r.at }

type blockLayout struct {
	text         string
	start, width int
	body         api.ReviewByteRange
	lines        []setLine
	rows         []setRow
}
type transcriptBook struct {
	page               api.ReviewPage
	entries            []entry
	anchor, caret, top transcriptPos
	// Only explicit fold and body choices are stored. Defaults follow the stretch.
	verified map[int]blockSpan
	folds    map[string]bool
	bodies   map[string]bool
	cache    map[string]blockLayout
	laid     []transcriptRow
	width    int
	lips     bool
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
		got.start, got.end = expandSelection(b.cache[block.ID].lines, got.start, got.end)
		return yield(got)
	}
	for _, r := range b.laid {
		if r.at.place != bytesPlace || r.spacer {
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
func (b *transcriptBook) blockLayout(i, width int) blockLayout {
	block := b.page.Blocks[i]
	var extent api.ReviewByteRange
	if s := block.Step; s != nil && s.Body != nil {
		extent = *s.Body
	}
	cached := b.cache[block.ID]
	if cached.lines == nil || cached.text != block.VisibleText || cached.start != block.StartByte || cached.body != extent {
		cached = blockLayout{text: block.VisibleText, start: block.StartByte, body: extent}
		if block.Step == nil {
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
	if cached.width != width {
		cached.width = width
		cached.rows = rows(cached.lines, width)
	}
	b.cache[block.ID] = cached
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
			row.runs = append([]setRun{markRun(fmt.Sprintf("%4s %4s %s", a, z, sign))}, row.runs...)
		}
	}
}
func (b *transcriptBook) layout(width int, lips, changes bool) []transcriptRow {
	width = max(1, width)
	if b.laid != nil && b.width == width && b.lips == lips && b.changes == changes {
		return b.laid
	}
	b.width, b.lips, b.changes = width, lips, changes
	var all []transcriptRow
	for i, e := range b.entries {
		block := b.page.Blocks[i]
		foldKey := b.page.Blocks[e.stretch].ID
		open := b.folds[foldKey]
		begin := len(all)
		if changes && e.changes {
			all = append(all, transcriptRow{at: transcriptPos{i, changesPlace, 0}, head: line{{text: turnChangesLabel, role: frostRole, under: ansi.UnderlineSingle}}})
		}
		if e.fold != "" {
			glyph := "▸ "
			if open {
				glyph = "▾ "
			}
			all = append(all, transcriptRow{at: transcriptPos{i, foldPlace, 0}, head: line{{text: glyph + e.fold, role: quietRole}}, outcome: e.detail})
		}
		hidden := e.work && e.over && !open
		if !hidden {
			pos := transcriptPos{i, linePlace, 0}
			body := true
			isPane := block.Source.Kind == "pane-output" && !block.Warning && block.Source.ItemKind != "warning" && block.Source.ItemKind != "error"
			var showTail int
			if s := e.step; s != nil {
				var explicit bool
				body, explicit = b.bodies[s.ID]
				hasEdit := s.Verb == "edit" || s.Verb == "write"
				if !explicit {
					body = !e.over && hasEdit && (block.IsNativeEdit() || len(block.CodeFiles) > 0)
					if e.state() == "failed" && s.Verb == "run" {
						showTail = 5
					} else if e.state() == "running" && s.Verb == "run" {
						showTail = 3
					}
				}
				// Repeat a call heading only when another call separated its result.
				if i == s.first || (body || showTail > 0) && i > 0 && b.entries[i-1].step != s {
					h, out := e.heading()
					if s.lineCount > 0 {
						glyph := "▸ "
						if body {
							glyph = "▾ "
						}
						h = append(line{{text: glyph, role: quietRole}}, h...)
					}
					all = append(all, transcriptRow{at: pos, head: h, outcome: out})
				}
			}
			if body || showTail > 0 {
				layout := b.blockLayout(i, width)
				list := layout.rows
				if isPane && !b.bodies[block.ID] && len(list) > 0 {
					list = list[:1]
				}
				if showTail > 0 {
					list = list[max(0, len(list)-showTail):]
				}
				own := isStrip(block)
				if own && lips {
					all = append(all, transcriptRow{at: transcriptPos{i, bytesPlace, 0}, spacer: true, strip: true})
				}
				previous := 0
				for _, set := range list {
					start, end := set.bounds()
					if start < 0 {
						start = previous
					} else {
						previous = end
					}
					row := transcriptRow{at: transcriptPos{i, bytesPlace, max(0, start)}, body: set, strip: own}
					if e.step != nil && (e.step.Verb == "edit" || e.step.Verb == "write") && start >= 0 {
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
				if own && lips {
					all = append(all, transcriptRow{at: transcriptPos{i, bytesPlace, len(block.VisibleText)}, spacer: true, strip: true})
				}
			}
			if q := block.MessageQuestion; q != nil && !block.MoreInItem {
				all = append(all, transcriptRow{at: transcriptPos{i, bytesPlace, len(block.VisibleText)}, question: q, head: line{{text: messageQuestionCardLabel(q), role: quietRole}}})
			}
		}
		if begin > 0 && len(all) > begin {
			adjacent := i > 0 && e.step != nil && e.step == b.entries[i-1].step
			if !adjacent {
				all = slices.Insert(all, begin, transcriptRow{at: all[begin].at, spacer: true})
			}
		}
	}
	b.laid = all
	return all
}

func (p *passageView) regionRows() []transcriptRow {
	changes := p.canReadDiff("edits") && p.window.Epoch == p.latest.Epoch && p.window.Conversation != nil &&
		*p.window.Conversation == *p.latest.Conversation
	return p.inlineRequests(p.book.layout(max(1, p.textW-4), p.height >= 24 && p.ground != nil && p.ground.raise != nil, changes))
}
func regionIndex(rows []transcriptRow, at transcriptPos) int {
	i := sort.Search(len(rows), func(i int) bool { return compareTranscript(rows[i].at, at) > 0 }) - 1
	i = max(0, i)
	for i > 0 && rows[i].spacer {
		i--
	}
	return i
}
func (p *passageView) regionAt(r transcriptRow, x int) transcriptPos {
	pos := r.at
	if r.spacer || pos.place != bytesPlace {
		return pos
	}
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
	if pos.block < 0 || pos.block >= len(p.book.entries) {
		return false
	}
	b := &p.book
	e := b.entries[pos.block]
	block := b.page.Blocks[pos.block]
	switch pos.place {
	case foldPlace:
		if e.fold == "" {
			return false
		}
		key := b.page.Blocks[e.stretch].ID
		b.folds[key] = !b.folds[key]
	case bytesPlace:
		if block.Source.Kind != "pane-output" || pos.offset > len(strings.SplitN(block.VisibleText, "\n", 2)[0]) {
			return false
		}
		b.bodies[block.ID] = !b.bodies[block.ID]
	case linePlace:
		if e.step == nil {
			return false
		}
		key := e.step.ID
		open, ok := b.bodies[key]
		if !ok {
			open = !e.over && (e.step.Verb == "edit" || e.step.Verb == "write") && (block.IsNativeEdit() || len(block.CodeFiles) > 0)
		}
		b.bodies[key] = !open
	default:
		return false
	}
	b.laid = nil
	return true
}
func (p *passageView) adjacent(pos transcriptPos, dir int) transcriptPos {
	area := p.regionRows()
	if len(area) == 0 {
		return pos
	}
	for i := regionIndex(area, pos); i >= 0 && i < len(area); i += dir {
		r := area[i]
		if r.spacer {
			continue
		}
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
		if dir > 0 && (i+1 == len(area) || area[i+1].at.block != r.at.block || area[i+1].spacer) {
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
	p.book.verified = nil
	pos := p.book.caret
	plain := strings.TrimPrefix(key, "shift+")
	dir := 1
	if plain == "up" || plain == "left" {
		dir = -1
	}
	if plain == "up" || plain == "down" {
		for i := regionIndex(area, pos) + dir; i >= 0 && i < len(area); i += dir {
			r := area[i]
			if first, _ := r.body.bounds(); !r.spacer && (r.at.place != bytesPlace || first >= 0) {
				pos = r.at
				break
			}
		}
	} else {
		pos = p.adjacent(pos, dir)
	}
	p.follow = false
	p.book.caret = pos
	if len(p.rows) == 0 || compareTranscript(pos, p.rows[0].at) < 0 {
		p.book.top = pos
	} else if regionIndex(area, pos) > regionIndex(area, p.rows[len(p.rows)-1].at) {
		p.book.top = area[max(0, regionIndex(area, pos)-len(p.rows)+1)].at
	}
	if key == plain {
		p.book.anchor = pos
	}
	p.copy = p.book.selectedText()
}
func (p *passageView) liveStep() string {
	current := p.book.entries
	if p.window.Revision != p.latest.Revision || p.window.WorkID != "" {
		current = entries(p.latest)
	}
	for i := len(current) - 1; i >= 0; i-- {
		e := current[i]
		if !e.over && e.step != nil && e.state() == "running" {
			return strings.TrimSpace(e.step.Verb + " " + e.step.Object)
		}
	}
	return "working"
}
func (p *passageView) pinnedPrompt(height int) string {
	if height < 1 {
		return ""
	}
	area := p.regionRows()
	if len(area) == 0 {
		return ""
	}
	i := regionIndex(area, p.book.top)
	if p.follow {
		i = max(0, len(area)-height)
	}
	e := p.book.entries[area[i].at.block]
	if area[i].at.block == e.stretch && (i == 0 || !area[i-1].strip || area[i-1].at.block != e.stretch) {
		return ""
	}
	block := p.book.page.Blocks[e.stretch]
	if !isStrip(block) {
		return ""
	}
	first, _, _ := strings.Cut(block.VisibleText, "\n")
	return displaytext.SingleLine(first)
}

func (p *passageView) paintRegion(height int, place func(int, int, int, string)) {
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
	if p.answer != nil {
		if at := slices.IndexFunc(area, func(r transcriptRow) bool {
			a := r.activity
			return a.request != nil && a.request.ID == p.answer.ID && a.target == p.answerTarget && a.epoch == p.answerEpoch
		}); at >= 0 && (at < top || at >= top+height) {
			top = max(0, at-height/3)
		}
	}
	end := min(top+height, len(area))
	// Keep a clipped strip out of a followed frame; its pinned first line
	// supplies the context. A very long prompt still shows its own tail.
	if p.follow && p.height >= 24 && p.ground.raise != nil && top > 0 && area[top].strip && area[top-1].strip {
		i := top
		for i < end && (area[i].strip || area[i].spacer) {
			i++
		}
		if i < end {
			top = i
		}
	}
	p.rows = area[top:end]
	for j, row := range p.rows {
		i := row.at.block
		y := p.startY + j
		if row.activity.kind != "" {
			if p.answer == nil && p.waiting == nil && p.commandsMenu == nil && !p.modelOpen() {
				p.recordActivity(y, row.activity)
			}
			full := append(line{{text: "  "}}, row.head...)
			place(p.startX, y, p.textW, p.ground.renderLine(full.filled(p.ground.ask, p.textW)))
			continue
		}
		block := p.book.page.Blocks[i]
		if !p.blurred && p.window.WorkID == "" && row.at.place == bytesPlace && !row.spacer && len(row.body.runs) > 0 {
			if p.follow {
				p.readPainted = p.window.ReadRevision
			}
			if life := p.window.Lifecycle; life != nil && life.Read != nil && block.Sealed && block.Source.Turn == life.LatestRunID && reply(block) {
				p.appPainted = life.CompletedRevision
			}
		}
		var bg color.Color
		var margin = "  "
		var content line
		if !row.spacer {
			switch row.at.place {
			case changesPlace:
				p.addReadingButton("t", i, p.startX+2, y, min(p.textW-2, ansi.StringWidth(turnChangesLabel)))
			case foldPlace:
				p.addReadingButton("fold", i, p.startX, y, p.textW)
			case linePlace:
				if step := p.book.entries[i].step; step != nil && step.lineCount > 0 {
					p.addReadingButton("step", i, p.startX, y, p.textW)
				}
			case bytesPlace:
				if block.Source.Kind == "pane-output" && row.at.offset == 0 && len(p.book.cache[block.ID].rows) > 1 {
					margin = "▸ "
					if p.book.bodies[block.ID] {
						margin = "▾ "
					}
					p.addReadingButton("output", i, p.startX, y, 2)
				}
			}
		}
		if row.strip {
			bg = p.ground.raise
		}
		switch {
		case row.spacer:
			if row.strip {
				place(p.startX, y, p.textW, p.ground.lip(p.textW, bg, row.at.offset == 0))
				continue
			}
		case row.at.place != bytesPlace || len(row.head) > 0:
			content = frameLine(row.head, row.outcome, p.book.width)
			if p.focus == passageConversation && p.book.anchor == p.book.caret && p.book.caret == row.at {
				for k := range content {
					content[k].under = ansi.UnderlineSingle
				}
			}
			if row.outcome != "" && len(content) > 0 {
				last := &content[len(content)-1]
				if e := p.book.entries[i]; row.at.place == linePlace && e.step != nil && e.state() == "failed" {
					last.role = emberRole
				}
				if at := strings.LastIndex(last.text, "+"); at >= 0 {
					prefix, plusMinus := last.text[:at], last.text[at:]
					if plus, minus, ok := strings.Cut(plusMinus, " −"); ok {
						last.text = prefix
						content = append(content, span{text: plus, role: mossRole}, span{text: " −" + minus, role: emberRole})
					}
				}
			}
		default:
			a, z := p.book.selectionRange(i)
			if p.focus == passageConversation && p.book.anchor == p.book.caret && p.book.caret.block == i && p.book.caret.place == bytesPlace {
				pos := p.book.caret.offset
				row.body.cells(func(_, _, at, end int, _ span) bool {
					if at == pos {
						a, z = at, end
						return false
					}
					return at <= pos
				})
			}
			content = row.body.cut(a, z)
			if row.strip && row.at.offset == 0 && len(row.body.runs) > 0 {
				margin = "› "
			}
			if block.Warning || block.Source.ItemKind == "error" || block.Source.ItemKind == "warning" {
				margin = "! "
				for k := range content {
					content[k].role = emberRole
				}
			} else if !row.strip && !reply(block) {
				if row.diff == '+' {
					bg = p.ground.add
				} else if row.diff == '-' {
					bg = p.ground.del
				} else {
					for k := range content {
						if content[k].role == inkRole {
							content[k].role = faintRole
						}
					}
				}
			}
			binding := p.bindings[api.ReviewBindingItem{Turn: block.Source.Turn, Item: block.Source.Item}]
			if row.strip && len(binding.Markers) > 0 && len(binding.Markers) == len(binding.Citations) {
				content = nil
				row.body.cells(func(x, w, start, end int, s span) bool {
					s.inverse = start >= 0 && start >= a && start < z
					for k, offset := range binding.Markers {
						first := offset - block.StartByte
						label := fmt.Sprintf("[%d]", k+1)
						if first >= 0 && first+len(label) <= len(block.VisibleText) && start >= first && start < first+len(label) && block.VisibleText[first:first+len(label)] == label {
							s.under = ansi.UnderlineSingle
							p.chips = append(p.chips, passageChip{x: p.startX + 2 + x, y: y, width: w, citation: binding.Citations[k]})
							break
						}
					}
					content = append(content, s)
					return true
				})
			}
		}
		full := append(line{{text: margin, role: quietRole}}, content...)
		place(p.startX, y, p.textW, p.ground.renderLine(full.filled(bg, p.textW)))
	}
}
