package sessionui

import (
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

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
	m.settleBar()
	before := strings.Split(ansi.Strip(m.View().Content), "\n")
	m.fail("could not close session")
	m.settleBar()
	painted := strings.Split(ansi.Strip(m.View().Content), "\n")
	row := m.footer().status
	if got := painted[row]; !strings.Contains(got, "error · could not close session") {
		t.Fatalf("result at row %d: %q", row, got)
	}
	if strings.Join(before[:row], "\n") != strings.Join(painted[:row], "\n") {
		t.Fatal("status moved the browser body")
	}
	m.status.begin()
	m.settleBar()
	if got := m.renderLine(m.barFrame.lines[0]); !strings.Contains(got, "error · macbook · could not load sessions") {
		t.Fatalf("outage did not reappear: %q", got)
	}
	m.peers[0].OK, m.peers[0].Error = true, nil
	m.settleBar()
	if got := m.barFrame.lines[0]; len(got) != 0 {
		t.Fatalf("stale condition after recovery: %v", got)
	}

	m.width, m.height = 18, 4
	m.fail("could not close session")
	m.settleBar()
	painted = strings.Split(ansi.Strip(m.View().Content), "\n")
	if len(painted) != m.height || !strings.Contains(painted[m.footer().status], "error · could") {
		t.Fatalf("narrow browser failed to show the error on its status row: %v", painted)
	}
	for _, l := range painted {
		if ansi.StringWidth(l) > m.width {
			t.Fatalf("a line is wider than the window: %v", l)
		}
	}

	m.height = 3
	m.settleBar()
	if got := ansi.Strip(m.View().Content); got != "\n\nenlarge" {
		t.Fatalf("a window below the minimum height painted more than enlarge: %q", got)
	}
	m.width = 80
	m.bar = &question{verb: "use", check: func(*model) barFacts { return barFacts{} }}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.browserNavigated || m.bar == nil {
		t.Fatal("enlarge dispatched an enter for the hidden question")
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
	detail := &conversationPicker{screen: "actions", problem: "the selected chat changed"}
	m.savedBrowser.detail = detail
	m.settleBar()
	got := ansi.Strip(m.View().Content)
	if !strings.Contains(got, "+1") || !strings.Contains(got, "f2 issues") {
		t.Fatalf("missing summary or issues key: %s", got)
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyF2})
	got = strings.Join(strings.Split(ansi.Strip(m.View().Content), "\n")[:m.footer().body()], "\n")
	for _, want := range []string{"error · desktop / ⬡ work · could not load saved chats", "error · the selected chat changed"} {
		if strings.Count(got, want) != 1 {
			t.Fatalf("missing or duplicated issue %q: %s", want, got)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.page() != nil || m.savedBrowser.detail != detail {
		t.Fatal("issues view did not leave saved history in place")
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

	m.settleBar()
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
	if m.browserNavigated || m.page() != nil {
		t.Fatal("enlarge dispatched an action on the hidden list")
	}
	m.sessionSearch.typing = true
	m.Update(tea.PasteMsg{Content: "invisible paste"})
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.view.words != "" || m.cursor != 0 {
		t.Fatal("enlarge edited the search or moved the hidden cursor")
	}
	m.sessionSearch.typing = false
	for _, state := range []struct {
		name    string
		busy    bool
		pending *quotaRedemption
	}{{name: "idle"}, {name: "busy", busy: true}, {name: "quota sending", pending: &quotaRedemption{}}} {
		t.Run(state.name, func(t *testing.T) {
			m.busy, m.quotaDetails.pending = state.busy, state.pending
			for _, key := range []tea.KeyPressMsg{{Code: 'q', Text: "q"}, {Code: 'c', Mod: tea.ModCtrl}} {
				_, cmd := m.Update(key)
				if state.busy || state.pending != nil {
					if cmd != nil {
						t.Fatalf("enlarge acted on %s during a write", key)
					}
				} else {
					if key.String() == "ctrl+c" {
						if slot, armed := m.status.slot.(statusSettled); !armed || slot.cancel == nil {
							t.Fatal("first ctrl+c did not arm quit")
						}
						_, cmd = m.Update(key)
					}
					if cmd == nil || cmd() != (tea.QuitMsg{}) {
						t.Fatalf("%s did not quit from enlarge", key)
					}
				}
			}
		})
	}
	t.Run("at minimum height", func(t *testing.T) {
		m, _, _ := closeFixture(t, "host")
		m.height = minimumHeight
		m.rebuild()
		m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
		if p := m.page(); p == nil || p.content().title != "keys" {
			t.Fatal("key map did not open at minimum height")
		}
	})
}

func writeBarFrame(t *testing.T, m *model) {
	t.Helper()
	if m.navOutput == nil {
		tty, err := os.CreateTemp(t.TempDir(), "tty")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { tty.Close() })
		m.navOutput = &paneOutput{File: tty}
	}
	view := m.View()
	if _, err := m.navOutput.Write([]byte(ansi.SetWindowTitle(view.WindowTitle) + view.Content)); err != nil {
		t.Fatal(err)
	}
}

func TestRegrowRequiresFreshStatusFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := model{width: 80, height: 24, cursor: -1, ctx: t.Context(), ground: ground{noColor: true},
			client: fleetclient.New(t.TempDir(), fleet.Local{Name: "desktop", Machine: "desktop"})}
		m.rebuild()
		performed := 0
		m.bar = &question{verb: "use", check: func(*model) barFacts {
			return barFacts{subject: "a reset", evidence: []string{"account details"}}
		},
			perform: func(*model) tea.Cmd { performed++; return nil }}
		m.settleBar()
		writeBarFrame(t, &m)
		m.height = minimumHeight - 1
		m.settleBar()
		m.height = 24
		m.settleBar()
		enter := func() { m.Update(paintedEnter{tea.KeyPressMsg{Code: tea.KeyEnter}, m.navOutput.statusFrame.Load()}) }
		enter()
		if performed != 0 || m.bar == nil || m.bar.said != "enter ignored · not yet shown" {
			t.Fatal("regrowing granted an unwritten frame")
		}
		writeBarFrame(t, &m)
		time.Sleep(5 * time.Millisecond)
		enter()
		if performed != 0 || m.bar == nil {
			t.Fatal("writing the frame admitted autorepeat after an ignored enter")
		}
		time.Sleep(enterQuiet)
		enter()
		if performed != 0 || m.bar == nil || m.bar.said != "" {
			t.Fatal("the second fresh enter must reveal the required evidence")
		}
		if caption := strings.TrimSpace(ansi.Strip(m.renderLine(m.barFrame.lines[1]))); caption != "account details" {
			t.Fatalf("required evidence was not restored: %q", caption)
		}
		writeBarFrame(t, &m)
		time.Sleep(enterQuiet)
		enter()
		if performed != 1 || m.bar != nil {
			t.Fatal("the third fresh enter did not perform after the evidence was written")
		}
	})
}

