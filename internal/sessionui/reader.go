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
	if p := m.managed; p != nil {
		p.sendAfterEdit, p.drag = nil, false
		p.retireCheckout()
		m.managed = nil
	}
}

func (m *model) resumeReader(p *passageView) tea.Cmd {
	if m.managed != p {
		m.hideReader()
	}
	m.managed = p
	m.remember(p.ref.SessionRef())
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

func (m *model) openManaged(row *fleetclient.Row) tea.Cmd {
	s := row.Session
	p := m.reader(s.Ref.Reference, s.Name, s.CWD, s.Agent.Profile)
	p.gitTargetMissing = false
	if source := m.managed; source != nil && source != p {
		p.previous, p.jumpBack = source.history(), false
	}
	command := m.resumeReader(p)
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
			next.previous, next.jumpBack = p.history(), false
			return m.resumeReader(next), true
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
