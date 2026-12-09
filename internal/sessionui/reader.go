package sessionui

import (
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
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
	copy     string
}

func (p *passageView) back() tea.Cmd {
	back := passageBack{p, p.previous}
	return func() tea.Msg { return back }
}

func (p *passageView) history() *passageHistory {
	return &passageHistory{
		reader: p, previous: p.previous, position: passageReturn{p.book, p.window, p.focus, p.follow},
		reveal: p.reveal, citation: p.jumpBack, row: p.row, copy: p.copy,
	}
}

func (m *model) reader(ref fleetclient.Reference, name, cwd, profile string) *passageView {
	if m.managedViews == nil {
		m.managedViews = make(map[fleetclient.Reference]*passageView)
	}
	p := m.managedViews[ref]
	if p == nil {
		p = openPassageView(m.ctx, m.client, ref, name)
		i := m.peerIndex(ref.Machine)
		if row := m.rowForReference(ref); row != nil && i < len(m.inventoryLanes) && m.inventoryLanes[i] != nil {
			live, managed := row.Session.ManagedLiveTarget()
			caps := m.peers[i].LifecycleAuthority
			if managed && live.Valid() && caps != nil {
				p.ctx, p.visit = fleetclient.WithManagedVisit(p.ctx, live, caps.StoreIncarnation, m.inventoryLanes[i].route)
				p.visit.SetCurrent(m.peers[i].OK)
			}
		}
		p.browser, p.ground, p.triage = m, &m.ground, &m.triage
		p.readLocal()
		p.cwd, p.inventoryCWD = cwd, cwd
		m.managedViews[ref] = p
		if !m.standalone {
			p.leave = func() tea.Msg { return passageLeave{p} }
		}
	}
	p.name, p.profile = name, profile
	return p
}

func (p *passageView) legacyActionsAllowed() bool {
	return p.visit == nil || p.visit.IsCurrent() && p.client.CurrentRoute(p.ref.Machine) == p.visit.Route
}

func (p *passageView) closedVisit() bool {
	return p.ctx != nil && p.ctx.Err() != nil || p.visit != nil && p.client.CurrentRoute(p.ref.Machine) != p.visit.Route
}

func (m *model) retireReader(p *passageView) {
	if p == m.chat() {
		m.hideReader()
	} else if open := m.rail.waitingReader; open != nil && open.reader == p {
		m.cancelReaderOpen()
	}
	if p.visit != nil {
		p.visit.SetCurrent(false)
	}
	p.closeHostTerminal()
	p.cancel()
	delete(m.managedViews, p.ref)
}

// Only a current row with the same route, store and binding can promote a
// retained reader. A confirmed change ends the old visit, including its cache.
func (m *model) syncReaderVisits(machine string) {
	i := m.peerIndex(machine)
	for ref, p := range m.managedViews {
		visit := p.visit
		if ref.Machine != machine || visit == nil {
			continue
		}
		if i < 0 || m.client.CurrentRoute(machine) != visit.Route || m.peers[i].LifecycleAuthority == nil || m.peers[i].LifecycleAuthority.StoreIncarnation != visit.Store || m.peers[i].LifecycleAuthority.Enrollment != visit.Target.Address.Enrollment {
			m.retireReader(p)
			continue
		}
		if !m.peers[i].OK {
			visit.SetCurrent(false)
			p.visitStore = visit.Store
			p.sendAfterEdit = nil
			continue
		}
		row := m.rowForReference(ref)
		if row != nil {
			if live, ok := row.Session.ManagedLiveTarget(); ok && live == visit.Target {
				visit.SetCurrent(true)
				p.visitStore = ""
				continue
			}
		}
		m.retireReader(p)
	}
}

func (p *passageView) tabTarget() browserRowKey {
	return browserRowKey{kind: browserSession, ref: p.ref, actor: p.tabWriter}
}

func (m *model) openManaged(row *fleetclient.Row) tea.Cmd { return m.openManagedTab(row, 0, nil) }