func TestParentReadPreservesEarlyPick(t *testing.T) {
	m, _, _ := closeFixture(t, "host")
	m.peers[0].Sessions[0].Slot = &api.RecoverySlotRef{SessionID: api.RecoverySessionID(api.NewUUID()), Revision: 1}
	m.rebuild()
	child, err := m.exactParentRow(m.selectedRow())
	if err != nil {
		t.Fatal(err)
	}
	m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
	q := m.bar
	m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	if q == nil || q.slot.selected.key != "top" {
		t.Fatal("right did not select top level while the read was pending")
	}
	_, _, target := closeFixture(t, "host")
	parent := api.ParentEndpoint{Target: target, SessionID: api.RecoverySessionID(api.NewUUID()), Incarnation: child.Incarnation}
	m.Update(parentReadMsg{q: q, move: &parentMove{origin: child}, request: api.ReparentRequest{
		Expected: api.ParentBinding{Child: child, Parent: &parent, Revision: "first"},
	}})
	if m.bar != q || q.slot.selected.key != "top" {
		t.Fatal("the parent read overwrote the pick")
	}
}

func TestRefusedEnterCannotStopParentRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, _ := closeFixture(t, "host")
		m.peers[0].Sessions[0].Slot = &api.RecoverySlotRef{SessionID: api.RecoverySessionID(api.NewUUID()), Revision: 1}
		m.rebuild()
		child, err := m.exactParentRow(m.selectedRow())
		if err != nil {
			t.Fatal(err)
		}
		move := &parentMove{origin: child, opener: m.barSubject(*m.selectedRow())}
		m.Update(tea.KeyPressMsg{Code: 'p', Text: "p"})
		q := m.bar
		if q == nil {
			t.Fatal("p did not open the parent question")
		}
		writeBarFrame(t, &m)
		enter := func() { m.Update(paintedEnter{tea.KeyPressMsg{Code: tea.KeyEnter}, m.navOutput.statusFrame.Load()}) }
		enter()
		if caption := ansi.Strip(m.renderLine(m.barFrame.lines[1])); !strings.Contains(caption, "checking the current parent · wait a moment") {
			t.Fatalf("expected a parent-read refusal, got %q", caption)
		}
		_, _, target := closeFixture(t, "host")
		parent := api.ParentEndpoint{Target: target, SessionID: api.RecoverySessionID(api.NewUUID()), Incarnation: child.Incarnation}
		hub := m.peers[0].LifecycleAuthority.HostIdentity
		hub.Protocol = api.LifecycleProtocol
		time.Sleep(enterQuiet / 2)
		m.Update(parentReadMsg{q: q, move: move, active: &api.ReparentReceipt{
			Phase: "preparing", Hub: hub, Operation: api.OperationKey{Incarnation: hub.StoreIncarnation, ID: api.NewUUID()},
			Request: api.ReparentRequest{Hub: hub, Fleet: strings.Repeat("a", 64),
				Expected: api.ParentBinding{Child: child, Parent: &parent, Revision: "first"}},
		}})
		stop := m.bar
		if stop == nil || stop.verb != "stop" || m.barFrame.facts.why != "" || !m.barFrame.fits {
			t.Fatal("parent read did not open an admissible stop question")
		}
		writeBarFrame(t, &m)
		time.Sleep(enterQuiet / 2)
		enter()
		if m.bar != stop || m.busy {
			t.Fatal("autorepeat from the refused move dispatched stop")
		}
		time.Sleep(enterQuiet)
		enter()
		if m.bar != nil || !m.busy {
			t.Fatal("a fresh enter did not dispatch stop")
		}
	})
}

