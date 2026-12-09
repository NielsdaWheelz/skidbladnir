package sessionui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
)

func TestSettledShelfFitsListBody(t *testing.T) {
	scope := retainedScope{"desktop", "work", "Codex", strings.Repeat("a", 64)}
	profile := api.Profile{Key: scope.profile, Provider: scope.provider, AccountScope: scope.account, Interfaces: []api.LaunchMode{api.LaunchManaged}}
	var page []api.AgentConversationRow
	for i := range 40 {
		page = append(page, api.AgentConversationRow{
			Conversation: api.AgentConversation{Provider: scope.provider, Account: scope.account, Thread: api.NewUUID()},
			Name:         fmt.Sprintf("chat %d", i), CWD: "/project",
			Lifecycle: &api.AppLifecycle{State: "settled", SettledAt: time.Unix(1000-int64(i), 0).UTC().Format(time.RFC3339)},
		})
	}
	totals := [...]int{0, 1, 2, 12, 40}
	for _, c := range []struct {
		body, height int
		shown, more  [len(totals)]int
	}{
		{3, 7, [5]int{}, [5]int{}},
		{4, 8, [5]int{0, 1, 0, 0, 0}, [5]int{0, 0, 2, 12, 35}},
		{5, 9, [5]int{0, 1, 0, 0, 0}, [5]int{0, 0, 2, 12, 35}},
		{6, 10, [5]int{0, 1, 2, 1, 1}, [5]int{0, 0, 0, 11, 34}},
		{18, 23, [5]int{0, 1, 2, 7, 7}, [5]int{0, 0, 0, 5, 28}},
		{40, 45, [5]int{0, 1, 2, 10, 10}, [5]int{0, 0, 0, 2, 25}},
	} {
		for i, total := range totals {
			t.Run(fmt.Sprintf("body=%d/total=%d", c.body, total), func(t *testing.T) {
				src := &savedSource{savedEnrollment: savedEnrollment{scope: scope}}
				src.accept(api.AgentConversationPage{Conversations: page[:total]}, "settled")
				m := model{width: 80, height: c.height,
					peers:        []fleetclient.Peer{{OK: true, Machine: scope.machine, Profiles: []api.Profile{profile}}},
					savedBrowser: savedBrowser{settledExpanded: true, catalog: &savedCatalog{closedOnly: true, shelf: "settled", sources: []*savedSource{src}}},
				}
				m.rebuild()
				k, n := c.shown[i], c.more[i]
				want := 0
				if c.body >= 4 {
					want = 1 + k
					if n > 0 {
						want++
					}
				}
				if len(m.rows) != want {
					t.Fatalf("got %d shelf rows, want %d", len(m.rows), want)
				}
				if want > 0 && (m.rows[0].title != "settled" || m.rows[0].count != fmt.Sprint(total)) {
					t.Fatalf("wrong shelf heading: %v", m.rows[0])
				}
				for j := range k {
					row := m.rows[j+1]
					if row.saved == nil || row.title != page[j].Name || row.depth != 0 {
						t.Fatalf("wrong shelf chat at %d: %v", j, row)
					}
				}
				if n == 0 {
					return
				}
				m.navigateRow(want - 1)
				more := m.selectedEntry()
				if more.title != fmt.Sprintf("show %d more", n) || more.depth != 0 {
					t.Fatalf("wrong continuation: %v", more)
				}
				m.actSavedBrowser(*more, false)
				if m.view.kind != viewResume || m.selectedEntry().title != page[k].Name {
					t.Fatalf("history landed on %v, want %s", m.selectedEntry(), page[k].Name)
				}
				m.leaveSavedBrowser()
				if m.selectedEntry().key != more.key {
					t.Fatalf("back landed on %v, want %v", m.selectedEntry(), more)
				}
			})
		}
	}
}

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
	if len(m.rows) != 1 || m.rows[0].title != "settled" || m.rows[0].count != "12" {
		t.Fatalf("collapsed shelf: %v", m.rows)
	}
	press("enter")
	if len(m.rows) != 9 || m.rows[1].title != "chat 0" || m.rows[8].title != "show 5 more" {
		t.Fatalf("expanded shelf: %v", m.rows)
	}
	narrow := m.browserEntryLine(m.rows[1], false, 16)
	if got := narrow[len(narrow)-1].text; !strings.HasSuffix(got, "1h") || narrow.width() > 16 {
		t.Fatalf("settlement time in narrow row: %v", narrow)
	}
	m.navigateRow(8)
	press("enter")
	if m.view.kind != viewResume || m.header(80)[0].text != "agent history · solid" || m.savedBrowser.shelf != "settled" || m.selectedEntry().title != "chat 7" {
		t.Fatalf("history opened at %v in %v", m.selectedEntry(), m.view)
	}
	for _, r := range m.rows {
		if r.saved != nil && (r.saved.row.Group == nil || *r.saved.row.Group != solid || r.saved.row.Lifecycle.State != "settled") {
			t.Fatalf("out-of-scope chat: %v", r)
		}
	}
	press("esc")
	if m.view.label != label || m.selectedEntry().title != "show 5 more" {
		t.Fatalf("history returned to %v in %v", m.selectedEntry(), m.view)
	}
	m.navigateRow(7)
	m.height = 10
	m.Update(tea.BlurMsg{})
	if m.selectedEntry().title != "show 11 more" || !m.activationDisarmed {
		t.Fatalf("shrink landed on %v, disarmed=%v", m.selectedEntry(), m.activationDisarmed)
	}
	m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.view.kind != viewGroup {
		t.Fatalf("held enter opened view %v", m.view)
	}
	m.chooseView(selectedView{kind: viewGroup})
	if len(m.rows) != 2 || m.rows[0].title != "settled" || m.rows[0].count != "1" || m.rows[1].title != "chat 14" {
		t.Fatalf("unassigned shelf: %v", m.rows)
	}
	m.sessionSearch.from = m.view
	m.editSearch("live search")
	if len(m.rows) != 2 || m.rows[1].title != "chat 14" {
		t.Fatalf("search did not keep its originating shelf scope: %v", m.rows)
	}
	m.chooseView(selectedView{kind: viewNeedsInput})
	if len(m.rows) != 0 {
		t.Fatalf("needs input showed a shelf: %v", m.rows)
	}
	m.chooseView(selectedView{kind: viewAll})
	if len(m.rows) == 0 || m.rows[0].title != "settled" || m.rows[0].count != "15" {
		t.Fatalf("all groups: %v", m.rows)
	}
	m.navigateRow(0)
	press("space")
	if len(m.rows) != 1 {
		t.Fatalf("space did not collapse the shelf: %v", m.rows)
	}
}
