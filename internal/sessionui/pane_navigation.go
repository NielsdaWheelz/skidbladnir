package sessionui

import (
	"slices"
	"strconv"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/charmbracelet/x/ansi"
)

type navRegion uint8

const (
	navBrowser navRegion = iota
	navWork
	navSidebar
	navTabs
)

type navTarget interface{ paneTarget() }

type navBinding interface {
	navTarget
	paneBinding()
}

type navNative struct{ visit *visit }

type navManaged struct {
	reader     *passageView
	live       *api.LiveTarget
	drawer     *passageTerminal
	drawerMode string
	previous   *passageHistory
	actor      api.PeerForeground
	epoch      string
	shell      *compositor.ShellDrawer
	focus      passageFocus
}

type navPointer struct {
	target   pointerTarget
	revision uint64
}

func (navNative) paneTarget()   {}
func (navNative) paneBinding()  {}
func (navManaged) paneTarget()  {}
func (navManaged) paneBinding() {}
func (navPointer) paneTarget()  {}

type navItem struct {
	target    navTarget
	verb      string
	preferred bool
}

type navFrame [4][]navItem

func (item navItem) indexIn(items []navItem) int {
	if item.target == nil {
		return -1
	}
	return slices.IndexFunc(items, func(i navItem) bool {
		return i.target == item.target && i.verb == item.verb
	})
}

func (frame navFrame) canBegin(binding navBinding) bool {
	if (navItem{target: binding, verb: "type"}).indexIn(frame[navWork]) == -1 {
		return false
	}
	return len(frame[navBrowser])+len(frame[navSidebar])+len(frame[navTabs]) != 0
}

type paneSelection struct {
	origin navBinding
	region navRegion
	items  [4]navItem
}

func (s paneSelection) enter(region navRegion, frame navFrame) paneSelection {
	s.region = region
	items := frame[region]
	if s.items[region].indexIn(items) < 0 {
		s.items[region] = navItem{}
		if len(items) > 0 {
			initial := max(0, slices.IndexFunc(items, func(i navItem) bool { return i.preferred }))
			s.items[region] = items[initial]
		}
	}
	return s
}

func (s paneSelection) reframe(frame navFrame) paneSelection {
	if len(frame[s.region]) > 0 {
		if s.items[s.region].indexIn(frame[s.region]) == -1 {
			s.items[s.region] = navItem{}
		}
		return s
	}
	for _, region := range [...]navRegion{navWork, navBrowser, navSidebar, navTabs} {
		if len(frame[region]) > 0 {
			return s.enter(region, frame)
		}
	}
	s.items[s.region] = navItem{}
	return s
}

type paneGesture uint8

const (
	paneIdle paneGesture = iota
	paneNext
	panePrevious
	paneNextItem
	panePreviousItem
	paneSelect
	paneEscape
	paneWorkClick
)

type paneEffect interface{ paneEffect() }

type paneResume struct{ binding navBinding }
type paneInvoke struct{ item navItem }

func (paneResume) paneEffect() {}
func (paneInvoke) paneEffect() {}

func (s paneSelection) step(key paneGesture, frame navFrame) (paneSelection, paneEffect) {
	switch key {
	case paneEscape, paneWorkClick:
		return s, paneResume{s.origin}
	case paneSelect:
		item := s.items[s.region]
		if item.indexIn(frame[s.region]) == -1 {
			return s, nil
		}
		if binding, ok := item.target.(navBinding); ok {
			return s, paneResume{binding}
		}
		return s, paneInvoke{item}
	case paneNext, panePrevious:
		step := 1
		if key == panePrevious {
			step = len(frame) - 1
		}
		for next := (int(s.region) + step) % len(frame); next != int(s.region); next = (next + step) % len(frame) {
			if len(frame[next]) > 0 {
				return s.enter(navRegion(next), frame), nil
			}
		}
	case paneNextItem, panePreviousItem:
		items := frame[s.region]
		if len(items) == 0 {
			return s, nil
		}
		step := 1
		if key == panePreviousItem {
			step = -1
		}
		current := s.items[s.region].indexIn(items)
		s.items[s.region] = items[max(0, min(len(items)-1, current+step))]
	}
	return s, nil
}