func (m *model) readerForSession(row *fleetclient.Row) *passageView {
	s := row.Session
	ref := s.Ref.Reference
	writer := sessionBrowserRow(row).key.actor
	if old := m.managedViews[ref]; old != nil && (ref.ConversationID == "" && old.tabWriter != (api.PeerForeground{}) && old.tabWriter != writer || old.visit == nil && m.retainedAuthority(ref.Machine) != nil) {
		// A new foreground in the same pane starts with its own read. A late
		// response to the old reader still carries its original recipient.
		m.retireReader(old)
	}
	profile := ""
	if s.Agent != nil {
		profile = s.Agent.Profile
	} else if old := m.managedViews[ref]; old != nil {
		profile = old.profile
	}
	p := m.reader(ref, s.Name, s.CWD, profile)
	if target, bound := s.ManagedLiveTarget(); bound {
		store := p.visitStore
		if caps := m.retainedAuthority(row.Machine); caps != nil {
			store = caps.StoreIncarnation
		}
		if p.live == nil || *p.live != target || p.visitStore != store || m.retainedAuthority(row.Machine) != nil {
			p.visitStore = store
			p.live = &target
			p.tabWriter = writer
			p.latestReading, p.workCurrent = false, false
			p.latest.ComposerSequence = 0
			p.composerFence++
			p.windowGeneration++
		}
	} else {
		p.tabWriter = writer
	}
	return p
}

