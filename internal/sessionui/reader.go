package sessionui

import (
	"time"

	tea "charm.land/bubbletea/v2"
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
		p.readLocal(m.readerTTY != nil && m.readerTTY.savedOnly)
		p.browser, p.ground, p.triage = m, &m.ground, &m.triage
		p.cwd, p.inventoryCWD = cwd, cwd
		m.managedViews[ref] = p
		if m.readerTTY == nil {
			p.leave = func() tea.Msg { return passageLeave{p} }
		}
	}
	p.name, p.profile = name, profile
	return p
}

func (p *passageView) visible() bool {
	return p.browser != nil && p.browser.managed == p && !p.browser.terminalLent
}

func (m *model) closeReaders() {
	for _, p := range m.managedViews {
		p.closeHostTerminal()
		p.cancel()
	}
}

func (m *model) resumeReader(p *passageView) tea.Cmd {
	if m.managed != p {
		p.requestSeen = nil
		p.historyHint = nil
	}
	if old := m.managed; old != nil && old != p {
		old.lastEscape = time.Time{}
		old.sendAfterEdit = nil
		old.drag = false
		old.retireCheckout()
	}
	m.managed = p
	p.readPainted, p.appPainted, p.appRun = "", "", ""
	if p.follow && p.latest.Revision != "" && (p.window.Revision != p.latest.Revision || p.window.Epoch != p.latest.Epoch) {
		p.showPage(p.latest, true)
	}
	width, height := m.width, m.height
	if m.rail.client != nil {
		width, height = m.rail.state.Columns, m.rail.state.Rows
	}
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

func managedSession(s fleetclient.Session) bool {
	return s.Agent != nil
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
		next.latest.Conversation = result.page.Conversation
	}
	p.sendAfterEdit = nil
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
	if k, ok := message.(tea.KeyPressMsg); ok {
		if from := m.detachFrom; from != nil {
			m.detachFrom = nil
			if from != p || m.terminalLent || m.rail.moving {
				from.detachPending = false
				return nil, true
			}
		}
		if p != nil && !m.terminalLent && !m.rail.moving && k.String() == "ctrl+b" && (p.terminalDrawer == nil || p.terminalDrawer.mode != "live") {
			m.detachFrom = p
		}
	} else {
		switch message.(type) {
		case tea.MouseMsg, tea.PasteMsg, tea.BlurMsg, tea.FocusMsg:
			if from := m.detachFrom; from != nil {
				from.detachPending, from.notice = false, ""
				m.detachFrom = nil
			}
		}
	}

	var owner *passageView
	switch event := message.(type) {
	case passageTerminalEvent:
		return event.view.receiveTerminal(event), true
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
						source.workNotice = source.notice
						return nil, true
					}
				}
				source.workNotice = reviewError(event.err)
				return nil, true
			}
			if !source.visible() {
				source.workNotice = "conversation ready · open result to visit"
				return nil, true
			}
			source.work, source.workNotice = nil, ""
		}
		if source.visible() {
			next := m.reader(event.ref, event.name, event.cwd, event.profile)
			if next.latest.Conversation == nil {
				next.latest.Conversation = event.conversation
			}
			if next != source {
				next.previous, next.jumpBack = source.history(), false
			}
			source.sendAfterEdit = nil
			return m.resumeReader(next), true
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
			event.from.notice = ""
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
		if m.readerTTY != nil {
			m.width, m.height = event.Width, event.Height
		}
		if p == nil {
			return nil, false
		}
		if m.rail.client != nil {
			return nil, false // readRail owns the outer dimensions.
		}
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
	case tea.MouseMsg, tea.KeyPressMsg, tea.PasteMsg, passageClipboardError:
		if p == nil {
			return nil, false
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
