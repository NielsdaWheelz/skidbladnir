package sessionui

import (
	"errors"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type paneStageNavigation struct {
	origin compositor.NavEvent
	stroke *compositor.NavEvent
	prefix bool
}

func (m *model) paneModal() bool {
	if m.status.inspection != nil || m.side.popup || m.fold.kind != foldNone {
		return true
	}
	if p := m.managed; p != nil {
		return p.paneModal()
	}
	return m.sessionSearch.typing
}

func (p *passageView) paneModal() bool {
	return p.terminalDrawer != nil && p.terminalDrawer.mode != "live" || p.diff != nil || p.commandsMenu != nil || p.modelOpen() || p.linkedFile != nil ||
		p.attachmentPreview != nil || p.outputActions != nil || p.promptEdit != nil ||
		p.lifecycle != nil || p.stashPicker != nil || p.detail != nil || p.local.Switch != nil ||
		len(p.switchChoices) > 0 || p.threadPicker != nil || p.inputHistory != nil ||
		p.workspacePicker != nil || p.transcript != nil && p.transcript.mode != "" ||
		p.attachmentPicker != nil || p.answer != nil || p.work != nil || p.child != nil ||
		p.familyShelf.tree != nil || p.waiting != nil
}

func (m *model) beginPaneNavigation(binding navBinding) bool {
	if m.nav != nil || m.paneModal() || m.rail.moving || m.navOpening != nil || !m.navFrame.canBegin(binding) {
		return false
	}
	s := (paneSelection{origin: binding}).enter(navWork, m.navFrame)
	m.nav = &s
	return true
}

func (m *model) waitForPaneInput() tea.Cmd {
	if m.rail.client == nil {
		return nil
	}
	events := m.rail.client.NavigationEvents()
	ctx := m.ctx
	return func() tea.Msg {
		select {
		case event, open := <-events:
			if open {
				return event
			}
		case <-ctx.Done():
		}
		return nil
	}
}

func (m *model) updatePaneInput(message tea.Msg) (tea.Cmd, bool) {
	if released, ok := message.(readerTerminalReleased); ok {
		if tty := m.readerTTY; tty != nil && tty.loan != nil && tty.loan == released.loan {
			return m.lendReaderTerminal(released.loan.target, released.loan, released.err), true
		}
		return nil, true
	}
	if tty := m.readerTTY; tty != nil && tty.loan != nil {
		switch message.(type) {
		case tea.KeyPressMsg, tea.PasteMsg:
			tty.loan.ignored = true
			return nil, true
		case tea.KeyReleaseMsg, tea.MouseMsg:
			return nil, true
		case tea.BlurMsg:
			tty.loan.revoked = true
		}
	}
	if o := m.navOpening; o != nil {
		if d, ok := o.destination.(paneManagedOpening); ok {
			var refusal string
			switch {
			case !m.paneTabCurrent(o):
				refusal = "the selected tab changed"
			case m.managed == d.request.reader && o.readerChanged(m.managed),
				o.readerGrant != nil && !m.samePaneReader(*o.readerGrant):
				refusal = "the selected writer changed"
			case m.navOutput != nil && m.navOutput.failed.Load() == o.sequence:
				refusal = "could not present " + d.name()
			}
			if refusal != "" {
				m.failPaneReader(d.request, refusal)
				if m.readerTTY != nil && m.managed == nil {
					return tea.Quit, true
				}
				switch message.(type) {
				case tea.KeyPressMsg, tea.KeyReleaseMsg, tea.PasteMsg, tea.MouseMsg:
					return nil, true
				}
			}
		}
	}
	if _, blurred := message.(tea.BlurMsg); blurred {
		if o := m.navOpening; o != nil {
			if _, managed := o.destination.(paneManagedOpening); managed {
				m.revokePaneOpening()
			}
		}
		if m.navRoute != nil {
			m.navRoute.prefix = false
		}
	}
	if m.readerTTY != nil && m.managed == nil {
		return tea.Quit, true
	}
	switch input := message.(type) {
	case compositor.NavEvent:
		return tea.Batch(m.waitForPaneInput(), m.receivePaneInput(input)), true
	case tea.PasteMsg:
		if m.navOpening != nil {
			if !m.admitPaneOpening() {
				if input.Content != "" {
					m.navOpening.ignored = true
				}
				return nil, true
			}
		}
		return nil, m.nav != nil && !m.paneModal()
	case tea.KeyReleaseMsg:
		return nil, m.navOpening != nil || m.nav != nil && !m.paneModal()
	case tea.KeyPressMsg:
		if m.navOpening != nil && !m.admitPaneOpening() {
			m.navOpening.ignored = true
			return nil, true
		}
		if m.paneModal() || m.terminalLent {
			return nil, false
		}
		if m.nav == nil {
			return nil, m.managed != nil && m.managed.detachKey == nil && input.String() == "ctrl+]" &&
				m.beginPaneNavigation(m.currentPaneBinding())
		}
		if m.navRoute != nil {
			updated := m.readRail(nil)
			if m.rail.state.StageKeys || m.nav == nil {
				return updated, true
			}
			m.navRoute.prefix = false
			return tea.Batch(updated, m.movePaneSelection(m.nav.gesture(input.String()))), true
		}
		return m.movePaneSelection(m.nav.gesture(input.String())), true
	case tea.MouseClickMsg:
		if m.navOpening != nil && !m.admitPaneOpening() {
			return nil, true
		}
		if input.Button != tea.MouseLeft || m.nav == nil || m.paneModal() {
			return nil, false
		}
		if m.navRoute != nil {
			m.navRoute.prefix = false
		}
		if p := m.managed; p != nil && (!m.readerBar() || input.Y > 0) && !p.onShelf(input.X) {
			_ = m.resumePane(m.nav.origin)
		}
	case tea.MouseReleaseMsg, tea.MouseWheelMsg:
		return nil, m.navOpening != nil && !m.admitPaneOpening()
	}
	return nil, false
}

func (m *model) receivePaneInput(event compositor.NavEvent) tea.Cmd {
	switch event.Key {
	case compositor.NavReady:
		if m.rail.moving {
			m.readyPaneNative(event)
			return nil
		}
		command := m.readRail(nil)
		m.readyPaneNative(event)
		return command
	case compositor.NavRetired:
		return m.retirePaneSource(event)
	case compositor.NavLost:
		if o := m.navOpening; o != nil && o.source.SameWire(event) && o.start != nil {
			return m.retirePaneSource(o.source)
		}
		if route := m.navRoute; route != nil && route.origin.SameWire(event) {
			m.nav, m.navRoute = nil, nil
		}
		if v := m.rail.visit; v != nil && v.id == event.Anchor.Visit && !m.rail.moving {
			return m.readRail(nil)
		}
		return nil
	case compositor.NavIgnored:
		v := m.rail.visit
		initial := v != nil && v.id == event.Anchor.Visit && event.Anchor.Lifetime == 0
		if o := m.navOpening; o != nil && (o.source.SameWire(event) && o.source.Anchor == event.Anchor || initial) {
			o.ignored = true
		} else if initial {
			m.fail("early input ignored")
		}
		return nil
	case compositor.NavClose:
		v := m.rail.visit
		if v != nil && v.id == event.Anchor.Visit && v.presented && m.rail.state.StageKeys && !m.rail.moving && !m.paneModal() && m.nav == nil {
			raw := &fleetclient.RawTerminalTarget{Reference: v.ref, Generation: v.generation, Live: v.live}
			if d := m.openCloseTarget(v.ref, v.name, v.host, api.PeerForeground{}, raw, nil); d != nil {
				d.native = v
				d.onCancel = func() tea.Cmd { return m.resumeCloseVisit(d) }
				m.blurred = false
				return m.moveKeys(func() movementResult {
					return movementResult{err: errors.Join(m.rail.client.Keys(v.id, false), event.Reply(compositor.NavResume))}
				})
			}
		}
		m.replyPane(event, compositor.NavResume)
		return nil
	case compositor.NavBegin:
		v := m.rail.visit
		switch {
		case v == nil || v.id != event.Anchor.Visit:
			m.replyPane(event, compositor.NavYield)
		case m.beginPaneNavigation(navNative{v}):
			m.navRoute = &paneStageNavigation{origin: event, prefix: true}
			m.replyPane(event, compositor.NavStay)
		default:
			m.replyPane(event, compositor.NavPrefix)
		}
		return nil
	}
	route := m.navRoute
	if m.nav == nil || route == nil || !route.origin.SameWire(event) || event.Anchor != route.origin.Anchor {
		_ = event.End(compositor.NavYield)
		return nil
	}
	route.stroke = &event
	defer func() {
		route.stroke = nil
		if m.navRoute == route {
			m.replyPane(event, compositor.NavStay)
		}
	}()
	first := route.prefix
	route.prefix = false
	switch event.Key {
	case compositor.NavPrefixKey:
		if first {
			m.endPaneRoute(compositor.NavLiteral)
		}
		return nil
	case compositor.NavDetachKey:
		if first {
			m.endPaneRoute(compositor.NavDetach)
		}
		return nil
	case compositor.NavBlur:
		m.revokePaneOpening()
		return nil
	case compositor.NavWorkClick:
		return m.movePaneSelection(paneWorkClick)
	}
	if m.paneModal() {
		return nil
	}
	return m.movePaneSelection(m.nav.gesture(paneStageKey(event.Key)))
}

func paneStageKey(key compositor.NavKey) string {
	switch key {
	case compositor.NavTab:
		return "tab"
	case compositor.NavBackTab:
		return "shift+tab"
	case compositor.NavUp:
		return "up"
	case compositor.NavDown:
		return "down"
	case compositor.NavLeft:
		return "left"
	case compositor.NavRight:
		return "right"
	case compositor.NavEnter:
		return "enter"
	case compositor.NavEscape:
		return "esc"
	default:
		return ""
	}
}

func (m *model) replyPane(event compositor.NavEvent, verdict compositor.NavVerdict) {
	if err := event.Reply(verdict); err != nil {
		m.fail("session input ended · " + err.Error())
	}
}

func (m *model) endPaneRoute(verdict compositor.NavVerdict) {
	route := m.navRoute
	m.nav, m.navRoute = nil, nil
	if route == nil {
		return
	}
	if route.stroke != nil {
		m.replyPane(*route.stroke, verdict)
	} else if err := route.origin.End(verdict); err != nil {
		m.fail("session input ended · " + err.Error())
	}
}

// Finish the chrome gesture before returning physical keys to the mounted
// decoder. The next logical stroke can then keep its native read tail.
func (m *model) restorePaneStage() tea.Cmd {
	v, state := m.rail.visit, m.rail.state
	if v == nil || !state.Live || state.StageKeys || !state.Focused || m.rail.moving ||
		m.touch.pressed.kind != 0 || m.paneModal() {
		return nil
	}
	if err := m.rail.client.FocusStage(v.id); err != nil {
		m.endPaneRoute(compositor.NavYield)
		m.fail("could not restore session keys")
	}
	return m.readRail(nil)
}

func (m *model) losePaneVisit(visit *visit) {
	if m.nav != nil && m.nav.origin == (navNative{visit}) {
		m.endPaneRoute(compositor.NavYield)
	}
}

func (m *model) movePaneSelection(gesture paneGesture) tea.Cmd {
	var observed tea.Cmd
	if gesture == paneSelect && m.nav.region != navWork && m.rail.client != nil {
		old := m.rail.state
		observed = m.readRail(nil)
		now := m.rail.state
		if m.nav == nil || m.rail.err != nil || now.Columns != old.Columns || now.Rows != old.Rows ||
			now.Stage != old.Stage || now.Live != old.Live || now.Visit != old.Visit || !now.Focused {
			return observed
		}
	}
	s, effect := m.nav.step(gesture, m.navFrame)
	*m.nav = s
	switch e := effect.(type) {
	case paneResume:
		return tea.Batch(observed, m.resumePane(e.binding))
	case paneInvoke:
		command := m.invokePane(s.region, e.item.target)
		// Browser forms need the rail's keys. The checkout popup takes its own
		// keys from tmux and never routes them through either pane.
		if m.navRoute != nil && m.fold.kind != foldNone && m.rail.state.StageKeys {
			v := m.rail.visit
			command = tea.Batch(command, m.moveKeys(func() movementResult {
				return movementResult{err: m.rail.client.Keys(v.id, false)}
			}))
		}
		return tea.Batch(observed, command)
	}
	return observed
}

func (m *model) resumePane(binding navBinding) tea.Cmd {
	switch expected := binding.(type) {
	case navNative:
		if m.currentPaneBinding() == expected {
			m.endPaneRoute(compositor.NavResume)
			if !m.rail.state.StageKeys {
				return m.moveKeys(func() movementResult {
					return movementResult{err: m.rail.client.FocusStage(expected.visit.id)}
				})
			}
			return nil
		}
	case navManaged:
		if m.samePaneReader(expected) {
			expected.reader.focus = expected.focus
			m.nav = nil
			return nil
		}
		if expected.shell == nil && m.managed == expected.reader {
			m.hideReader()
		}
	}
	m.endPaneRoute(compositor.NavYield)
	m.fail("the pane that yielded has ended")
	if m.readerTTY != nil && m.managed == nil {
		return tea.Quit
	}
	return nil
}

func (m *model) clickPane(region navRegion, target pointerTarget) (tea.Cmd, bool) {
	if m.nav == nil || m.paneModal() {
		return nil, false
	}
	pinned := navPointer{target: target}
	if target.kind == pointerTab {
		pinned.revision = m.rail.tabRevision[target.tab-1]
	}
	return m.invokePane(region, pinned), true
}

func (m *model) invokePane(region navRegion, target navTarget) tea.Cmd {
	m.navActivation = target
	defer func() { m.navActivation = nil }()
	switch t := target.(type) {
	case navPointer:
		if t.target.kind == pointerTab && !m.exactPaneTab(t) {
			m.fail(listingChanged)
			return nil
		}
		if region == navSidebar {
			return m.sideClick(t.target)
		}
		return m.click(t.target)
	case navShelf:
		p := m.managed
		if p != nil && t.reader == p {
			return p.activateFamily(t.target)
		}
		m.fail(listingChanged)
	case navCitation:
		if t.reader == m.managed {
			for _, citation := range t.reader.shelf {
				if citation.ID == t.id {
					return t.reader.jump(citation)
				}
			}
		}
		m.fail(listingChanged)
	}
	return nil
}