func (m *model) openManagedTab(row *fleetclient.Row, number int, work *passageWorkVisit) tea.Cmd {
	if !row.Available && !m.hostChecking(*row) {
		if _, exact := row.Session.ManagedLiveTarget(); !exact || !m.rowVisitAllowed(*row) {
			m.fail("writer changed · reopen from sessions")
			return nil
		}
	}
	p := m.readerForSession(row)
	tab := number
	if tab == 0 {
		tab = m.currentTab()
	}
	if m.retainedAuthority(row.Machine) != nil && (p.visit == nil || p.visit.Route != m.client.CurrentRoute(row.Machine)) {
		m.fail("writer changed · reopen from sessions")
		return nil
	}
	if p == m.chat() {
		m.listKeys = false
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
	open := readerOpen{reader: p, number: number, tab: tab, work: work}
	if m.retainedAuthority(row.Machine) != nil {
		open.route = m.client.CurrentRoute(row.Machine)
	}
	return m.requestReader(open)
}

func (p *passageView) visible() bool {
	return p.browser != nil && p.browser.chat() == p
}

func (p *passageView) closeViewedSession(terminal *fleetclient.RawTerminalTarget) *branchDialog {
	if !p.visible() {
		return nil
	}
	if terminal == nil && p.live == nil {
		p.fail("no live session to close")
		return nil
	}
	ref, name := p.ref, p.name
	if terminal != nil {
		ref, name = terminal.Reference, terminal.Handle()
		if row := p.browser.rowForReference(ref); row != nil {
			name = row.Session.Name
		}
	}
	label := ref.Machine
	if index := p.browser.peerIndex(ref.Machine); index >= 0 {
		label = p.browser.peers[index].Label
	}
	return p.browser.openCloseTarget(ref, name, label, terminal, p)
}

func (m *model) closeReaders() {
	for _, p := range m.managedViews {
		p.closeHostTerminal()
		p.cancel()
	}
}

// hideReader takes the reader on screen off it. Its draft, place and way back
// stay; its queued send and drag belong to the screen.
func (m *model) hideReader() {
	m.cancelReaderOpen()
	m.rail.unlistedReaderTab = 0
	if p := m.chat(); p != nil {
		p.leaveStatusQuestion()
		if d := m.fold.branch; d != nil && d.reader == p {
			m.leaveClose()
		}
		p.lastEscape = time.Time{}
		p.sendAfterEdit, p.drag = nil, false
		m.tenant = nil
		if !m.standalone && !m.rail.state.Live {
			m.width = m.rail.state.Columns
		}
	}
}

func (m *model) resumeReader(p *passageView) tea.Cmd {
	if p.closedVisit() {
		m.refuse(listingChanged)
		return nil
	}
	if m.rail.client != nil && p.ref.ConversationID == "" && p.tabWriter != (api.PeerForeground{}) {
		if row := m.rowForReference(p.ref); row != nil && sessionBrowserRow(row).key != p.tabTarget() {
			m.refuse("the selected writer changed")
			return nil
		}
	}
	m.cancelReaderOpen()
	if m.chat() != p {
		m.hideReader()
	}
	m.tenant, m.listKeys = p, false
	if !m.standalone {
		m.width = compositor.RailColumns
		m.selectVisit(p.ref)
	}
	p.readPainted, p.appPainted, p.appRun = "", "", ""
	if p.parkedEpoch == "" && p.follow && p.latest.Revision != "" && (p.window.Revision != p.latest.Revision || p.window.Epoch != p.latest.Epoch) {
		p.showPage(p.latest, true)
	}
	if m.rail.client != nil {
		m.setTab(m.currentTab(), p.tabTarget())
	}
	width, height := m.readerSize()
	if index := m.peerIndex(p.ref.Machine); index >= 0 {
		p.observeInventoryCWD(m.peers[index])
	}
	_, resized := p.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return tea.Batch(p.read(passageLatest, "", nil), resized)
}

func (m *model) windowSize() (width, height int) {
	if m.rail.client == nil {
		return m.width, m.height
	}
	return m.rail.state.Columns, m.rail.state.Rows
}

func (m *model) readerSize() (width, height int) {
	_, _, width, height = m.stage()
	return width, height
}

// sizeReader gives the reader on screen the window's new size, or the row the
// tab bar took or gave back.
func (m *model) sizeReader() tea.Cmd {
	p := m.chat()
	width, height := m.readerSize()
	if p == nil || p.width == width && p.height == height {
		return nil
	}
	_, resized := p.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return resized
}

func translateMouse(message tea.MouseMsg, left, top int) tea.MouseMsg {
	switch event := message.(type) {
	case tea.MouseClickMsg:
		event.X, event.Y = event.X-left, event.Y-top
		return event
	case tea.MouseReleaseMsg:
		event.X, event.Y = event.X-left, event.Y-top
		return event
	case tea.MouseMotionMsg:
		event.X, event.Y = event.X-left, event.Y-top
		return event
	case tea.MouseWheelMsg:
		event.X, event.Y = event.X-left, event.Y-top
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
	route       string // opening a retained row requires a new, store-bound host reply
	operation   statusOperation
	created     bool // the creation receipt can arrive before the next inventory
	keepBack    bool // a provider switch replaces the writer within its existing history
	reader      *passageView
	number, tab int
	previous    tenant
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
	ready := open.route == "" && (m.standalone || p.window.Conversation != nil)
	var retired tea.Cmd
	if v := m.nativeVisit(); v != nil {
		if !opening {
			open.previous, open.stageKeys = v, m.rail.state.StageKeys
			if !v.presented {
				open.previous, open.stageKeys = v.previous, v.previousStageKeys
			}
		}
		// Retire the physical pane before putting a chat over its cells.
		// Only the new opening owns recovery during the handoff.
		if err := m.rail.client.Table(v.id); err != nil {
			m.failPaneReader(open, "could not detach from "+v.subject()+".")
			return nil
		}
		savedReturn, savedPrevious := v.returnTo, v.previous
		v.returnTo, v.previous = nil, nil
		retired = m.readRail(nil)
		v.returnTo, v.previous = savedReturn, savedPrevious
		if m.rail.err != nil || m.nativeVisit() != nil {
			m.failPaneReader(open, "could not detach from "+v.subject()+".")
			return retired
		}
	}
	if ready {
		return tea.Batch(retired, m.showReader(open))
	}
	m.rail.waitingReader = open
	if open.route != "" {
		request := pageRequest(p.ref, "conversation", nil, "")
		request.Latest = true
		p.latestReading = true
		return tea.Batch(retired, p.readPage(passageLatest, request))
	}
	return tea.Batch(retired, p.read(passageLatest, "", nil))
}

func (m *model) showReader(open *readerOpen) tea.Cmd {
	if open.reader.closedVisit() {
		m.failPaneReader(open, listingChanged)
		return nil
	}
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
	if source := m.chat(); source != nil && source != p && !open.keepBack {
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
	return tea.Batch(m.resumeReader(next), next.readBindings())
}

// The current worker owns its workspace; inventory supplies the directory
// before it is available or when this reader has no current worker.
func (p *passageView) observeInventoryCWD(peer fleetclient.Peer) {
	if !peer.OK || p.ref.Machine != peer.Machine {
		return
	}
	for _, row := range peer.Sessions {
		if row.Ref.Reference == p.ref {
			if row.CWD != p.inventoryCWD {
				p.inventoryCWD = row.CWD
				if !p.workCurrent || p.latest.WorkspaceCWD == "" {
					p.cwd = row.CWD
				}
			}
			return
		}
	}
}

func (m *model) updateReader(message tea.Msg) (tea.Cmd, bool) {
	p := m.chat()
	switch event := message.(type) {
	case exactCloseMsg:
		if event.dialog.reader != nil {
			return m.onExactClose(event), true
		}
	}
	if d := m.fold.branch; d != nil && d.reader != nil && d.reader == p {
		switch message.(type) {
		case tea.KeyPressMsg:
			if !m.busy {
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
				return m.restoreTenant(open.previous, open.stageKeys), true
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
	var owner *passageView
	switch event := message.(type) {
	case passageTerminalEvent:
		return event.view.receiveTerminal(event), true
	case passageBack:
		if p == event.from && p.previous == event.history && event.history != nil {
			h := p.previous
			next, position := h.reader, h.position
			next.previous, next.reveal, next.jumpBack = h.previous, h.reveal, h.citation
			next.row, next.copy = max(0, min(len(next.shelf)-1, h.row)), h.copy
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
			var next *passageView
			if event.live != nil {
				result := fleetclient.ObservedLifecycleLaunch(*event.live, event.name, event.cwd, "")
				next = m.readerForSession(&fleetclient.Row{Session: result.Session})
				next.profile = event.profile
			} else if row := m.rowForReference(event.ref); row != nil && row.Session.Ref.Reference == event.ref && managedSession(row.Session) && row.Session.Agent.Profile == event.profile {
				next = m.readerForSession(row)
			} else {
				next = m.reader(event.ref, event.name, event.cwd, event.profile)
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
		if p == event.from {
			return m.followCitation(event), true
		}
		// The source can be resumed and searched again.
		if event.from.searching && event.generation == event.from.seekGeneration {
			event.from.searching = false
			event.from.seekCancel()
			event.from.seekCancel = nil
		}
	case passageLeave:
		if p == event.from {
			p.book.folds = nil
			p.book.bodies = nil
			p.follow = true
			p.showPage(p.latest, true)
			p.copy = ""
			p.reveal = nil
			p.focus = passageEditor
			m.tenant = nil
			if !m.standalone && !m.rail.state.Live {
				m.width = m.rail.state.Columns
			}
			m.selectVisit(p.ref)
			return m.refresh(false), true
		}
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
		open := m.rail.waitingReader
		scoped := open != nil && open.reader == event.view && open.route != ""
		if event.kind == passageLatest && (scoped || event.view.window.Conversation == nil && !m.standalone) && event.view != p {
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
			case scoped && (open.route != m.client.CurrentRoute(event.view.ref.Machine) || row == nil || !m.rowVisitAllowed(*row)):
				failure = listingChanged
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
				return m.restoreTenant(open.previous, open.stageKeys), true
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
	case ledgerOutputRead:
		owner = event.view
	case ledgerRawRead:
		owner = event.view
	case passageDetailRead:
		owner = event.view
	case passageAppClosed:
		owner = event.view
	case passageFigureRead:
		if event.view != p {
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
	case passageComposerRead:
		owner = event.view
	case passageTick:
		if event.view == p {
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
	case tea.WindowSizeMsg:
		// The browser reads the window from the compositor and sizes the reader
		// under the tab bar (sizeReader).
		if !m.standalone {
			return nil, false
		}
		m.width, m.height = event.Width, event.Height
		return m.sizeReader(), true
	case tea.BlurMsg, tea.FocusMsg:
		if m.standalone && m.recapFocus != nil {
			m.recapFocus.event++
			_, m.recapFocus.focused = message.(tea.FocusMsg)
		}
		if p == nil {
			return nil, false
		}
		owner = p
	case tea.MouseMsg:
		if p == nil {
			return nil, false
		}
		if p.diff == nil {
			if m.chatMouse == nil {
				return nil, false
			}
			message, m.chatMouse = m.chatMouse, nil
			if click, ok := message.(tea.MouseClickMsg); ok && click.Button == tea.MouseLeft {
				m.listKeys = false
			}
		}
		if !m.rail.moving {
			owner = p
		}
	case tea.KeyPressMsg, tea.PasteMsg:
		if p == nil || m.keysOwner() != keysTenant || !m.standalone && m.optionKey(message) {
			return nil, false
		}
		if !p.fitsStage() && p.diff == nil {
			key, ok := message.(tea.KeyPressMsg)
			if !ok || key.String() != "ctrl+]" {
				return nil, true
			}
		}
		if !m.rail.moving {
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