func TestBarKeepsMouseFromTheList(t *testing.T) {
	m := model{client: &fleetclient.Client{}, width: 80, height: 24, rows: []browserRow{{title: "first"}, {title: "second"}}}
	q := &question{verb: "move", slot: &slot{kind: textSlot}, check: func(*model) barFacts {
		return barFacts{subject: "first", options: []barOption{{key: "item", label: "item"}}}
	}}
	m.ask(q)
	for _, msg := range []tea.MouseMsg{
		tea.MouseWheelMsg{Button: tea.MouseWheelDown}, tea.MouseClickMsg{Button: tea.MouseRight},
		tea.MouseMotionMsg{}, tea.MouseReleaseMsg{Button: tea.MouseLeft},
	} {
		m.Update(msg)
		if m.bar != q || m.cursor != 0 {
			t.Fatalf("%T dismissed the question or moved the list", msg)
		}
	}
	m.settleBar()
	click := tea.MouseClickMsg{Button: tea.MouseLeft, X: strings.Index(ansi.Strip(m.renderLine(m.barFrame.lines[1])), "item"), Y: m.footer().caption}
	if click.X < 0 {
		t.Fatal("missing option")
	}
	m.View().OnMouse(click)
	m.Update(click)
	if m.bar != nil || q.slot.text() != "" {
		t.Fatal("option click must dismiss the question without selecting or performing")
	}
}

func TestBarEnterRefusals(t *testing.T) {
	for _, tc := range []struct {
		why, want string
	}{{"offline", "offline"}, {"", "widen to rename"}} {
		m, _, _ := closeFixture(t, "host")
		m.rebuild()
		q := &question{verb: "rename", check: func(*model) barFacts { return barFacts{subject: "a", why: tc.why} }}
		if tc.why == "" {
			q.slot = &slot{kind: textSlot, input: newBarField(strings.Repeat("x", m.width))}
		}
		m.ask(q)
		m.settleBar()
		writeBarFrame(t, &m)
		m.Update(paintedEnter{tea.KeyPressMsg{Code: tea.KeyEnter}, m.navOutput.statusFrame.Load()})
		if got := strings.TrimSpace(ansi.Strip(m.renderLine(m.barFrame.lines[1]))); m.bar != q || got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
		if tc.why != "" {
			tc.why = ""
			m.settleBar()
			if got := strings.TrimSpace(ansi.Strip(m.renderLine(m.barFrame.lines[1]))); got != "" {
				t.Errorf("resolved refusal still covers the caption: %q", got)
			}
		}
	}
}