func (m *model) currentPaneBinding() navBinding {
	if p := m.chat(); p != nil {
		attached := navManaged{reader: p, live: p.live, epoch: p.latest.Epoch, focus: p.focus, actor: p.tabWriter, drawer: p.terminalDrawer, previous: p.previous}
		if d := attached.drawer; d != nil {
			attached.shell, attached.drawerMode = d.stage, d.mode
		}
		if p.latest.Target != nil {
			attached.actor = p.latest.Target.Foreground
		}
		return attached
	}
	if v := m.nativeVisit(); v != nil && v.presented && m.rail.state.Live && m.rail.state.Visit == v.id {
		return navNative{v}
	}
	return nil
}

func (m *model) samePaneReader(expected navManaged) bool {
	actual, ok := m.currentPaneBinding().(navManaged)
	if !ok {
		return false
	}
	actual.focus = expected.focus
	return actual == expected
}

func (m *model) updatePaneFrame(frame navFrame) {
	m.navFrame = frame
	if m.nav == nil || m.paneModal() {
		return
	}
	*m.nav = m.nav.reframe(frame)
}

func (m *model) paneFocus() (navRegion, navTarget, bool) {
	if m.nav == nil || m.paneModal() {
		return 0, nil, false
	}
	return m.nav.region, m.nav.items[m.nav.region].target, true
}

func (m *model) panePrefixHint(width int) line {
	origin := m.shortcutOrigin
	if origin == nil || m.paneModal() {
		return nil
	}
	choices := []key{{show: "x", label: "close"}, {show: "n", label: "new"}, {show: "c", label: "clone"}}
	literal := true
	switch owner := origin.(type) {
	case navManaged:
		if !m.samePaneReader(owner) {
			return nil
		}
		if owner.drawer == nil {
			choices = append(choices, key{show: "d", label: "detach"}, key{show: "b", label: "back"})
			literal = false
		} else {
			choices = append(choices, key{show: "d", label: "close drawer"})
		}
	case navNative:
		if m.navRoute == nil || m.currentPaneBinding() != owner {
			return nil
		}
		choices = append(choices, key{show: "d", label: "detach"})
	}
	if m.navFrame.canBegin(origin) {
		choices = append(choices, key{show: "tab", label: "panes"})
	}
	if literal {
		choices = append(choices, key{show: "ctrl+]", label: "literal"})
	}
	return prefixHints(width, "ctrl+]", choices...)
}

func (m *model) paneHint(region navRegion, width int) line {
	name := [...]string{"browser", "work", "sidebar", "tabs"}[region]
	action := "select an item"
	if item := m.nav.items[region]; item.target != nil {
		action = paneActionText(region, item)
		if ansi.StringWidth(action) > width {
			action = "enlarge to activate"
		}
	}
	text := "▌ " + name + " · " + action
	if ansi.StringWidth(text) > width {
		text = action
	}
	if ansi.StringWidth(text)+ansi.StringWidth(" · tab/shift+tab · esc") <= width {
		text += " · tab/shift+tab · esc"
	}
	return statusLine(text, goldRole, width)
}

func paneActionText(region navRegion, item navItem) string {
	action := "enter to " + item.verb
	if t, ok := item.target.(navPointer); ok && region == navTabs {
		action += " [" + strconv.Itoa(t.target.tab) + "]"
	}
	return action
}

func (s paneSelection) gesture(key string) paneGesture {
	switch key {
	case "tab":
		return paneNext
	case "shift+tab":
		return panePrevious
	case "enter":
		return paneSelect
	case "esc":
		return paneEscape
	case "up":
		if s.region != navTabs || s.items[s.region].target == nil {
			return panePreviousItem
		}
	case "down":
		if s.region != navTabs || s.items[s.region].target == nil {
			return paneNextItem
		}
	case "left":
		if s.region == navTabs || s.items[s.region].target == nil {
			return panePreviousItem
		}
	case "right":
		if s.region == navTabs || s.items[s.region].target == nil {
			return paneNextItem
		}
	}
	return paneIdle
}
