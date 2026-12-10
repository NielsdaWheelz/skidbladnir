package sessionui

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

func TestTabBar(t *testing.T) {
	ref := fleetclient.Reference{Machine: "desktop", TmuxID: "$1", PaneID: "%1", Root: "shell"}
	session := fleetclient.Session{
		Ref: fleetclient.Ref{Reference: ref}, Name: "編集 shell", Open: api.SessionOpen{Kind: "direct"},
		TerminalStatus: api.UnknownStatus(api.ReasonLayoutUnknown),
	}
	m := &model{ctx: context.Background(), client: fleetclient.New(t.TempDir(), fleet.Local{Name: "desktop"}), cursor: -1}
	m.peers = []fleetclient.Peer{{Machine: ref.Machine, OK: true, Sessions: []fleetclient.Session{session}}}
	m.rebuild()
	key := browserRowKey{kind: browserRaw, ref: ref}
	for i := range m.rail.tabs {
		m.setTab(i+1, key)
	}
	m.rail.activeTab = 4
	for width := 1; width <= 160; width++ {
		bar := m.tabBar(width, true)
		rendered := ansi.Strip(m.renderLine(bar))
		if bar.width() > width || strings.Contains(rendered, "$") {
			t.Fatalf("width %d: %q", width, rendered)
		}
		painted := paintedBrowser{lines: []line{bar}, width: width}
		var selects, closes [10]bool
		for x := 0; x < bar.width(); x++ {
			target := painted.at(x, 0).target
			switch target.kind {
			case pointerTab:
				selects[target.tab] = true
			case pointerCloseTab:
				closes[target.tab] = true
			}
		}
		for n := 1; n <= 9; n++ {
			if (width >= 20 || n == 4) && (!selects[n] || width > 1 && !closes[n]) {
				t.Fatalf("width %d lost tab %d: %q", width, n, rendered)
			}
		}
	}

	// The strip and the tab bar each arrive only when the list keeps a row.
	m.width = 80
	for height := minimumHeight; height <= minimumHeight+2; height++ {
		m.height = height
		if f := m.listBody(); f.body != 1 {
			t.Fatalf("height %d left the list %d rows", height, f.body)
		}
	}

	// Two slots on the same session must have independent close buttons.
	m.rail.tabs = [9]browserRowKey{key, key}
	m.rail.activeTab = 2
	m.width, m.height = 80, 24
	m.rail.state.Columns, m.rail.state.Rows = m.width, m.height
	m.rail.state.Stage = compositor.Stage{Top: 1, Width: 80, Height: 20}
	if got := ansi.Strip(m.renderLine(m.tabBar(m.width, true))); got != "╭ 1 編集 shell × ╮ ┏ 2 編集 shell × ┓" {
		t.Fatalf("wide tab bar: %q", got)
	}
	reader := m.reader(ref, session.Name, "", "")
	m.tenant = reader
	t.Cleanup(reader.cancel)
	pressClose := func() tea.MouseReleaseMsg {
		t.Helper()
		m.settleBar()
		bar := ansi.Strip(strings.SplitN(m.View().Content, "\n", 2)[0])
		before, _, found := strings.Cut(bar, "×")
		if !found {
			t.Fatalf("missing close button: %q", bar)
		}
		click := tea.MouseClickMsg{X: ansi.StringWidth(before), Y: 0, Button: tea.MouseLeft}
		m.View().OnMouse(click)
		m.Update(click)
		return tea.MouseReleaseMsg(click)
	}
	release := pressClose()
	// The digit under a release owns a different action from the pressed ×.
	release.X = 2
	m.View().OnMouse(release)
	m.Update(release)
	if m.rail.tabs[0] != key {
		t.Fatal("releasing on the label closed the tab")
	}
	// A new target can have the same title and exactly the same button position.
	release = pressClose()
	other := ref
	other.TmuxID = "$2"
	otherSession := session
	otherSession.Ref.Reference = other
	m.peers[0].Sessions = append(m.peers[0].Sessions, otherSession)
	m.rebuild()
	replacement := browserRowKey{kind: browserRaw, ref: other}
	m.rail.tabs[0] = replacement
	m.View().OnMouse(release)
	m.Update(release)
	if m.rail.tabs[0] != replacement {
		t.Fatal("release closed a replacement tab")
	}
	m.rail.tabs[0] = key
	release = pressClose()
	m.View().OnMouse(release)
	m.Update(release)
	if m.chat() != reader || m.rail.activeTab != 2 || m.rail.tabs != ([9]browserRowKey{1: key}) {
		t.Fatal("closing a background tab disturbed the active reader")
	}
	release = pressClose()
	m.View().OnMouse(release)
	m.Update(release)
	if m.chat() != nil || m.rail.activeTab != 0 || m.tabbed() || m.tree[ref.SessionRef()] == nil {
		t.Fatal("closing the last tab should return to the list with its session intact")
	}
}
