package sessionui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

func TestBrowserErrorsAboveFooter(t *testing.T) {
	m := model{width: 80, height: 16, cursor: -1, ctx: t.Context(),
		client: fleetclient.New(t.TempDir(), fleet.Local{Name: "desktop", Machine: "desktop"}),
		peers:  []fleetclient.Peer{{Label: "macbook", Error: &fleetclient.Failure{Code: "unavailable"}}}}
	before := m.paint().lines
	m.fail("could not close session")
	painted := m.paint().lines
	row := m.footer().status
	if got := m.render(painted[row : row+1]); !strings.Contains(got, "error · could not close session") {
		t.Fatalf("result at row %d: %q", row, got)
	}
	if m.render(before[:row]) != m.render(painted[:row]) {
		t.Fatal("status moved the browser body")
	}
	m.status.begin()
	if got := m.render(m.paint().lines[row : row+1]); !strings.Contains(got, "error · macbook · could not load sessions") {
		t.Fatalf("outage did not reappear: %q", got)
	}
	m.peers[0].OK, m.peers[0].Error = true, nil
	if got := m.paint().lines[row]; len(got) != 0 {
		t.Fatalf("stale condition after recovery: %v", got)
	}

	m.width, m.height = 18, 4
	m.fail("could not close session")
	painted = m.paint().lines
	if len(painted) != m.height || !strings.Contains(m.render(painted[m.footer().status:m.footer().status+1]), "error · could") {
		t.Fatalf("narrow browser failed to show the error on its status row: %v", painted)
	}
	for _, l := range painted {
		if l.width() > m.width {
			t.Fatalf("a line is wider than the window: %v", l)
		}
	}

	m.height = 3
	if got := ansi.Strip(m.View().Content); got != "\n\nenlarge" {
		t.Fatalf("a window below the minimum height painted more than enlarge: %q", got)
	}
	m.width, m.fold = 80, fold{kind: foldConfirm, name: "a", machine: "b"}
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if m.browserNavigated || m.fold.kind != foldConfirm {
		t.Fatal("enlarge dispatched a confirmation for the hidden question")
	}
}

