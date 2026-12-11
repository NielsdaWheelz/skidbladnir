package sessionui

import (
	"strings"
	"testing"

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
		return fleetclient.Session{Name: "same name", Slot: makeSlot(), Scope: pending.Scope, LiveTargets: []api.LiveTarget{live},
			Candidate: &api.RecoveryCandidate{NativeThread: selected.Thread, Thread: api.NewUUID(), Evidence: "claude_registry"}}
	}
	first, second := row("%0"), row("%1")
	unrelated := row("%2")
	unrelated.Scope = &api.RecoveryScope{Profile: scope.profile, Provider: scope.provider, Account: strings.Repeat("b", 64)}
	m := model{peers: []fleetclient.Peer{{Machine: scope.machine, OK: true, LifecycleAuthority: &api.HostAdvertisement{HostIdentity: authority},
		Pending: []api.CurrentRow{pending}, Sessions: []fleetclient.Session{first, second, unrelated}}}}
	choice := recoveryChoice{authority: authority, scope: scope, slot: pending.Slot, useProfileSettings: true}
	m.view.kind = viewResume
	m.savedBrowser.back.kind = viewGroup
	m.savedBrowser.recovery = &choice
	if _, grouped := m.savedGroup(); grouped {
		t.Fatal("recovery hides native history that has no Skid group")
	}
	p := conversationPicker{screen: "reopen recovery", recovery: &choice, scope: scope, target: &retainedSelection{scope: scope, row: api.AgentConversationRow{Conversation: selected}}}
	options := m.savedOptions(&p)
	if len(options) != 2 || p.savedChoice(options) != 0 {
		t.Fatalf("visit choices %v", options)
	}
	m.peers[0].Sessions = []fleetclient.Session{second, unrelated, first}
	if i := p.savedChoice(m.savedOptions(&p)); i != 1 {
		t.Fatalf("selected terminal moved to index 1, picked %d", i)
	}
	replacement := first
	live := first.LiveTargets[0]
	binding := live.Binding.(api.OwnedBinding)
	binding.Generation = api.NewUUID()
	live.Binding = binding
	replacement.LiveTargets = []api.LiveTarget{live}
	m.peers[0].Sessions = []fleetclient.Session{second, unrelated, replacement}
	if p.savedChoice(m.savedOptions(&p)) != -1 || options[0].act(&m) != nil {
		t.Fatal("disappeared terminal rebound to its sibling")
	}
	m.peers[0].Sessions = []fleetclient.Session{unrelated}
	if got := m.savedOptions(&p); len(got) != 1 || !strings.Contains(got[0].label, "current permissions") {
		t.Fatalf("missing explicit settings choice: %v", got)
	}
	m.peers[0].Pending[0].Slot.Revision++
	if len(m.savedOptions(&p)) != 0 {
		t.Fatal("stale source revision still actionable")
	}
}
