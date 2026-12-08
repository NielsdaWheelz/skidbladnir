package sessionui

import (
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
)

// A citation can revisit a reader already on the way back. Each link owns
// the position it left; the reader itself still owns its one editor.
type passageHistory struct {
	reader   *passageView
	previous *passageHistory
	position passageReturn
	reveal   *passageReturn
	citation bool
	row      int
	link     pointerTarget
	copy     string
}

func (p *passageView) back() tea.Cmd {
	back := passageBack{p, p.previous}
	return func() tea.Msg { return back }
}

func (p *passageView) history() *passageHistory {
	return &passageHistory{
		reader: p, previous: p.previous, position: passageReturn{p.book, p.window, p.focus, p.follow},
		reveal: p.reveal, citation: p.jumpBack, row: p.row, link: p.familyShelf.selected, copy: p.copy,
	}
}

func (m *model) reader(ref fleetclient.Reference, name, cwd, profile string) *passageView {
	if m.managedViews == nil {
		m.managedViews = make(map[fleetclient.Reference]*passageView)
	}
	p := m.managedViews[ref]
	if p == nil {
		p = openPassageView(m.ctx, m.client, ref, name)
		p.browser, p.ground, p.triage = m, &m.ground, &m.triage
		p.readLocal(m.readerTTY != nil && m.readerTTY.savedOnly)
		p.cwd, p.inventoryCWD = cwd, cwd
		m.managedViews[ref] = p
		if m.readerTTY == nil {
			p.leave = func() tea.Msg { return passageLeave{p} }
		}
	}
	p.name, p.profile = name, profile
	return p
}

func (p *passageView) tabTarget() browserRowKey {
	return browserRowKey{kind: browserSession, ref: p.ref, actor: p.tabWriter}
}

func (m *model) openManaged(row *fleetclient.Row) tea.Cmd { return m.openManagedTab(row, 0, nil) }

func (m *model) readerForSession(row *fleetclient.Row) *passageView {
	s := row.Session
	ref := s.Ref.Reference
	writer := sessionBrowserRow(row).key.actor
	if old := m.managedViews[ref]; old != nil && ref.ConversationID == "" && old.tabWriter != (api.PeerForeground{}) && old.tabWriter != writer {
		// A new foreground in the same pane starts with its own read. A late
		// response to the old reader still carries its original recipient.
		old.closeHostTerminal()
		old.cancel()
		delete(m.managedViews, ref)
	}
	profile := ""
	if s.Agent != nil {
		profile = s.Agent.Profile
	} else if old := m.managedViews[ref]; old != nil {
		profile = old.profile
	}
	p := m.reader(ref, s.Name, s.CWD, profile)
	if target, bound := s.ManagedLiveTarget(); bound {
		if p.live == nil || *p.live != target {
			p.live = &target
			p.tabWriter = writer
			p.latestReading, p.workCurrent = false, false
			p.windowGeneration++
		}
	} else {
		p.tabWriter = writer
	}
	return p
}

func (m *model) openManagedTab(row *fleetclient.Row, number int, work *passageWorkVisit) tea.Cmd {
	p := m.readerForSession(row)
	tab := number
	if tab == 0 {
		tab = m.currentTab()
	}
	if p == m.managed {
		if m.nav != nil {
			_ = m.resumePane(m.nav.origin)
		}
		m.cancelReaderOpen()
		if m.rail.client != nil {
			m.setTab(tab, p.tabTarget())
		}
		if work != nil {
			return p.visitWork(*work)
		}
		return nil
	}
	return m.requestReader(readerOpen{reader: p, number: number, tab: tab, work: work})
}

func (p *passageView) visible() bool {
	return p.browser != nil && p.browser.managed == p && !p.browser.terminalLent
}

func (p *passageView) closeViewedSession(terminal *fleetclient.RawTerminalTarget) *branchDialog {
	if !p.visible() {
		return nil
	}
	ref, name, actor := p.ref, p.name, p.tabWriter
	if terminal != nil {
		ref, name, actor = terminal.Reference, terminal.Handle(), api.PeerForeground{}
		if row := p.browser.rowForReference(ref); row != nil {
			name = row.Session.Name
			actor = sessionBrowserRow(row).key.actor
		}
	}
	label := ref.Machine
	if index := p.browser.peerIndex(ref.Machine); index >= 0 {
		label = p.browser.peers[index].Label
	}
	return p.browser.openCloseTarget(ref, name, label, actor, terminal)
}

