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
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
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
		if !r.page.Unchanged || p.parkedRoot != nil {
			defer p.countNewBelow()
		}
		p.latestReading = false
		if r.parked {
			// Keep the original editor and effects bound to their visit. The
			// read-only transcript can still follow the app on its new writer.
			if p.parkedRoot == nil || !sameTranscript(*p.parkedRoot, r.page) {
				p.cancelScroll()
			}
			p.parkedEpoch, p.workCurrent, p.parkedRoot = r.page.Epoch, false, &r.page
			p.composerFence++
			p.fail("provider changed · following read-only · check the original action")
			if p.canKeepParkedDraft() {
				p.fail("provider changed · following read-only · /stash keeps your unsent draft")
			}
			if p.following() && !p.drag && (p.visible() || p.window.Conversation == nil) {
				p.showLive(r.page)
			}
			return p.tick()
		}
		if r.currentVisit && r.err == nil {
			p.parkedEpoch, p.parkedRoot = "", nil
		}
	}
	if (r.kind == passageWorkLatest || r.kind == passageQueueEdit || r.kind == passageUsageLimits) && r.window != p.windowGeneration {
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
		p.work.limits = append([]string{identity.Configured(profile.Provider, profile.Label).Mark()}, ConversationUsageLines(*profile, p.browser.now)...)
		if command, _ := p.draftCommand(p.composerDraft()); profile.State == api.QuotaReady && command == commandUsage {
			words, _ := p.editorText()
			return p.changeEditor(0, textedit.SegmentsSize(*words), nil)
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
		confirm.form.set("text", row.Text)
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
				if p.workCurrent {
					p.composerFence++
				}
				p.workCurrent, p.latestFailure = false, failureState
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
		bound := p.boundWriter(*next)
		p.workCurrent = bound &&
			(!slices.Contains(next.Capabilities, api.ManagedSessionProtocol) || next.ComposerSequence > 0 && next.Activity != "unavailable")
		sameLive := bound && previous.Target != nil && *next.Target == *previous.Target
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
				keepEditorObservation(next, previous)
				p.latest.Capabilities = next.Capabilities
				copyComposerControls(&p.latest, *next)
				p.observeEditor(p.latest.Editor)
				p.receiveWorktreeDraft(next)
				p.latest.Turns, p.latest.Clock = next.Turns, next.Clock
				p.latest.RecalledNotes = next.RecalledNotes
				p.observeCompaction(previousOffer)
				p.latest.WorkspaceCWD = next.WorkspaceCWD
				p.latest.ReadRevision = next.ReadRevision
				p.latest.Lifecycle = next.Lifecycle
				p.rememberRecipient()
				if p.visible() && p.following() && !p.drag {
					p.window.Turns, p.window.Clock = next.Turns, next.Clock
					p.window.Capabilities, p.book.page.Capabilities = next.Capabilities, next.Capabilities
					p.window.ReadRevision = next.ReadRevision
					p.window.Lifecycle = next.Lifecycle
				}
				p.recheckDiff()
				if p.workCurrent && next.WorkspaceCWD != "" {
					p.cwd = next.WorkspaceCWD
				}
				return tea.Batch(p.receivedPage(previous), p.tick(), p.flushEditor())
			case !next.Unchanged && valid && r.req.Delta && next.BaseRevision == previous.Revision &&
				next.RetainBlocks != nil && *next.RetainBlocks >= 0 && *next.RetainBlocks <= len(previous.Blocks):
				next.Blocks = append(slices.Clone(previous.Blocks[:*next.RetainBlocks]), next.Blocks...)
			default:
				p.workCurrent = sameLive && same && wasCurrent
				p.latest.Revision = ""
				p.countNewBelow()
				p.latestFailure, p.sourceProblem = "refreshing", "conversation window changed · refreshing"
				return tea.Batch(p.read(passageLatest, "", nil), p.pollComposer())
			}
		}
		if !same {
			p.composerFence++
		}
		keepEditorObservation(next, previous)
		p.latest = r.page
		if !same {
			p.cancelScroll()
		}
		if p.journal == "" && !p.localUnavailable && p.workCurrent && p.latest.Editor != nil {
			p.readLocal()
		}
		p.rememberRecipient()
		p.recheckDiff()
		p.observeEditor(r.page.Editor)
		p.receiveWorktreeDraft(&r.page)
		p.observeCompaction(previousOffer)
		var bindings tea.Cmd
		if p.visible() && p.following() && !p.drag {
			p.showLive(r.page)
			bindings = p.readBindings()
		}
		var rendered tea.Cmd
		if p.visible() && p.following() && r.page.ReadRevision != "" && r.page.ReadRevision != p.readAttempted {
			rendered = func() tea.Msg { return passageRendered{p} }
		}
		if p.workCurrent && next.WorkspaceCWD != "" {
			p.cwd = next.WorkspaceCWD
		}
		return tea.Batch(p.receivedPage(previous), p.tick(), p.flushEditor(), bindings, rendered)
	case passageWorkLatest:
		if p.work != nil {
			if p.work.id != r.req.WorkID || !p.workScope(p.work.target, p.work.epoch) {
				return nil
			}
			p.work = nil
		}
		if p.reveal == nil {
			p.reveal = p.readerReturn()
		}
		p.readAt(r.page, true)
		p.focus = passageConversation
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
				before := p.readerReturn()
				p.readAt(r.page, false)
				if p.highlight(r.req.Seek.Parts) {
					if p.reveal == nil {
						p.reveal = before
					}
					p.focus = passageConversation

					return p.readBindings()
				}
				p.restoreReader(before)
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

