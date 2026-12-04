package sessionui

import (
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
		p.browser, p.ground = m, &m.ground
		m.managedViews[ref] = p
		if m.readerTTY == nil {
			p.leave = func() tea.Msg { return passageLeave{p} }
		}
	}
	p.name, p.cwd, p.profile = name, cwd, profile
	return p
}

func (m *model) closeReaders() {
	for _, p := range m.managedViews {
		p.cancel()
	}
}

// hideReader takes the reader on screen off it. Its draft, place and way back
// stay; its queued send, drag and checkout lane belong to the screen.
func (m *model) hideReader() {
	m.cancelReaderOpen()
	m.rail.unlistedReaderTab = 0
	if p := m.managed; p != nil {
		p.sendAfterEdit, p.drag = nil, false
		p.retireCheckout()
		m.managed = nil
	}
}

func (m *model) resumeReader(p *passageView) tea.Cmd {
	m.cancelReaderOpen()
	if m.managed != p {
		m.hideReader()
	}
	m.managed = p
	if m.rail.client != nil {
		m.setTab(m.currentTab(), p.ref.SessionRef())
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

func managedSession(s fleetclient.Session) bool {
	return s.Agent != nil && s.Agent.Interface == api.InterfaceManaged
}

// A cold reader has no usable page yet. Keep its destination uncommitted
// until the first normal review read succeeds.
type readerOpen struct {
	created     bool // the creation receipt can arrive before the next inventory
	reader      *passageView
	number, tab int
	previous    *visit
	stageKeys   bool
	notice      string
}

func (m *model) cancelReaderOpen() {
	if open := m.rail.waitingReader; open != nil {
		m.rail.waitingReader = nil
		if m.managed != nil && m.managed.notice == open.notice {
			m.managed.notice = ""
		} else if m.notice == open.notice {
			m.inform("")
		}
	}
}

func (m *model) requestReader(request readerOpen) tea.Cmd {
	m.cancelReaderOpen()
	open, p := &request, request.reader
	if m.readerTTY != nil || p.window.Conversation != nil {
		return m.showReader(open)
	}
	var retired tea.Cmd
	if v := m.rail.visit; v != nil {
		open.previous, open.stageKeys = v, m.rail.state.StageKeys
		if !v.presented {
			open.previous, open.stageKeys = v.previous, v.previousStageKeys
		}
		// Only the list can accept input while the new reader is loading.
		// Save the source for recovery, including its original Back target.
		if err := m.rail.client.Table(v.id); err != nil {
			m.refuse("could not detach from " + v.subject() + ".")
			return nil
		}
		savedReturn := v.returnTo
		v.returnTo = nil
		retired = m.readRail(nil)
		v.returnTo = savedReturn
	}
	open.notice = "opening " + p.name + "…"
	if m.managed != nil {
		m.managed.notice = open.notice
	} else {
		m.inform(open.notice)
	}
	m.rail.waitingReader = open
	return tea.Batch(retired, p.read(passageLatest, "", nil))
}

func (m *model) showReader(open *readerOpen) tea.Cmd {
	p := open.reader
	if row := m.rowForReference(p.ref); row != nil {
		m.prepareOpen(row, open.number)
	}
	if open.number != 0 {
		m.hideReader()
	}
	p.gitTargetMissing = false
	if source := m.managed; source != nil && source != p {
		p.previous, p.jumpBack = source.history(), false
	}
	if m.rail.client != nil {
		m.setTab(open.tab, p.ref.SessionRef())
	}
	command := m.resumeReader(p)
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
	if result.err != nil {
		p.notice = reviewError(result.err)
		return nil
	}
	next := m.reader(result.ref, result.session.Name, result.session.CWD, result.session.Agent.Profile)
	history := p.history()
	window, book := next.window, next.book
	next.showPage(result.page, false)
	if !next.highlight(result.citation.Parts) {
		next.window, next.book = window, book
		p.notice = "original position unavailable"
		return nil
	}
	next.previous = history
	if next.latest.Conversation == nil {
		next.latest = result.page
	}
	next.follow, next.focus, next.jumpBack, next.reveal = false, passageConversation, true, nil
	p.notice = ""
	return tea.Batch(m.resumeReader(next), next.readBindings())
}

func (m *model) visitReaderFamily(event passageFamilyVisit) tea.Cmd {
	p := event.from
	if !p.admitsFamilyVisit(event) {
		p.notice = listingChanged
		return nil
	}
	row, reason := m.sessionLinkRow(event.target)
	if reason == "" {
		if m.readerTTY == nil {
			reason = m.attachGuard(*row)
		} else if !managedSession(row.Session) && !terminal.ValidSize(p.width, p.height) {
			reason = attachSize + "; nothing was sent."
		}
	}
	if reason != "" {
		p.notice = reason
		return nil
	}
	if m.readerTTY == nil {
		m.selectLinkedRow(row)
	}
	p.familyShelf.tree = nil
	return m.enter(event.target.ref)
}

func (m *model) updateReader(message tea.Msg) (tea.Cmd, bool) {
	p := m.managed
	if open := m.rail.waitingReader; open != nil {
		switch input := message.(type) {
		case tea.KeyPressMsg:
			if open.stageKeys && !m.optionKey(input) {
				// The old terminal had focus. Type-ahead must never become a
				// list command while the destination is still opening.
				if input.String() == "esc" {
					m.cancelReaderOpen()
					return m.restoreVisit(open.previous, true), true
				}
				return nil, true
			}
			m.cancelReaderOpen()
		case tea.PasteMsg:
			if open.stageKeys {
				return nil, true
			}
			m.cancelReaderOpen()
		case tea.MouseClickMsg:
			m.cancelReaderOpen()
		}
	}
	var owner *passageView
	switch event := message.(type) {
	case passageFamilyVisit:
		if p == event.from && !m.terminalLent && !m.rail.moving {
			return m.visitReaderFamily(event), true
		}
	case passageBack:
		if p == event.from && p.previous == event.history && event.history != nil && !m.terminalLent {
			h := p.previous
			next, position := h.reader, h.position
			next.previous, next.reveal, next.jumpBack = h.previous, h.reveal, h.citation
			next.row, next.familyShelf.selected, next.copy = max(0, min(len(next.shelf)-1, h.row)), h.link, h.copy
			next.book, next.window, next.focus, next.follow = position.book, position.window, position.focus, position.follow
			return m.resumeReader(next), true
		}
	case passageOpened:
		if p == event.from && !m.terminalLent {
			next := m.reader(event.ref, event.name, event.cwd, event.profile)
			return m.requestReader(readerOpen{reader: next, tab: m.currentTab(), created: true}), true
		}
	case passageSourceResolved:
		if p == event.from && !m.terminalLent {
			return m.followCitation(event), true
		}
		// The source can be resumed and searched again.
		if event.from.searching && event.generation == event.from.seekGeneration {
			event.from.searching = false
			event.from.seekCancel()
			event.from.seekCancel = nil
			event.from.notice = ""
		}
	case passageLeave:
		if p == event.from && !m.terminalLent {
			p.retireCheckout()
			m.managed = nil
			m.selectVisit(p.ref)
			return m.refresh(false), true
		}
	case readerTerminalEnded:
		return m.restoreReaderTerminal(event), true
	case passageRead:
		if event.kind == passageLatest && event.view.window.Conversation == nil && event.view != p && m.readerTTY == nil {
			open := m.rail.waitingReader
			if open == nil || open.reader != event.view {
				// The user left before this reader first opened.
				event.view.latestReading = false
				return nil, true
			}
			m.cancelReaderOpen()
			row := m.rowForReference(event.view.ref)
			var failure string
			switch {
			case event.err != nil:
				failure = reviewError(event.err)
			case row == nil && !open.created || row != nil && row.Session.Ref.Reference != event.view.ref:
				failure = listingChanged
			case event.page.Conversation == nil:
				failure = "no conversation page was returned"
			}
			if failure != "" {
				event.view.latestReading = false
				m.refuse("could not open " + event.view.name + " · " + failure)
				return m.restoreVisit(open.previous, open.stageKeys), true
			}
			// latestReading remains set during showReader: it reuses this read.
			show := m.showReader(open)
			_, accept := event.view.Update(event)
			return tea.Batch(show, accept), true
		}
		owner = event.view
	case passageTick:
		if event.view == p && !m.terminalLent {
			owner = p
		}
	case passageFlush:
		owner = event.view
	case passageEditResponse:
		owner = event.view
	case passageSendResponse:
		owner = event.view
	case passageChildResponse:
		owner = event.view
	case passageBindings:
		owner = event.view
	case passageControlAnswer:
		owner = event.view
	case passageCheckout:
		owner = event.view
	case tea.WindowSizeMsg:
		// The browser reads the window from the compositor and sizes the reader
		// under the tab bar (sizeReader).
		if m.readerTTY == nil {
			return nil, false
		}
		m.width, m.height = event.Width, event.Height
		if !m.terminalLent {
			owner = p
		}
	case tea.MouseMsg, tea.KeyPressMsg, tea.PasteMsg, tea.BlurMsg, tea.FocusMsg,
		passageClipboardError, checkoutMore:
		// The table's option keys reach the browser from a reader as from inside
		// a session. A reader run alone has no table.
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