func (m *model) closeReaders() {
	for _, p := range m.managedViews {
		p.closeHostTerminal()
		p.cancel()
	}
}

// hideReader takes the reader on screen off it. Its draft, place and way back
// stay; its queued send, drag and checkout lane belong to the screen.
func (m *model) hideReader() {
	m.cancelReaderOpen()
	m.rail.unlistedReaderTab = 0
	if p := m.managed; p != nil {
		p.leaveStatusQuestion()
		if d := m.fold.branch; d != nil && d.reader == p {
			m.leaveClose()
		}
		p.lastEscape = time.Time{}
		p.sendAfterEdit, p.drag = nil, false
		p.retireCheckout()
		m.managed = nil
	}
}

func (m *model) resumeReader(p *passageView) tea.Cmd {
	if m.rail.client != nil && p.ref.ConversationID == "" && p.tabWriter != (api.PeerForeground{}) {
		if row := m.rowForReference(p.ref); row != nil && sessionBrowserRow(row).key != p.tabTarget() {
			m.refuse("the selected writer changed")
			return nil
		}
	}
	m.cancelReaderOpen()
	if m.managed != p {
		p.requestSeen = nil
		m.hideReader()
	}
	m.managed = p
	p.readPainted, p.appPainted, p.appRun = "", "", ""
	if p.parkedEpoch == "" && p.follow && p.latest.Revision != "" && (p.window.Revision != p.latest.Revision || p.window.Epoch != p.latest.Epoch) {
		p.showPage(p.latest, true)
	}
	if m.rail.client != nil {
		m.setTab(m.currentTab(), p.tabTarget())
	}
	width, height := m.readerSize()
	var checkout tea.Cmd
	if index := m.peerIndex(p.ref.Machine); index >= 0 {
		checkout = p.observeCheckoutTarget(m.peers[index])
	}
	_, resized := p.Update(tea.WindowSizeMsg{Width: width, Height: height})
	if checkout == nil && resized == nil {
		checkout = p.readCheckout()
	}
	return tea.Batch(p.read(passageLatest, "", nil), checkout, resized)
}

// readerBar is whether the tab bar is the window's first line over a reader:
// while a tab exists, where the reader keeps its least height under it. A
// reader run alone has no tabs.
func (m *model) readerBar() bool {
	return m.tabbed() && m.rail.state.Rows > readerRows
}

// readerSize is the reader's window: the compositor's, less the tab bar's
// row, or a reader run alone's own terminal.
func (m *model) readerSize() (width, height int) {
	switch {
	case m.rail.client == nil:
		return m.width, m.height
	case m.readerBar():
		return m.rail.state.Columns, m.rail.state.Rows - 1
	}
	return m.rail.state.Columns, m.rail.state.Rows
}

// sizeReader gives the reader on screen the window's new size, or the row the
// tab bar took or gave back.
func (m *model) sizeReader() tea.Cmd {
	p := m.managed
	width, height := m.readerSize()
	if p == nil || p.width == width && p.height == height {
		return nil
	}
	_, resized := p.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return resized
}

// barGesture is whether a pointer event over a reader under the tab bar is the
// browser's: a press on the bar, and what follows while the browser holds that
// press on a tab, which a motion ends. The reader hears every other one, in its
// own rows.
func (m *model) barGesture(message tea.MouseMsg) bool {
	switch message.(type) {
	case tea.MouseClickMsg:
		return message.Mouse().Y == 0
	case tea.MouseWheelMsg:
		return false
	}
	return m.touch.pressed.kind != 0
}

// readerRow is a pointer event in the reader's rows, which start under the
// tab bar.
func readerRow(message tea.MouseMsg) tea.MouseMsg {
	switch event := message.(type) {
	case tea.MouseClickMsg:
		event.Y--
		return event
	case tea.MouseReleaseMsg:
		event.Y--
		return event
	case tea.MouseMotionMsg:
		event.Y--
		return event
	case tea.MouseWheelMsg:
		event.Y--
		return event
	}
	panic("invalid mouse message")
}

