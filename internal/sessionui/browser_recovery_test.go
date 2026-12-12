package sessionui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func TestRecoveryVisitKeepsItsSlotThroughRefresh(t *testing.T) {
	scope := retainedScope{"mh-" + strings.Repeat("1", 32), "work", "Claude", strings.Repeat("a", 64)}
	authority := api.HostIdentity{Host: scope.machine, Enrollment: "d-" + strings.Repeat("2", 32), Protocol: api.LifecycleProtocol, StoreIncarnation: api.StoreIncarnation(api.NewUUID())}
	makeSlot := func() *api.RecoverySlotRef {
		return &api.RecoverySlotRef{SessionID: api.RecoverySessionID(api.NewUUID()), Revision: 2}
	}
	pending := api.CurrentRow{Slot: *makeSlot(), Scope: &api.RecoveryScope{Profile: scope.profile, Provider: scope.provider, Account: scope.account}, State: api.RecoveryCurrentState{Kind: "choose", Reason: "choose_reopen_settings"}}
	selected := api.ReviewConversation{Provider: scope.provider, Account: scope.account, Thread: api.NewUUID()}
	server := "v1-" + strings.Repeat("a", 32) + ".12.34"
	row := func(pane string) fleetclient.Session {
		live := api.LiveTarget{Address: api.LiveAddress{Host: authority.Host, Enrollment: authority.Enrollment, Instance: api.InstanceID(api.NewUUID())},
			Binding: api.OwnedBinding{Server: server, Session: server + ".1", Pane: pane, Generation: api.NewUUID()}}
		return fleetclient.Session{Name: "same name", TerminalStatus: api.UnknownStatus(api.ReasonNativeUnobserved), Slot: makeSlot(), Scope: pending.Scope, LiveTargets: []api.LiveTarget{live},
			Candidate: &api.RecoveryCandidate{NativeThread: selected.Thread, Thread: api.NewUUID(), Evidence: "claude_registry"}}
	}
	first, second := row("%0"), row("%1")
	unrelated := row("%2")
	unrelated.Scope = &api.RecoveryScope{Profile: scope.profile, Provider: scope.provider, Account: strings.Repeat("b", 64)}
	m := model{width: 80, height: 24, peers: []fleetclient.Peer{{Machine: scope.machine, OK: true, LifecycleAuthority: &api.HostAdvertisement{HostIdentity: authority},
		Pending: []api.CurrentRow{pending}, Sessions: []fleetclient.Session{first, second, unrelated}}}}
	choice := recoveryChoice{authority: authority, scope: scope, slot: pending.Slot, useProfileSettings: true}
	m.view.kind = viewResume
	m.savedBrowser.back.kind = viewGroup
	m.savedBrowser.recovery = &choice
	if _, grouped := m.savedGroup(); grouped {
		t.Fatal("recovery hides native history that has no Skid group")
	}
	chosen := retainedSelection{scope: scope, row: api.AgentConversationRow{Conversation: selected, Name: "selected chat"}}
	rowKey := browserRowKey{kind: browserSaved, scope: scope, id: selected.Thread}
	entry := browserRow{key: rowKey, saved: &chosen}
	m.rows = []browserRow{entry}
	m.savedBrowser.catalog = &savedCatalog{cancel: func() {}, sources: []*savedSource{{
		savedEnrollment: savedEnrollment{scope: scope}, rows: []savedRecord{{retainedSelection: chosen}},
	}}}
	enter := tea.KeyPressMsg{Code: tea.KeyEnter}
	if cmd := m.onKey(enter); cmd != nil || m.page() == nil || m.bar != nil {
		t.Fatal("choosing saved history must show matching terminals without resolving the slot")
	}
	page := m.page()
	rows := page.content().rows
	if len(rows) != 2 || !strings.Contains(m.renderLine(rows[0]), "%0") {
		t.Fatalf("incorrect visit choices: %v", rows)
	}
	m.peers[0].Sessions = []fleetclient.Session{second, unrelated, first}
	if row := m.renderLine(page.content().rows[page.cursor]); !strings.Contains(row, "%0") {
		t.Fatalf("reordering selected a different terminal: %s", row)
	}
	replacement := first
	live := first.LiveTargets[0]
	binding := live.Binding.(api.OwnedBinding)
	binding.Generation = api.NewUUID()
	live.Binding = binding
	replacement.LiveTargets = []api.LiveTarget{live}
	m.peers[0].Sessions = []fleetclient.Session{second, unrelated, replacement}
	if cmd := m.onKey(enter); cmd != nil || m.page() != page || m.bar != nil {
		t.Fatal("disappeared terminal rebound to its replacement, sibling or a reopen")
	}
	m.onKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.page() != nil || m.selectedEntry().key != rowKey {
		t.Fatal("back lost the saved row")
	}
	m.peers[0].Sessions = []fleetclient.Session{unrelated}
	if cmd := m.onKey(enter); cmd != nil || m.page() != nil || m.bar == nil {
		t.Fatal("a fresh selection without matches did not ask before reopening")
	}
	m.settleBar()
	if got := m.renderLine(m.barFrame.lines[1]); !strings.Contains(got, "current permissions") || !strings.Contains(got, selected.Thread) {
		t.Fatalf("missing exact settings evidence: %s", got)
	}
	m.peers[0].Pending[0].Slot.Revision++
	m.settleBar()
	if m.bar != nil {
		t.Fatal("stale source revision still actionable")
	}
}
