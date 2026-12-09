package sessionui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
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

	m.width, m.height = 18, 3
	m.fail("could not close session")
	painted = m.paint().lines
	if len(painted) != m.height || !strings.Contains(m.render([]line{painted[1]}), "error · could") || painted[1].width() > m.width {
		t.Fatalf("narrow browser failed to show the error above its footer: %v", painted)
	}
}

func TestBrowserCatalogAndFormErrorsStayOutOfRows(t *testing.T) {
	scope := retainedScope{"desktop", "work", "Codex", strings.Repeat("a", 64)}
	m := model{width: 80, height: 24, cursor: -1, ctx: t.Context(),
		client: fleetclient.New(t.TempDir(), fleet.Local{Name: "desktop", Machine: "desktop"}),
		peers: []fleetclient.Peer{{Label: "desktop", Machine: "desktop", OK: true, Profiles: []api.Profile{{
			Key: scope.profile, Provider: scope.provider, AccountScope: scope.account, Interfaces: []api.LaunchMode{api.LaunchManaged},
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
	for _, want := range []string{"error · desktop / work · could not load saved chats", "error · the selected chat changed"} {
		if strings.Count(got, want) != 1 {
			t.Fatalf("missing or duplicated issue %q: %s", want, got)
		}
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.status.inspection != nil || m.fold.kind != foldConversations {
		t.Fatal("issues view did not restore browser fold")
	}
}