func TestBrowserCatalogAndFormErrorsStayOutOfRows(t *testing.T) {
	scope := retainedScope{"desktop", "work", "Codex", strings.Repeat("a", 64)}
	m := model{width: 80, height: 24, cursor: -1, ctx: t.Context(),
		client: fleetclient.New(t.TempDir(), fleet.Local{Name: "desktop", Machine: "desktop"}),
		peers: []fleetclient.Peer{{Label: "desktop", Machine: "desktop", OK: true, Profiles: []api.Profile{{
			Key: scope.profile, Label: "work", Provider: scope.provider, AccountScope: scope.account, Interfaces: []api.LaunchMode{api.LaunchManaged},
		}}}}}
	m.savedBrowser.catalog = &savedCatalog{sources: []*savedSource{{
		savedEnrollment: savedEnrollment{scope: scope}, coverage: savedFailed("could not load saved chats"),
	}}}
	m.rebuild()
	for _, row := range m.rows {
		if strings.Contains(row.title, "could not load saved chats") {
			t.Fatal("catalog failure became a selectable session row")
		}
	}
	m.fold = fold{kind: foldConversations, conversations: &conversationPicker{screen: "actions", problem: "the selected chat changed"}}
	got := m.render(m.paint().lines)
	if !strings.Contains(got, "+1") || !strings.Contains(got, "f2 issues") {
		t.Fatalf("missing summary or issues key: %s", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF2})
	got = m.render(m.paint().lines[:m.footer().body()])
	for _, want := range []string{"error · desktop / ⬡ work · could not load saved chats", "error · the selected chat changed"} {
		if strings.Count(got, want) != 1 {
			t.Fatalf("missing or duplicated issue %q: %s", want, got)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.status.inspection != nil || m.fold.kind != foldConversations {
		t.Fatal("issues view did not restore browser fold")
	}
}

func TestEnlargeWithdrawsPaneControlsAndReviewFocus(t *testing.T) {
	m := model{width: 120, height: minimumHeight - 1, cursor: -1}
	m.rail.client = &compositor.Client{}
	m.rail.state = compositor.State{Columns: m.width, Rows: m.height, FocusEvents: 2}
	p := &passageView{rootPainted: true}
	m.tenant = p
	binding := m.currentPaneBinding()
	m.navFrame[navWork] = []navItem{{target: binding, verb: "type"}}
	m.navFrame[navSidebar] = []navItem{{target: navPointer{target: pointerTarget{kind: pointerEditor}}, verb: "open editor"}}
	if !m.beginPaneNavigation(binding) {
		t.Fatal("fixture cannot enter pane navigation")
	}
	*m.nav = m.nav.enter(navSidebar, m.navFrame)
	r := &desktopReviewFocus{event: 1, focused: true, changed: make(chan struct{}, 1)}
	r.show(reviewFocusTarget{epoch: "previously shown"})
	<-r.changed
	m.recapFocus = r

	m.View()
	if m.navFrame.canBegin(binding) || m.nav.items[navSidebar].target != nil {
		t.Fatal("enlarge retained pane controls")
	}
	if p.rootPainted || r.display.epoch != "" || r.display.focused || r.display.event != 2 {
		t.Fatalf("enlarge retained the review display: %+v", r.display)
	}
}

func TestEnlargeDropsInputExceptQuit(t *testing.T) {
	m, _, _ := closeFixture(t, "host")
	m.height = minimumHeight - 1
	m.Update(tea.KeyPressMsg{Code: 'x', Text: "x"})
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.browserNavigated || m.fold.kind != foldNone {
		t.Fatal("enlarge dispatched an action on the hidden list")
	}
	m.sessionSearch.typing = true
	m.Update(tea.PasteMsg{Content: "invisible paste"})
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.view.words != "" || m.cursor != 0 {
		t.Fatal("enlarge edited the search or moved the hidden cursor")
	}
	for _, state := range []struct {
		name   string
		busy   bool
		review quotaReview
	}{{name: "idle", review: reviewNone{}}, {name: "busy", busy: true, review: reviewNone{}}, {name: "quota sending", review: reviewSending{}}} {
		t.Run(state.name, func(t *testing.T) {
			m.busy, m.quotaDetails.review = state.busy, state.review
			for _, key := range []tea.KeyPressMsg{{Code: 'q', Text: "q"}, {Code: 'c', Mod: tea.ModCtrl}} {
				_, cmd := m.Update(key)
				if _, sending := state.review.(reviewSending); state.busy || sending {
					if cmd != nil {
						t.Fatalf("enlarge acted on %s during a write", key)
					}
				} else if cmd == nil || cmd() != (tea.QuitMsg{}) {
					t.Fatalf("%s did not quit from enlarge", key)
				}
			}
		})
	}
	t.Run("at minimum height", func(t *testing.T) {
		m, _, _ := closeFixture(t, "host")
		m.height = minimumHeight
		m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
		if m.fold.kind != foldKeys {
			t.Fatal("key map did not open at minimum height")
		}
	})
}

func TestRegrowRequiresFreshStatusFrame(t *testing.T) {
	m := model{width: 80, height: 24, cursor: -1, ctx: t.Context(), ground: ground{noColor: true},
		client: fleetclient.New(t.TempDir(), fleet.Local{Name: "desktop", Machine: "desktop"})}
	m.rebuild()
	m.navOutput = &paneOutput{}
	m.fold = fold{kind: foldConfirm, name: "a", machine: "b"}
	m.View()
	m.navOutput.statusFrame.Store(m.status.version)
	if !m.statusCanConfirm() {
		t.Fatal("the initial painted question did not grant confirmation")
	}
	m.height = minimumHeight - 1
	m.View()
	m.height = 24
	if m.statusCanConfirm() {
		t.Fatal("regrowing restored the old grant before painting")
	}
	m.View()
	if m.statusCanConfirm() {
		t.Fatal("an unwritten frame granted confirmation")
	}
	m.navOutput.statusFrame.Store(m.status.version)
	if !m.statusCanConfirm() {
		t.Fatal("the newly painted frame did not restore the grant")
	}
}

func TestEnlargeMarksLaunchFrame(t *testing.T) {
	m := model{width: 80, height: minimumHeight - 1, launchVisit: &visitLaunch{paint: 7}}
	if got := m.View().WindowTitle; got != paneFrameTitle+"7" {
		t.Fatalf("enlarge launch frame title = %q", got)
	}
}
