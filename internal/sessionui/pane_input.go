package sessionui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
)

type paneStageNavigation struct {
	origin compositor.NavEvent
	stroke *compositor.NavEvent
}

// The stage and rail own separate tty readers. Both must have yielded before
// the rail can grant consent for a question about the stage.
type paneClosePark struct {
	event  compositor.NavEvent
	dialog *branchDialog
	ack    compositor.NavKey
}

func (m *model) paneModal() bool {
	if m.bar != nil || m.status.inspection != nil || m.side.popup != popupNone || m.fold.kind != foldNone {
		return true
	}
	if p := m.chat(); p != nil {
		return p.paneModal()
	}
	return m.sessionSearch.typing
}

func (p *passageView) paneModal() bool {
	return p.child != nil || p.readerModal()
}

func (p *passageView) readerModal() bool {
	return p.terminalDrawer != nil && p.terminalDrawer.mode != "live" || p.diff != nil || p.commandsMenu != nil || p.modelOpen() || p.linkedFile != nil ||
		p.attachmentPreview != nil || p.outputActions != nil || p.promptEdit != nil ||
		p.lifecycle != nil || p.stashPicker != nil || p.detail != nil || p.local.Switch != nil ||
		len(p.switchChoices) > 0 || p.threadPicker != nil || p.inputHistory != nil ||
		p.workspacePicker != nil || p.transcript != nil && p.transcript.mode != "" ||
		p.attachmentPicker != nil || p.answer != nil || p.work != nil ||
		p.waiting != nil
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
	if m.parkClose != nil {
		switch message.(type) {
		case tea.KeyPressMsg, tea.KeyReleaseMsg, tea.PasteMsg, tea.MouseMsg:
			return nil, true
		}
	}
	if o := m.navOpening; o != nil {
		if d, ok := o.destination.(paneManagedOpening); ok {
			var refusal string
			switch {
			case !m.paneTabCurrent(o):
				refusal = "the selected tab changed"
			case m.chat() == d.request.reader && o.readerChanged(m.chat()),
				o.readerGrant != nil && !m.samePaneReader(*o.readerGrant):
				refusal = "the selected writer changed"
			case m.navOutput != nil && m.navOutput.failed.Load() == o.sequence:
				refusal = "could not present " + d.name()
			}
			if refusal != "" {
				m.failPaneReader(d.request, refusal)
				if m.standalone && m.chat() == nil {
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
	}
	if m.standalone && m.chat() == nil && m.launchVisit == nil {
		return tea.Quit, true
	}
	switch message.(type) {
	case tea.PasteMsg:
		if origin, ok := m.shortcutOrigin.(navManaged); ok {
			m.shortcutOrigin = nil
			if !m.samePaneReader(origin) || m.listKeys || m.fold.kind != foldNone || m.rail.moving || m.navOpening != nil {
				return nil, true
			}
			m.nav = nil
			return nil, false
		}
		m.shortcutOrigin = nil
	case tea.MouseMsg, tea.BlurMsg, tea.FocusMsg:
		m.shortcutOrigin = nil
	}
	switch input := message.(type) {
	case movementResult:
		if v := m.launchVisit; v != nil && v.park != nil {
			cmd := m.finishMovement(input)
			if input.err != nil {
				return tea.Batch(cmd, m.leaveVisitLaunch("could not park terminal", false)), true
			}
			return tea.Batch(cmd, m.settleNativeLaunch(v)), true
		}
		if park := m.parkClose; park != nil {
			cmd := m.finishMovement(input)
			if input.err != nil {
				m.parkClose = nil
				var restore tea.Cmd
				if m.fold.branch == park.dialog {
					restore = m.cancelBranch()
				}
				m.fail("could not park terminal · " + input.err.Error())
				return tea.Batch(cmd, restore), true
			}
			return tea.Batch(cmd, m.settlePark()), true
		}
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
		if origin, ok := m.shortcutOrigin.(navManaged); ok {
			m.shortcutOrigin = nil
			if !m.samePaneReader(origin) || m.listKeys || m.rail.moving || m.fold.kind != foldNone || m.side.popup != popupNone || m.status.inspection != nil || input.IsRepeat {
				return nil, true
			}
			if m.nav == nil || m.nav.gesture(input.String()) == paneIdle {
				return m.readerSuffix(origin, input.String()), true
			}
		}
		if m.navOpening != nil || m.rail.moving {
			return nil, false
		}
		if m.nav == nil && m.launchVisit == nil && m.chat() != nil && m.keysOwner() == keysTenant && m.fold.kind == foldNone && m.side.popup == popupNone && m.status.inspection == nil && input.String() == "ctrl+]" {
			if !input.IsRepeat {
				m.shortcutOrigin = m.currentPaneBinding()
				m.beginPaneNavigation(m.shortcutOrigin)
			}
			return nil, true
		}
		if m.nav == nil || m.paneModal() {
			return nil, false
		}
		if m.navRoute != nil {
			updated := m.readRail(nil)
			if m.height < minimumHeight || m.rail.state.StageKeys || m.nav == nil {
				return updated, true
			}
			m.shortcutOrigin = nil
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
		if m.chat() != nil && m.inStage(input.X, input.Y) {
			_ = m.resumePane(m.nav.origin)
		}
	case tea.MouseReleaseMsg, tea.MouseWheelMsg:
		return nil, m.navOpening != nil && !m.admitPaneOpening()
	}
	return nil, false
}

func (m *model) readerSuffix(origin navManaged, key string) tea.Cmd {
	p, drawer := origin.reader, origin.drawer
	switch key {
	case "n", "c":
		if p.paneModal() {
			return nil
		}
		var target api.LiveTarget
		if drawer != nil && drawer.choice.target.Live != nil {
			target = *drawer.choice.target.Live
		} else if drawer == nil && origin.live != nil {
			target = *origin.live
		}
		m.nav = nil
		return m.requestLaunch(origin, target, key == "c", drawer != nil, nil)
	case "d":
		m.nav = nil
		if drawer == nil {
			return p.detach()
		}
		p.closeHostTerminal()
	case "x":
		m.nav = nil
		var d *branchDialog
		if drawer == nil {
			d = p.closeViewedSession(nil)
		} else if drawer.stage != nil || drawer.mode == "live" {
			target := drawer.choice.target
			d = p.closeViewedSession(&target)
			if d != nil {
				d.drawer = origin
			}
		} else {
			p.fail("no live session to close")
		}
		return m.previewClose(d)
	case "b":
		if drawer == nil {
			m.nav = nil
			if p.previous != nil {
				return p.back()
			}
			p.fail("no previous reader")
		}
	case "ctrl+]":
		m.nav = nil
		if drawer != nil && drawer.mode == "live" {
			return p.terminalKey(tea.KeyPressMsg{Code: ']', Mod: tea.ModCtrl})
		}
	}
	return nil
}

func (m *model) receivePaneInput(event compositor.NavEvent) tea.Cmd {
	if v := m.launchVisit; v != nil && v.park != nil && event.SameWire(*v.park) && event.Key == compositor.NavLost {
		v.parkAck = compositor.NavLost
		return m.settleNativeLaunch(v)
	}
	if v := m.launchVisit; v != nil && v.park != nil && event.SameWire(*v.park) &&
		event.Anchor == v.park.Anchor && event.Stroke == v.park.Stroke {
		switch event.Key {
		case compositor.NavIgnored:
			v.ignored = true
			return nil
		case compositor.NavParked, compositor.NavParkUncertain, compositor.NavParkEarlyConfirm:
			v.parkAck = event.Key
			return m.settleNativeLaunch(v)
		}
	}
	switch event.Key {
	case compositor.NavFreshKey, compositor.NavCloneKey:
		return m.nativeLaunchSuffix(event)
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
		if park := m.parkClose; park != nil && park.event.SameWire(event) {
			park.ack = compositor.NavLost
			return m.settlePark()
		}

		if o := m.navOpening; o != nil && o.source.SameWire(event) && o.start != nil {
			return m.retirePaneSource(o.source)
		}
		if route := m.navRoute; route != nil && route.origin.SameWire(event) {
			m.nav, m.navRoute = nil, nil
		}
		if v := m.nativeVisit(); v != nil && v.id == event.Anchor.Visit && !m.rail.moving {
			return m.readRail(nil)
		}
		return nil
	case compositor.NavIgnored:
		v := m.nativeVisit()
		initial := v != nil && v.id == event.Anchor.Visit && event.Anchor.Lifetime == 0
		if o := m.navOpening; o != nil && (o.source.SameWire(event) && o.source.Anchor == event.Anchor || initial) {
			o.ignored = true
		} else if initial {
			m.fail("early input ignored")
		}
		return nil
	case compositor.NavParked, compositor.NavParkUncertain, compositor.NavParkEarlyConfirm:
		if park := m.parkClose; park != nil && park.event.SameWire(event) && park.event.Anchor == event.Anchor && park.event.Stroke == event.Stroke {
			park.ack = event.Key
			return m.settlePark()
		}
		return nil
	case compositor.NavClose:
		return m.parkNative(event)
	case compositor.NavBegin:
		v := m.nativeVisit()
		m.shortcutOrigin = nil
		switch {
		case v == nil || v.id != event.Anchor.Visit:
			m.replyPane(event, compositor.NavYield)
		case m.currentPaneBinding() != (navNative{v}) || !m.rail.state.StageKeys || m.paneModal() || m.rail.moving || m.navOpening != nil:
			m.replyPane(event, compositor.NavPrefix)
		default:
			m.nativePrefix, m.shortcutOrigin = event, navNative{v}
			if m.beginPaneNavigation(m.shortcutOrigin) {
				m.navRoute = &paneStageNavigation{origin: event}
				m.replyPane(event, compositor.NavStay)
			} else {
				m.replyPane(event, compositor.NavPrefix)
			}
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
	first := m.shortcutOrigin != nil && m.currentPaneBinding() == m.shortcutOrigin
	if event.Key != compositor.NavCloseKey {
		m.shortcutOrigin = nil
	}
	switch event.Key {
	case compositor.NavPrefixKey:
		if first {
			m.endPaneRoute(compositor.NavLiteral)
		}
		return nil
	case compositor.NavCloseKey:
		if first {
			return m.parkNative(event)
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

func (m *model) takeNativePrefix(event compositor.NavEvent) *visit {
	v := m.nativeVisit()
	origin, begin := m.shortcutOrigin, m.nativePrefix
	m.shortcutOrigin = nil
	if v != nil && origin == (navNative{v}) && m.currentPaneBinding() == origin && event.SameWire(begin) && event.Anchor == begin.Anchor &&
		event.Stroke == begin.Stroke+1 && m.rail.state.StageKeys && !m.rail.moving && !m.paneModal() {
		return v
	}
	return nil
}

func (m *model) parkStage(event compositor.NavEvent, verdict compositor.NavVerdict) tea.Cmd {
	m.nav, m.navRoute = nil, nil
	client := m.rail.client
	return m.moveKeys(func() movementResult {
		if err := client.ParkStage(event.Anchor.Visit); err != nil {
			_ = event.Reply(compositor.NavResume)
			return movementResult{err: err}
		}
		return movementResult{err: event.Reply(verdict)}
	})
}

func (m *model) parkNative(event compositor.NavEvent) tea.Cmd {
	if v := m.takeNativePrefix(event); v != nil {
		raw := &fleetclient.RawTerminalTarget{Reference: v.ref, Generation: v.generation, Live: v.live}
		if d := m.openCloseTarget(v.ref, v.name, v.host, raw, nil); d != nil {
			m.parkClose = &paneClosePark{event: event, dialog: d}
			d.native, d.onCancel = v, func() tea.Cmd { return m.resumeCloseVisit(d) }
			return m.parkStage(event, compositor.NavParkClose)
		}
	}
	if m.navRoute != nil && event.Key == compositor.NavCloseKey {
		m.endPaneRoute(compositor.NavResume)
	} else {
		m.replyPane(event, compositor.NavResume)
	}
	return nil
}

func (m *model) settlePark() tea.Cmd {
	park := m.parkClose
	if park == nil || m.rail.moving || park.ack == 0 {
		return nil
	}
	m.parkClose = nil
	d := park.dialog
	if m.fold.branch != d {
		return m.resumeCloseVisit(d)
	}
	var refusal string
	switch {
	case park.ack == compositor.NavParkEarlyConfirm:
		refusal = terminalclient.ErrEarlyConfirm.Error()
	case park.ack == compositor.NavLost:
		refusal = "terminal input connection ended"
	case park.ack != compositor.NavParked:
		refusal = "terminal input still pending"
	case m.currentPaneBinding() != (navNative{d.native}):
		refusal = "session changed"
	case m.rail.state.StageKeys:
		refusal = "terminal still owns the keys"
	case !m.rail.state.Zoomed:
		refusal = "review display is covered"
	case !m.rail.state.Focused:
		refusal = "window lost focus"
	}
	if refusal != "" {
		cmd := m.cancelBranch()
		m.fail(refusal)
		return cmd
	}
	m.blurred = false
	return m.previewClose(d)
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
	v, state := m.nativeVisit(), m.rail.state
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
			v := m.nativeVisit()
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
			m.nav, m.listKeys = nil, false
			return nil
		}
		if expected.shell == nil && m.chat() == expected.reader {
			m.hideReader()
		}
	}
	m.endPaneRoute(compositor.NavYield)
	m.fail("the pane that yielded has ended")
	if m.standalone && m.chat() == nil {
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

	}
	return nil
}