func (p *passageView) showPage(page api.ReviewPage) {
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
	p.countNewBelow()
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
	p.holdTop(area, regionIndex(area, p.book.anchor))
	// Revealing a fold may expose additional text between two cited blocks.
	// Only the explicitly verified intervals belong to the saved excerpt.
	if len(picked) > 1 {
		p.book.verified = picked
	}
	p.copy = p.book.selectedText()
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
	for selected := range p.book.selectionParts {
		if selected.Source.DisplayOnly || selected.Source.ExportOnly {
			p.fail("this ledger row does not travel")
			return nil
		}
		if !selected.sealed || selected.Source.Kind != "item" {
			p.fail("wait for the reply to finish")
			return nil
		}
		total += len(selected.Text)
		parts = append(parts, selected.ReviewAnchor)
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
	p.cancelScroll()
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
		if p.window.WorkInspection == nil {
			return nil
		}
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
		p.cancelScroll()
		area := p.regionRows()
		p.holdTop(area, p.viewportTop(area, p.transcriptHeight))
		p.drag = true
		p.save = m.Mod&tea.ModAlt != 0
		row := p.rows[m.Y-p.startY]
		p.dragStart = p.regionAt(row, m.X-p.startX-ledgerMargin)
	case tea.MouseMotionMsg:
		if p.drag && len(p.rows) != 0 {
			row := p.rows[max(0, min(len(p.rows)-1, m.Y-p.startY))]
			p.book.verified, p.book.detached = nil, nil
			p.book.anchor, p.book.caret = p.dragStart, p.regionAt(row, m.X-p.startX-ledgerMargin)
			p.releaseFieldSelection()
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
					if picker := p.attachmentPicker; picker != nil {
						p.askAttachmentAdd(picker, "pasted paths")
					}
					return nil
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
				p.clearSelection()
				return nil
			}
			p.selectRange(p.dragStart, end)
			if p.copy == "" {
				return nil
			}
			p.focus = passageConversation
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
	previewBeforePlace
	bytesPlace
	previewAfterPlace
	turnMetaPlace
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

type blockLayout struct {
	before, after int // omitted lines at the edges of a preview
	text          string
	width         int
	preview       int
	body          api.ReviewByteRange
	lines         []setLine
	rows          []setRow
}

type layoutKey struct {
	source api.ReviewSource
	id     string
	start  int
}

func blockLayoutKey(b api.ReviewBlock) layoutKey { return layoutKey{b.Source, b.ID, b.StartByte} }

type transcriptBook struct {
	page          api.ReviewPage
	entries       []entry
	anchor, caret transcriptPos
	// Only overrides are stored. A turn otherwise follows the global or activity default.
	verified map[int]blockSpan
	detached []scrollSelection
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
	if block == lo.block {
		if lo.place > bytesPlace {
			return -1, -1
		}
		if lo.place == bytesPlace {
			a = lo.offset
		}
	}
	if block == hi.block {
		if hi.place < bytesPlace {
			return -1, -1
		}
		if hi.place == bytesPlace {
			z = hi.offset
		}
	}
	return a, z
}

// Authored line breaks occupy no terminal cell. A selection ending on the
// next line still owns those bytes, including both bytes of CRLF.
func (r transcriptRow) selectedBytes(text string, lo, hi int) (int, int) {
	first, last := -1, -1
	intersect := func(a, z int) {
		a, z = max(a, lo), min(z, hi)
		if a < z {
			if first < 0 {
				first = a
			}
			last = z
		}
	}
	end := r.at.offset
	for _, run := range r.body.runs {
		if run.start >= 0 {
			intersect(run.start, run.end)
			end = run.end
		}
	}
	if strings.HasPrefix(text[end:], "\r\n") {
		intersect(end, end+2)
	} else if strings.HasPrefix(text[end:], "\n") {
		intersect(end, end+1)
	}
	return first, last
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
		start, end := r.selectedBytes(b.page.Blocks[r.at.block].VisibleText, lo, hi)
		if start >= 0 {
			if got.block != r.at.block {
				if !flush() {
					return
				}
				got = blockSpan{r.at.block, start, end}
			} else {
				got.end = end
			}
		}
	}
	flush()
}

func (p *passageView) selectRange(anchor, caret transcriptPos) {
	p.book.anchor, p.book.caret, p.book.verified, p.book.detached = anchor, caret, nil, nil
	p.releaseFieldSelection()
	p.copy = p.book.selectedText()
}

func (p *passageView) releaseFieldSelection() {
	if p.book.anchor != p.book.caret {
		p.collapseComposerSelection()
		if p.browser != nil {
			p.browser.selectField(nil)
		}
	}
}

func (p *passageView) clearSelection() { p.selectRange(p.book.caret, p.book.caret) }

type scrollSelection struct {
	api.ReviewAnchor
	sealed bool
}

func (b *transcriptBook) selectionParts(yield func(scrollSelection) bool) {
	if b.detached != nil {
		for _, part := range b.detached {
			if !yield(part) {
				break
			}
		}
		return
	}
	for s := range b.selected {
		block := b.page.Blocks[s.block]
		if !yield(scrollSelection{api.ReviewAnchor{Source: block.Source,
			StartByte: block.StartByte + s.start, EndByte: block.StartByte + s.end,
			Text: block.VisibleText[s.start:s.end]}, block.Sealed}) {
			return
		}
	}
}

func (b *transcriptBook) selectedText() string {
	var text strings.Builder
	var previous api.ReviewSource
	for part := range b.selectionParts {
		if text.Len() != 0 && previous != part.Source {
			text.WriteByte('\n')
		}
		text.WriteString(part.Text)
		previous = part.Source
	}
	return text.String()
}

func (b *transcriptBook) restoreSelection(old transcriptBook) {
	caret, ok := b.remapPosition(old, old.caret)
	if ok {
		b.caret, b.anchor = caret, caret
	}
	parts := slices.Collect(old.selectionParts)
	if len(parts) == 0 {
		return
	}
	if anchor, anchored := b.remapPosition(old, old.anchor); old.detached == nil && anchored && ok {
		b.anchor = anchor
		if old.verified != nil {
			b.verified = make(map[int]blockSpan, len(old.verified))
			for _, span := range old.verified {
				at, found := b.remapPosition(old, transcriptPos{span.block, bytesPlace, span.start})
				if found {
					b.verified[at.block] = blockSpan{at.block, at.offset, at.offset + span.end - span.start}
				}
			}
		}
		if slices.Equal(slices.Collect(b.selectionParts), parts) {
			return
		}
		b.anchor, b.verified = b.caret, nil
	}
	length := len(parts) - 1
	for i := range parts {
		length += len(parts[i].Text)
		parts[i].Text = strings.Clone(parts[i].Text)
	}
	if len(parts) <= api.ReviewSeekPartsLimit && length <= api.ReviewTextLimit {
		b.detached = parts
	}
}

func projectSourceByte(previous, candidate *api.ReviewBlock, at absoluteSourceByte) (int, bool) {
	if previous.ID != candidate.ID || previous.Source != candidate.Source || previous.WorkID != candidate.WorkID {
		return 0, false
	}
	offset := int(at) - candidate.StartByte
	if offset < 0 || offset > len(candidate.VisibleText) {
		return 0, false
	}
	lo := max(previous.StartByte, candidate.StartByte)
	hi := min(previous.StartByte+len(previous.VisibleText), candidate.StartByte+len(candidate.VisibleText))
	if lo >= hi {
		return offset, previous.StartByte == candidate.StartByte && previous.VisibleText == candidate.VisibleText
	}
	return offset, previous.VisibleText[lo-previous.StartByte:hi-previous.StartByte] == candidate.VisibleText[lo-candidate.StartByte:hi-candidate.StartByte]
}

func (b *transcriptBook) remapPosition(old transcriptBook, pos transcriptPos) (transcriptPos, bool) {
	if pos.block < 0 || pos.block >= len(old.page.Blocks) {
		return transcriptPos{}, false
	}
	if pos.place != bytesPlace && len(old.laid) != 0 {
		a := old.anchorRow(old.laid, regionIndex(old.laid, pos))
		if pos == a.row.at {
			if i, ok := b.resolveRow(b.laid, a); ok {
				return b.laid[i].at, true
			}
		}
		return transcriptPos{}, false
	}
	was := &old.page.Blocks[pos.block]
	at := absoluteSourceByte(was.StartByte + pos.offset)
	match := transcriptPos{block: -1}
	for i := range b.page.Blocks {
		if off, ok := projectSourceByte(was, &b.page.Blocks[i], at); ok {
			if match.block >= 0 {
				return transcriptPos{}, false
			}
			match = transcriptPos{i, pos.place, off}
		}
	}
	return match, match.block >= 0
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
		cached.before, cached.after = before, after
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
					case f.Request != "":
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
				case f.Request != "":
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
		layout := b.blockLayout(i, room, preview)
		list := layout.rows
		if layout.before > 0 {
			all = append(all, transcriptRow{at: transcriptPos{i, previewBeforePlace, 0}, indent: indent,
				head: line{{text: fmt.Sprintf("… %d earlier lines", layout.before), role: quietRole}}})
		}
		if outline && (len(list) > 1 || layout.after > 0) {
			list = []setRow{{runs: append(slices.Clone(list[0].runs), markRun("…")), origin: list[0].origin}}
		}
		for j, set := range list {
			start, _ := set.bounds()
			if start < 0 {
				start = set.origin
			}
			row := transcriptRow{at: transcriptPos{i, bytesPlace, start}, body: set, strip: isStrip(block), indent: indent, number: number}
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
		if layout.after > 0 && !outline {
			all = append(all, transcriptRow{at: transcriptPos{i, previewAfterPlace, 0}, indent: indent,
				head: line{{text: fmt.Sprintf("… %d more lines", layout.after), role: quietRole}}})
		}
		if reply(block) && d >= depthWork && (i+1 == len(b.entries) || b.entries[i+1].turn != turn) {
			if meta := turnMeta(turn); meta != "" {
				all = append(all, transcriptRow{at: transcriptPos{i, turnMetaPlace, 0}, head: line{{text: meta, role: faintRole}}, indent: 2})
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

// A visual index is valid for exactly one projection. Reflow and adjacent
// windows recover the source line, or the owner of a generated ledger row.
type layoutRowIndex int
type absoluteSourceByte int

type rowAnchor struct {
	row        *transcriptRow
	index      layoutRowIndex
	block      *api.ReviewBlock
	byteAt     absoluteSourceByte
	occurrence int
	turn       ledgerTurnKey
	step       stepKey
}

func (b *transcriptBook) anchorRow(rows []transcriptRow, index int) rowAnchor {
	if index < 0 || index >= len(rows) {
		return rowAnchor{}
	}
	r := &rows[index]
	block := &b.page.Blocks[r.at.block]
	e := b.entries[r.at.block]
	a := rowAnchor{row: r, index: layoutRowIndex(index), block: block, byteAt: absoluteSourceByte(block.StartByte + r.at.offset), turn: e.turn.key}
	if e.step != nil {
		a.step = e.step.key
	}
	// A generated label in an empty table field can share its source boundary.
	for i := index - 1; i >= 0 && rows[i].at == r.at; i-- {
		a.occurrence++
	}
	return a
}

func (b *transcriptBook) resolveRow(rows []transcriptRow, a rowAnchor) (int, bool) {
	if a.row == nil || len(rows) == 0 {
		return 0, false
	}
	if int(a.index) < len(rows) && a.row == &rows[a.index] {
		return int(a.index), true
	}
	pos := a.row.at
	match := -1
	for i, block := range b.page.Blocks {
		e := b.entries[i]
		target := transcriptPos{i, pos.place, pos.offset}
		switch {
		case pos.place == bytesPlace:
			var ok bool
			if target.offset, ok = projectSourceByte(a.block, &block, a.byteAt); !ok {
				continue
			}
		case (pos.place == foldPlace || pos.place == turnMetaPlace || pos.place == changesPlace) && a.turn.id != "":
			if e.turn.key != a.turn {
				continue
			}
		case (pos.place == linePlace || pos.place == captionPlace) && a.step.id != "":
			if e.step == nil || e.step.key != a.step {
				continue
			}
		default:
			if block.ID != a.block.ID || block.WorkID != a.block.WorkID || block.Source != a.block.Source {
				continue
			}
		}
		j := regionIndex(rows, target)
		found := rows[j].at
		if found == target {
			for j > 0 && rows[j-1].at == target {
				j--
			}
			j += a.occurrence
			if j >= len(rows) || rows[j].at != target {
				continue
			}
		} else {
			if found.block != i || found.place != bytesPlace || pos.place != bytesPlace {
				continue
			}
			lo, hi := rows[j].body.bounds()
			if target.offset < lo || target.offset >= hi {
				continue
			}
		}
		if match >= 0 {
			return 0, false
		}
		match = j
	}
	return match, match >= 0
}

// nearestRow is only for reflow of the same book. A caption may disappear
// when its command fits on one line, and a fold can hide an entire body.
func (b *transcriptBook) nearestRow(rows []transcriptRow, at transcriptPos) int {
	i := regionIndex(rows, at)
	if len(rows) == 0 || at.block < 0 || at.block >= len(b.entries) {
		return i
	}
	if rows[i].at == at || at.place == bytesPlace && rows[i].at.place == bytesPlace && rows[i].at.block == at.block {
		return i
	}
	if i+1 < len(rows) && at.place == bytesPlace && rows[i+1].at.place == bytesPlace && rows[i+1].at.block == at.block {
		return i + 1
	}
	e := b.entries[at.block]
	if e.step != nil {
		head := transcriptPos{e.step.first, linePlace, 0}
		if j := regionIndex(rows, head); rows[j].at == head {
			return j
		}
	}
	if e.turn.header >= 0 {
		head := transcriptPos{e.turn.header, foldPlace, 0}
		if j := regionIndex(rows, head); rows[j].at == head {
			return j
		}
	}
	return i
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
		p.reflowLedger(pos, false, depth == depthWork, func() { b.folds[e.turn.key] = depth })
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
		p.reflowLedger(pos, false, !open, func() { b.bodies[f.key] = !open })
	default:
		return false
	}
	return true
}

func (p *passageView) reflowLedger(at transcriptPos, chooseNearest, revealing bool, change func()) {
	b := &p.book
	// The old paint is still the geometry of the key the person pressed.
	y := regionIndex(p.rows, at)
	if revealing {
		reopened, ok := p.reopenScrollFold(at)
		if !ok {
			p.fail("cannot reopen fold across this history boundary")
			return
		}
		at = reopened
	}
	change()
	b.laid = nil
	area := p.regionRows()
	if len(area) == 0 {
		return
	}
	i := b.nearestRow(area, at)
	if chooseNearest {
		at = area[i].at
		// A folded heading may already have been visible above the old caret.
		if len(p.rows) > 0 && (at.place == foldPlace || at.place == linePlace) {
			if j := regionIndex(p.rows, at); p.rows[j].at == at {
				y = j
			}
		}
	}
	p.selectRange(at, at)
	p.cancelScroll()
	p.holdTop(area, i-y)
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
	p.cancelScroll()
	b.caret, b.verified, b.detached = pos, nil, nil
	top := p.viewportTop(area, p.transcriptHeight)
	at := regionIndex(area, pos)
	p.holdTop(area, min(at, max(top, at-max(1, p.transcriptHeight)+1)))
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
	top := p.viewportTop(area, height)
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
			if p.following() {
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
			if e.step != nil && e.step.Request != "" {
				p.addReadingButton("request", i, p.startX, y, width)
			} else if e.step != nil && e.step.hasBody {
				p.addReadingButton("step", i, p.startX, y, width)
			}
		}
		content = frameLine(content, row.outcome, max(1, p.book.width-row.indent))
		if row.outcome != "" && len(content) > 0 {
			if row.at.place == linePlace && e.step != nil && (e.state() == "failed" || e.step.Request != "") {
				content[len(content)-1].role = emberRole
			}
		}
		full = append(full, content...)
		place(p.startX, y, width, p.ground.renderLine(full.filled(bg, width)))
	}
}