func canVisitManagedSession(s fleetclient.Session) bool {
	_, bound := s.ManagedLiveTarget()
	return bound || managedSession(s)
}

func managedSession(s fleetclient.Session) bool {
	return s.Open.Kind == "managed" && s.Agent != nil
}

// A cold reader has no usable page yet. Keep its destination uncommitted
// until the first normal review read succeeds.
type readerOpen struct {
	operation   statusOperation
	created     bool // the creation receipt can arrive before the next inventory
	keepBack    bool // a provider switch replaces the writer within its existing history
	reader      *passageView
	number, tab int
	previous    *visit
	work        *passageWorkVisit
	stageKeys   bool
}

func (m *model) cancelReaderOpen() {
	if open := m.rail.waitingReader; open != nil {
		m.rail.waitingReader = nil
		m.status.finish(open.operation, nil)
	}
}

func (m *model) requestReader(request readerOpen) tea.Cmd {
	m.cancelReaderOpen()
	request.operation = m.status.begin()
	open := &request
	opening := m.beginPaneOpening(paneManagedOpening{open})
	return m.schedulePaneOpening(func() tea.Cmd { return m.attachReader(open, opening) })
}

func (m *model) attachReader(open *readerOpen, opening bool) tea.Cmd {
	p := open.reader
	ready := m.readerTTY != nil || p.window.Conversation != nil
	if ready && !opening {
		return m.showReader(open)
	}
	var retired tea.Cmd
	if v := m.rail.visit; v != nil {
		if !opening {
			open.previous, open.stageKeys = v, m.rail.state.StageKeys
			if !v.presented {
				open.previous, open.stageKeys = v.previous, v.previousStageKeys
			}
		}
		// Only the list can accept input while the new reader is loading.
		// Save the source for recovery, including its original Back target.
		if err := m.rail.client.Table(v.id); err != nil {
			m.failPaneReader(open, "could not detach from "+v.subject()+".")
			return nil
		}
		savedReturn := v.returnTo
		v.returnTo = nil
		retired = m.readRail(nil)
		v.returnTo = savedReturn
	}
	if ready {
		return tea.Batch(retired, m.showReader(open))
	}
	m.rail.waitingReader = open
	return tea.Batch(retired, p.read(passageLatest, "", nil))
}

func (m *model) showReader(open *readerOpen) tea.Cmd {
	if m.navOpening == nil {
		m.status.finish(open.operation, nil)
	}
	p := open.reader
	if row := m.rowForReference(p.ref); row != nil {
		m.prepareOpen(row, open.number)
	}
	if open.number != 0 {
		m.hideReader()
	}
	p.gitTargetMissing = false
	if source := m.managed; source != nil && source != p && !open.keepBack {
		p.previous, p.jumpBack = source.history(), false
	}
	if m.rail.client != nil {
		m.setTab(open.tab, p.tabTarget())
	}
	command := m.resumeReader(p)
	if open.work != nil {
		command = tea.Batch(command, p.visitWork(*open.work))
	}
	if open.created && m.rail.client != nil && m.tree[p.ref.SessionRef()] == nil {
		m.rail.unlistedReaderTab = open.tab
	}
	if current := m.rail.visit; current != nil && m.rail.state.Live {
		return tea.Batch(command, m.moveKeys(func() movementResult {
			return movementResult{err: m.rail.client.Table(current.id)}
		}))
	}
	return command
}

func (m *model) followCitation(result passageSourceResolved) tea.Cmd {
	p := result.from
	if !p.searching || result.generation != p.seekGeneration {
		return nil
	}
	p.searching = false
	p.seekCancel()
	p.seekCancel = nil
	if result.panes != nil && result.panes != m.nav {
		return nil
	}
	if result.err != nil {
		p.fail(reviewError(result.err))
		return nil
	}
	observed := fleetclient.Row{Session: result.session}
	if current := m.rowForReference(result.ref); current != nil && sessionBrowserRow(current).key != sessionBrowserRow(&observed).key {
		p.fail("the original writer changed")
		return nil
	}
	if t := result.page.Target; t != nil && !boundSavedWriter(result.session, t) {
		p.fail("the original writer changed")
		return nil
	}
	next := m.readerForSession(&observed)
	history := p.history()
	window, book := next.window, next.book
	next.showPage(result.page, false)
	if !next.highlight(result.citation.Parts) {
		next.window, next.book = window, book
		p.fail("original position unavailable")
		return nil
	}
	next.previous = history
	if next.latest.Conversation == nil {
		next.latest.Conversation = result.page.Conversation
	}
	p.sendAfterEdit = nil
	next.follow, next.focus, next.jumpBack, next.reveal = false, passageConversation, true, nil
	if result.panes != nil {
		m.beginPaneOpening(paneManagedOpening{&readerOpen{reader: next}})
	}
	return tea.Batch(m.resumeReader(next), next.readBindings())
}

