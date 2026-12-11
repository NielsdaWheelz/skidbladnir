package sessionui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type closeReturn interface{ closeOrigin() navBinding }
type homePending struct{ origin navBinding }
type homeNativePrefix struct{ origin navNative }

func (h homePending) closeOrigin() navBinding      { return h.origin }
func (h homeNativePrefix) closeOrigin() navBinding { return h.origin }

func (m *model) closeOriginCurrent(origin navBinding) bool {
	switch o := origin.(type) {
	case navManaged:
		return m.samePaneReader(o)
	case navNative:
		return m.currentPaneBinding() == o
	}
	return false
}

func (m *model) closeHome(origin navBinding) tea.Cmd {
	if !m.closeOriginCurrent(origin) {
		return nil
	}
	if o, ok := origin.(navNative); ok {
		if !m.rail.state.StageKeys {
			return m.returnStageKeys(o.visit.id)
		}
		return nil
	}
	return m.resumePane(origin)
}

func (m *model) blurCloseBar() {
	if q := m.bar; q != nil && q.origin != nil {
		m.home = homePending{q.origin}
		m.fail("window lost focus · question ended")
	}
	m.closeBar()
}

func (m *model) closeReturnInput(message tea.Msg) (tea.Cmd, bool) {
	home := m.home
	if home == nil || m.navRoute != nil || m.rail.state.StageKeys {
		return nil, false
	}
	press, key := message.(tea.KeyPressMsg)
	_, paste := message.(tea.PasteMsg)
	if !key && !paste {
		if _, click := message.(tea.MouseClickMsg); click {
			m.home = nil
		}
		return nil, false
	}
	if m.rail.moving || m.blurred || !m.outerFocused() {
		return nil, true
	}
	origin := home.closeOrigin()
	if !m.closeOriginCurrent(origin) {
		m.home = nil
		return nil, false
	}
	if enterKey(press.String()) {
		return nil, true
	}
	m.home = nil
	if h, prefix := home.(homeNativePrefix); prefix && press.String() == "x" {
		if !m.askNativeClose(h.origin.visit) {
			m.home = homePending{origin}
		}
		return nil, true
	}
	if _, pending := home.(homePending); pending && press.String() == "ctrl+]" {
		if native, ok := origin.(navNative); ok {
			m.home = homeNativePrefix{native}
			return nil, true
		}
		m.listKeys = false
		return nil, false
	}
	return m.closeHome(origin), true
}

func (m *model) askNativeClose(v *visit) bool {
	pane := &fleetclient.RawTerminalTarget{Reference: v.ref, Generation: v.generation, Live: v.live}
	row := m.rowForClose(v.ref, pane)
	if row != nil && m.onlyClosePane(pane) {
		pane = nil
	}
	return m.askClose(row, pane, navNative{v})
}

func (m *model) nativeCloseStroke(event compositor.NavEvent) tea.Cmd {
	if v := m.takeNativePrefix(event); v != nil && m.askNativeClose(v) {
		return m.takeBarStage(event, v.id)
	}
	if m.navRoute != nil && event.Key == compositor.NavCloseKey {
		m.endPaneRoute(compositor.NavResume)
	} else {
		m.replyPane(event, compositor.NavResume)
	}
	return nil
}

func (m *model) askReaderClose(origin navManaged) {
	p, drawer := origin.reader, origin.drawer
	var why string
	if drawer != nil {
		switch drawer.mode {
		case "live":
		case "starting":
			why = "the drawer's terminal is starting · wait for it"
		case "select", "drag", "picked", "actions":
			why = "the drawer is in another mode · press esc, then ctrl+] x"
		default:
			why = "the drawer has no live terminal · nothing to close"
		}
	}
	if why == "" {
		switch {
		case p.local.Switch != nil:
			why = "a provider switch is pending · /switch checks it"
		case p.child != nil && p.child.busy():
			why = "a child question is pending · wait for it"
		case p.paneModal():
			why = "a chat panel is open · press esc until the composer shows, then ctrl+] x"
		case drawer == nil && p.live == nil:
			why = p.name + " isn't live · nothing to close"
		}
	}
	if why != "" {
		m.fail(why)
		return
	}
	ref := p.ref
	var pane *fleetclient.RawTerminalTarget
	if drawer != nil {
		pane = &drawer.choice.target
		ref = pane.Reference
	}
	row := m.rowForClose(ref, pane)
	if row != nil && pane != nil && m.onlyClosePane(pane) {
		pane = nil
	}
	if m.askClose(row, pane, origin) {
		m.listKeys = true
	}
}

func (m *model) takeBarStage(event compositor.NavEvent, id string) tea.Cmd {
	m.nav, m.navRoute = nil, nil
	client := m.rail.client
	return m.moveKeys(func() movementResult {
		if err := client.Keys(id, false); err != nil {
			_ = event.Reply(compositor.NavResume)
			return movementResult{err: err}
		}
		return movementResult{err: event.Reply(compositor.NavTakeBar)}
	})
}
