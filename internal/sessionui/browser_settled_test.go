package sessionui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
)

func TestSettledSectionOpensScopedHistory(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	scope := retainedScope{"desktop", "work", "Codex", strings.Repeat("a", 64)}
	profile := api.Profile{Key: scope.profile, Provider: scope.provider, AccountScope: scope.account, Interfaces: []api.LaunchMode{api.LaunchManaged}}
	solid, other, unassigned := "solid", "other", ""
	label, _ := group.Parse(solid)
	m := model{width: 65, height: 24, now: now, view: selectedView{kind: viewGroup, label: label},
		client: fleetclient.New(t.TempDir(), fleet.Local{Name: "desktop", Machine: scope.machine}), ctx: t.Context(),
		peers: []fleetclient.Peer{{OK: true, Machine: scope.machine, Profiles: []api.Profile{profile}}}}
	src := &savedSource{savedEnrollment: savedEnrollment{scope: scope}}
	var page []api.AgentConversationRow
	for i := range 17 {
		// The oldest conversation settled most recently.
		r := api.AgentConversationRow{Conversation: api.AgentConversation{Provider: scope.provider, Account: scope.account, Thread: api.NewUUID()},
			Name: fmt.Sprintf("chat %d", i), Group: &solid, CWD: "/project",
			UpdatedAt: now.Add(time.Duration(i-48) * time.Hour).Format(time.RFC3339),
			Lifecycle: &api.AppLifecycle{State: "settled", SettledAt: now.Add(-time.Duration(i+1) * time.Hour).Format(time.RFC3339)}}
		switch i {
		case 12:
			r.Group = &other
		case 13:
			r.Group = nil
		case 14:
			r.Group = &unassigned
		case 15:
			r.Lifecycle.State = "active"
		case 16:
			r.Archived = true
		}
		page = append(page, r)
	}
	src.accept(api.AgentConversationPage{Conversations: page}, "settled")
	if failed, ok := src.coverage.(savedFailed); ok {
		t.Fatal(failed)
	}
	m.savedBrowser.catalog = &savedCatalog{closedOnly: true, shelf: "settled", started: time.Now(), sources: []*savedSource{src}}
	press := func(key string) {
		t.Helper()
		for _, k := range m.keys() {
			if slices.Contains(k.keys, key) {
				m.press(k)
				return
			}
		}
		t.Fatalf("missing key %q", key)
	}
	m.rebuild()
	if len(m.rows) != 1 || m.rows[0].title != "settled-solid 12" {
		t.Fatalf("collapsed shelf: %v", m.rows)
	}
	press("enter")
	if len(m.rows) != 12 || m.rows[1].title != "chat 0" || m.rows[11].title != "show 2 more" {
		t.Fatalf("expanded shelf: %v", m.rows)
	}
	narrow := m.browserEntryLine(m.rows[1], false, 16)
	if got := narrow[len(narrow)-1].text; !strings.HasSuffix(got, "1h") || narrow.width() > 16 {
		t.Fatalf("settlement time in narrow row: %v", narrow)
	}
	m.navigateRow(11)
	press("enter")
	if m.view.kind != viewResume || m.header(80)[0].text != "agent history · solid" || m.savedBrowser.shelf != "settled" || m.selectedEntry().title != "chat 10" {
		t.Fatalf("history opened at %v in %v", m.selectedEntry(), m.view)
	}
	for _, r := range m.rows {
		if r.saved != nil && (r.saved.row.Group == nil || *r.saved.row.Group != solid || r.saved.row.Lifecycle.State != "settled") {
			t.Fatalf("out-of-scope chat: %v", r)
		}
	}
	press("esc")
	if m.view.label != label || m.selectedEntry().title != "show 2 more" {
		t.Fatalf("history returned to %v in %v", m.selectedEntry(), m.view)
	}
	m.chooseView(selectedView{kind: viewGroup})
	if m.rows[0].title != "settled-unassigned 1" || m.rows[1].title != "chat 14" {
		t.Fatalf("unassigned shelf: %v", m.rows)
	}
	m.chooseView(selectedView{kind: viewAll})
	if m.rows[0].title != "settled 15" {
		t.Fatalf("all groups: %v", m.rows)
	}
	m.navigateRow(0)
	press("space")
	if len(m.rows) != 1 {
		t.Fatalf("space did not collapse the shelf: %v", m.rows)
	}
}