func (m *model) visitReaderFamily(p *passageView, target pointerTarget) tea.Cmd {
	if !p.visible() || m.rail.moving || !p.admitsFamilyVisit(target) {
		p.fail(listingChanged)
		return nil
	}
	row, reason := m.sessionLinkRow(target)
	if reason == "" {
		if m.readerTTY == nil {
			reason = m.attachGuard(*row)
		} else if !managedSession(row.Session) && !terminal.ValidSize(p.width, p.height) {
			reason = attachSize + "; nothing was sent."
		}
	}
	if reason != "" {
		p.fail(reason)
		return nil
	}
	if m.readerTTY == nil {
		m.selectLinkedRow(row)
	}
	p.familyShelf.tree = nil
	return m.enter(target.ref)
}

func (m *model) updateReader(message tea.Msg) (tea.Cmd, bool) {
	p := m.managed
	switch event := message.(type) {
	case exactCloseMsg:
		if event.dialog.reader != nil {
			return m.onExactClose(event), true
		}
	case branchClosedMsg:
		if event.dialog.reader != nil {
			return m.onBranchClosed(event), true
		}
	}
	if d := m.fold.branch; d != nil && d.reader != nil && d.reader == p {
		switch input := message.(type) {
		case tea.KeyPressMsg:
			if !m.busy {
				for _, entry := range m.branchKeys() {
					if slices.Contains(entry.keys, input.String()) {
						if entry.refusal(m) != "" {
							return nil, true
						}
						return entry.act(m), true
					}
				}
				return m.cancelBranch(), true
			}
			return nil, true
		case tea.MouseMsg, tea.PasteMsg:
			return nil, true
		}
	}
	if open := m.rail.waitingReader; open != nil {
		switch input := message.(type) {
		case tea.KeyPressMsg:
			if input.String() == "esc" {
				m.cancelReaderOpen()
				return m.restoreVisit(open.previous, open.stageKeys), true
			}
			// While the destination is opening, typing belongs to neither the
			// previous reader nor the list. Only an explicit tab choice can replace it.
			if m.optionKey(input) {
				return m.onKey(input), true
			}
			return nil, true
		case tea.PasteMsg:
			return nil, true
		case tea.MouseMsg:
			return nil, m.paintedPointer.target.kind != pointerTab && m.touch.pressed.kind != pointerTab
		}
	}
	if k, ok := message.(tea.KeyPressMsg); ok {
		if from := m.detachFrom; from != nil {
			m.detachFrom = nil
			if from != p || m.terminalLent || m.rail.moving {
				from.detachKey = nil
				return nil, true
			}
		}
		if p != nil && !m.terminalLent && !m.rail.moving && k.String() == "ctrl+b" {
			m.detachFrom = p
		}
	} else {
		switch message.(type) {
		case tea.MouseMsg, tea.PasteMsg, tea.BlurMsg, tea.FocusMsg:
			if from := m.detachFrom; from != nil {
				from.detachKey = nil
				m.detachFrom = nil
			}
		}
	}

	var owner *passageView
	switch event := message.(type) {
	case passageTerminalEvent:
		return event.view.receiveTerminal(event), true
	case passageBack:
		if p == event.from && p.previous == event.history && event.history != nil && !m.terminalLent {
			h := p.previous
			next, position := h.reader, h.position
			next.previous, next.reveal, next.jumpBack = h.previous, h.reveal, h.citation
			next.row, next.familyShelf.selected, next.copy = max(0, min(len(next.shelf)-1, h.row)), h.link, h.copy
			next.book, next.window, next.focus, next.follow = position.book, position.window, position.focus, position.follow
			return m.resumeReader(next), true
		}
	case passageSwitchResult:
		return m.finishSwitch(event), true
	case passageSideChatResult:
		return event.view.settleSideChat(event), true
	case passageOpened:
		source := event.from
		if event.forkID != "" {
			if source.local.Fork == nil || source.local.Fork.ID != event.forkID {
				return nil, true
			}
			source.workBusy = false
			if event.err != nil {
				if event.forkNotSent && source.local.Fork.Opening {
					source.local.Fork.Opening = false
					if !source.persist() {
						source.local.Fork.Opening = true
						source.workNotice, source.workNoticeFailed = source.resultText()
						return nil, true
					}
				}
				source.workNotice, source.workNoticeFailed = reviewError(event.err), true
				return nil, true
			}
			if !source.visible() {
				source.workNotice, source.workNoticeFailed = "conversation ready · open result to visit", false
				return nil, true
			}
			source.work, source.workNotice = nil, ""
		}
		if source.visible() {
			next := m.reader(event.ref, event.name, event.cwd, event.profile)
			if row := m.rowForReference(event.ref); row != nil && row.Session.Ref.Reference == event.ref && managedSession(row.Session) && row.Session.Agent.Profile == event.profile {
				next = m.readerForSession(row)
			}
			if next.latest.Conversation == nil {
				next.latest.Conversation = event.conversation
			}
			source.sendAfterEdit = nil
			return m.requestReader(readerOpen{reader: next, tab: m.currentTab(), created: true}), true
		}
	case filePreviewClosed:
		_, command := event.view.Update(event)
		return command, true
	case checkoutMore:
		if reader := m.managedViews[event.view.ref]; reader != nil {
			for diff := reader.diff; diff != nil; diff = diff.parent {
				if diff == event.view {
					_, command := diff.Update(event)
					return command, true
				}
			}
		}
		return nil, true // The requesting diff has been closed.
	case passageSourceResolved:
		if p == event.from && !m.terminalLent {
			return m.followCitation(event), true
		}
		// The source can be resumed and searched again.
		if event.from.searching && event.generation == event.from.seekGeneration {
			event.from.searching = false
			event.from.seekCancel()
			event.from.seekCancel = nil
		}
	case passageLeave:
		if p == event.from && !m.terminalLent {
			p.retireCheckout()
			p.book.folds = nil
			p.book.bodies = nil
			p.follow = true
			p.showPage(p.latest, true)
			p.copy = ""
			p.reveal = nil
			p.focus = passageEditor
			m.managed = nil
			m.selectVisit(p.ref)
			return m.refresh(false), true
		}
	case readerTerminalReleased:
		if m.readerTTY.loan == event.loan {
			return m.lendReaderTerminal(event.loan.target, event.loan, event.err), true
		}
		return nil, true
	case readerTerminalEnded:
		return m.restoreReaderTerminal(event), true
	case triageBatch:
		if p == nil || p.triage != event.notice {
			return nil, false
		}
		owner = p
	case triageSynced:
		if p == nil {
			return nil, false
		}
		owner = p
	case lifecycleReply:
		if p == nil || p.lifecycle != event.menu {
			return nil, false
		}
		owner = p
	case passageRead:
		if event.view.ctx.Err() != nil || event.originEpoch != event.view.readEpoch() || event.live != event.view.live {
			return nil, true
		}
		if event.currentVisit {
			event.parked, event.err = event.view.observeCurrentVisit(event.page)
			message = event
		}
		if event.kind == passageLatest && event.view.window.Conversation == nil && event.view != p && m.readerTTY == nil {
			open := m.rail.waitingReader
			if open == nil || open.reader != event.view {
				// The user left before this reader first opened.
				event.view.latestReading = false
				return nil, true
			}
			m.rail.waitingReader = nil
			row := m.rowForReference(event.view.ref)
			var failure string
			var sameBinding bool
			if row != nil && event.live != nil {
				current, live := row.Session.ManagedLiveTarget()
				sameBinding = live && current == *event.live
			}
			switch {
			case event.err != nil:
				failure = reviewError(event.err)
			case row == nil && !open.created || row != nil && (row.Session.Ref.Reference != event.view.ref || !canVisitManagedSession(row.Session) ||
				event.live != nil && !sameBinding ||
				event.live == nil && event.view.tabWriter != (api.PeerForeground{}) && sessionBrowserRow(row).key.actor != event.view.tabWriter):
				failure = listingChanged
			case event.page.Conversation == nil:
				failure = "no conversation page was returned"
			case !event.currentVisit && event.view.latest.Conversation != nil && *event.view.latest.Conversation != *event.page.Conversation:
				failure = "the selected conversation changed"
			case event.page.Target == nil || event.page.Target.Session != event.view.ref.SessionRef() || event.page.Target.PaneID != event.view.ref.PaneID ||
				event.live == nil && (!event.currentVisit && event.page.Target.Profile != event.view.profile || row != nil && !boundSavedWriter(row.Session, event.page.Target)):
				failure = "the selected writer could not be verified"
			}
			if failure != "" {
				event.view.latestReading = false
				m.failPaneReader(open, "could not open "+event.view.name+" · "+failure)
				return m.restoreVisit(open.previous, open.stageKeys), true
			}
			event.view.tabWriter = event.page.Target.Foreground
			if event.live != nil {
				event.view.profile = event.page.Target.Profile
			}
			// latestReading remains set during showReader: it reuses this read.
			show := m.showReader(open)
			_, accept := event.view.Update(event)
			return tea.Batch(show, accept), true
		}
		owner = event.view
	case codeQuoteResult:
		owner = m.managedViews[event.view.ref]
	case passageDetailRead:
		owner = event.view
	case passageAppClosed:
		owner = event.view
	case passageFigureRead:
		if event.view != p || m.terminalLent {
			event.figure.cancel()
			return nil, true
		}
		owner = p
	case passagePlanDownloaded:
		owner = event.view
	case passageRendered:
		owner = event.view
	case appReadReply:
		owner = event.view
	case passageTranscriptResult:
		owner = event.view
	case passageQueueStaged:
		owner = event.view
	case passageWorkResult:
		owner = event.view
	case passageQuestionStaged:
		owner = event.view
	case passageAnswerResult:
		owner = event.view
	case passageQueueReceipts:
		owner = event.view
	case passageClock:
		owner = event.view
	case passageTick:
		if event.view == p && !m.terminalLent {
			owner = p
		}
	case passageFlush:
		owner = event.view
	case passageStashFiles:
		owner = event.view
	case passageEditResponse:
		owner = event.view
	case passageSendResponse:
		owner = event.view
	case passageChildResponse:
		owner = event.view
	case forkTrustResponse:
		owner = event.view
	case passageHistoryRead:
		owner = event.view
	case passageHistorySaved:
		owner = event.view
	case passageThreadResponse:
		owner = event.view
	case passageWorkspaceResponse:
		owner = event.view
	case passageAttachmentPicked:
		owner = event.view
	case passageAttachmentsStaged:
		owner = event.view
	case passageBindings:
		owner = event.view
	case passageControlAnswer:
		owner = event.view
	case passageCheckout:
		owner = event.view
	case passageReviewHandoff:
		owner = event.view
	case tea.WindowSizeMsg:
		// The browser reads the window from the compositor and sizes the reader
		// under the tab bar (sizeReader).
		if m.readerTTY == nil {
			return nil, false
		}
		if m.rail.client != nil {
			return nil, false // readRail owns the outer dimensions.
		}
		m.width, m.height = event.Width, event.Height
		if !m.terminalLent {
			owner = p
		}
	case tea.BlurMsg, tea.FocusMsg:
		if m.readerTTY != nil && m.recapFocus != nil && !m.terminalLent {
			m.recapFocus.event++
			_, m.recapFocus.focused = message.(tea.FocusMsg)
		}
		if p == nil {
			return nil, false
		}
		if !m.terminalLent {
			owner = p
		}
	case tea.MouseMsg, tea.KeyPressMsg, tea.PasteMsg:
		if p == nil || m.readerTTY == nil && m.optionKey(message) {
			return nil, false
		}
		if mouse, pointer := message.(tea.MouseMsg); pointer && m.readerBar() {
			if m.barGesture(mouse) {
				return nil, false
			}
			message = readerRow(mouse)
		}
		if !m.terminalLent && !m.rail.moving {
			owner = p
		}
	default:
		return nil, false
	}
	if owner == nil {
		return nil, true
	}
	_, command := owner.Update(message)
	return command, true
}
