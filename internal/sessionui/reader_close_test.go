package sessionui

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func closeFixture(t *testing.T, label string) (model, fleetclient.Row, api.LiveTarget) {
	t.Helper()
	host, enrollment := "mh-"+strings.Repeat("1", 32), "d-"+strings.Repeat("2", 32)
	conversation := api.NewUUID()
	target := api.LiveTarget{
		Address: api.LiveAddress{Host: host, Enrollment: enrollment, Instance: api.InstanceID(api.NewUUID())},
		Binding: api.ManagedBinding{Conversation: conversation, Account: api.BoundSubscriber(strings.Repeat("3", 64)), Epoch: api.NewUUID()},
	}
	row := fleetclient.Row{Label: label, Available: true, Session: fleetclient.Session{
		Ref:  fleetclient.Ref{Reference: fleetclient.Reference{Machine: host, ConversationID: conversation}},
		Name: "visible", TerminalStatus: api.UnknownStatus(api.ReasonNativeUnobserved), Open: api.SessionOpen{Kind: "managed"}, LiveTargets: []api.LiveTarget{target},
		Agent: &fleetclient.Agent{Provider: "Codex", PID: 1234, StartIdentity: "first"},
	}}
	peer := fleetclient.Peer{Machine: host, Label: label, OK: true, Sessions: []fleetclient.Session{row.Session},
		LifecycleAuthority: &api.HostCapabilities{Host: host, Enrollment: enrollment, StoreIncarnation: api.StoreIncarnation(api.NewUUID())}}
	return model{ctx: t.Context(), client: &fleetclient.Client{}, width: 80, height: 24,
		peers: []fleetclient.Peer{peer}, rows: []browserRow{sessionBrowserRow(&row)}}, row, target
}

func TestCloseChordTargetsTheVisibleReader(t *testing.T) {
	fixture, row, target := closeFixture(t, "host")
	m := &fixture
	ref := row.Session.Ref.Reference
	p := &passageView{browser: m, ref: ref, name: "visible", live: &target, width: 80, height: 24, ground: &m.ground, triage: &m.triage}
	m.standalone, p.height = true, m.height-2
	m.managed = p
	prefix := tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl}
	x := tea.KeyPressMsg{Code: 'x', Text: "x"}

	m.updateReader(prefix)
	p.latest.Epoch = "new writer"
	m.updateReader(x)
	if m.fold.branch != nil {
		t.Fatal("a stale prefix opened a close dialog")
	}
	p.latest.Epoch = target.Binding.(api.ManagedBinding).Epoch
	m.updateReader(prefix)
	if cmd, handled := m.updateReader(x); !handled || cmd != nil {
		t.Fatal("opening the confirmation must not contact a host")
	}
	d := m.fold.branch
	if d == nil || d.reader != p || d.request.Ref != ref {
		t.Fatal("close preview lost the viewed conversation")
	}
	if m.closing != nil || !strings.Contains(m.View().Content, "close visible on host? [y/n]") {
		t.Fatal("missing immediate named confirmation")
	}
	m.updateReader(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if m.fold.branch != nil || m.closing != nil || m.managed != p {
		t.Fatal("cancel must leave the original reader open")
	}

	m.peers[0].Sessions[0].ManagedCloseUnqualified = true
	m.updateReader(prefix)
	m.updateReader(x)
	if m.fold.branch != nil || m.closing != nil {
		t.Fatal("unqualified writer offered a close confirmation")
	}

	// A shell drawer can be visiting a different session on the same host.
	shell := fleetclient.Reference{Machine: ref.Machine, TmuxID: "$2", PaneID: "%3", IdentityToken: "v1-" + strings.Repeat("1", 32) + ".10.20.2"}
	generation := api.NewUUID()
	shellTarget := api.LiveTarget{Address: api.LiveAddress{Host: ref.Machine, Enrollment: target.Address.Enrollment, Instance: api.InstanceID(api.NewUUID())},
		Binding: api.NewOwnedBinding(shell.Target(), generation)}
	raw, ok := fleetclient.RawTerminalForLive(shellTarget)
	if !ok {
		t.Fatal("invalid shell fixture")
	}
	shell = raw.Reference
	m.peers[0].Sessions = append(m.peers[0].Sessions, fleetclient.ObservedLifecycleLaunch(shellTarget, "shell", "", "").Session)
	p.terminalDrawer = &passageTerminal{mode: "live", choice: shellChoice{target: raw}}
	m.updateReader(prefix)
	m.updateReader(x)
	if d := m.fold.branch; d == nil || d.request.Ref != shell || d.terminal == nil || *d.terminal != p.terminalDrawer.choice.target {
		t.Fatal("closing the drawer targeted its containing conversation")
	}
}

func TestBrowserCloseConfirmsOnlyTheSelectedWriter(t *testing.T) {
	for _, scenario := range []string{"leaf", "descendants", "replacement"} {
		t.Run(scenario, func(t *testing.T) {
			fixture, row, root := closeFixture(t, "laptop")
			m := &fixture
			press := func(k rune) tea.Cmd { return m.onKey(tea.KeyPressMsg{Code: k, Text: string(k)}) }
			if cmd := press('x'); cmd != nil || m.fold.branch == nil {
				t.Fatal("x must open the confirmation locally")
			}
			if cmd := press('n'); cmd != nil || m.fold.branch != nil {
				t.Fatal("n must leave the session alone")
			}
			press('x')
			d := m.fold.branch
			if press('y') == nil || !m.busy || m.closing != d || press('y') != nil {
				t.Fatal("one yes must submit the selected session once")
			}
			switch scenario {
			case "leaf":
				effect := &api.CloseEffect{Phase: "closed", Terminal: "closed"}
				m.onExactClose(exactCloseMsg{dialog: d, result: api.LifecycleCloseResult{Phase: "closed", Effect: effect}})
				if m.closing != nil || len(d.lifecycle.confirmed) != 1 || d.lifecycle.confirmed[0] != root {
					t.Fatal("one yes must close only its exact leaf")
				}
			case "descendants":
				child := root
				child.Address.Instance = api.InstanceID(api.NewUUID())
				child.Binding = api.ManagedBinding{Conversation: api.NewUUID(), Account: api.BoundSubscriber(strings.Repeat("3", 64)), Epoch: api.NewUUID()}
				m.peers[0].Sessions[0].Name = row.Session.Name
				plan := &api.ClosePlan{ID: d.lifecycle.key.ID, Members: []api.CloseMember{{Target: root, Name: row.Session.Name}, {Target: child, Name: "child"}}}
				if cmd := m.onExactClose(exactCloseMsg{dialog: d, result: api.LifecycleCloseResult{Phase: "needs_confirmation", Plan: plan}}); cmd != nil || m.busy || m.fold.branch != d {
					t.Fatal("the first yes must not close a descendant")
				}
				q := m.actionStatus().(statusQuestion)
				if q.text != "close all 2 sessions?" || q.yes != "enter" || !strings.Contains(m.render(d.lines(6, 80)), "child on laptop") {
					t.Fatal("the second confirmation must name the additional target")
				}
				if press('y') != nil || m.busy || m.fold.branch != d {
					t.Fatal("a held y must not confirm the expanded scope")
				}
				if m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter}) == nil || m.closing != d {
					t.Fatal("enter must submit the named branch")
				}
			case "replacement":
				replacement := root
				binding := replacement.Binding.(api.ManagedBinding)
				binding.Epoch = api.NewUUID()
				replacement.Binding = binding
				plan := &api.ClosePlan{ID: d.lifecycle.key.ID, Members: []api.CloseMember{{Target: replacement}, {Target: root}}}
				if cmd := m.onExactClose(exactCloseMsg{dialog: d, result: api.LifecycleCloseResult{Phase: "needs_confirmation", Plan: plan}}); cmd != nil || m.busy || m.fold.branch != nil {
					t.Fatal("a replacement writer must leave only an inline failure")
				}
			}
		})
	}
}

func TestCloseFailureRetainsKnownEffects(t *testing.T) {
	report := fleetclient.CloseReport{Targets: []fleetclient.CloseOutcome{{Terminal: "closed", Interrupt: "unknown"}}}
	if got := closeFailure(report, fleetclient.Request{Operation: "close"}, "atlas"); got != "session closed · interrupt unconfirmed" {
		t.Fatalf("unexpected close outcome %q", got)
	}
}

func TestCloseReceiptOutlivesItsReader(t *testing.T) {
	m := model{ctx: t.Context(), client: &fleetclient.Client{}, cursor: -1}
	ref := fleetclient.Reference{Machine: "host", ConversationID: api.NewUUID()}
	target := fleetclient.CloseTarget{Ref: ref, Name: "atlas", Label: "laptop", Managed: api.PeerForeground{Provider: "Codex", PID: 123, StartIdentity: "one"}}
	original := &branchDialog{request: fleetclient.Request{Operation: "close", Ref: ref}, name: target.Name, actor: target.Managed, reader: &passageView{}, operation: m.status.begin(), phase: closeSending}
	newer := m.status.begin()
	m.status.finish(newer, statusReceipt{"copied"})
	msg := branchClosedMsg{original, fleetclient.CloseReport{Targets: []fleetclient.CloseOutcome{{CloseTarget: target, Terminal: "unknown"}}, Failure: &fleetclient.Failure{Code: "unavailable", Dispatch: "unknown"}}}
	m.onBranchClosed(msg)
	m.onBranchClosed(msg)
	if m.status.result() != (statusReceipt{"copied"}) || len(m.closeIssues()) != 1 {
		t.Fatal("an old or repeated receipt overwrote the current result or duplicated an issue")
	}
	m.status.begin()
	if len(m.closeIssues()) != 1 {
		t.Fatal("clearing a result discarded outstanding uncertainty")
	}
	peer := fleetclient.Peer{Machine: ref.Machine, OK: true, TerminalUnavailable: true}
	m.reconcileCloses(peer)
	peer.TerminalUnavailable = false
	peer.Sessions = []fleetclient.Session{{Ref: fleetclient.Ref{Reference: ref}, Open: api.SessionOpen{Kind: "managed"}, Agent: &fleetclient.Agent{Provider: "Codex", PID: 124, StartIdentity: "two"}}}
	m.reconcileCloses(peer)
	if len(m.closeIssues()) != 1 {
		t.Fatal("partial inventory or a replacement writer resolved the original target")
	}
	peer.Sessions[0].Agent.PID, peer.Sessions[0].Agent.StartIdentity = 123, "one"
	m.reconcileCloses(peer)
	if len(m.closeIssues()) != 1 {
		t.Fatal("a still-live target could disappear after this inventory")
	}
	peer.Sessions = nil
	m.reconcileCloses(peer)
	m.onBranchClosed(msg)
	if len(m.closeIssues()) != 0 {
		t.Fatal("verified issue survived or duplicate receipt reopened it")
	}

	attempt := &branchDialog{reader: original.reader, operation: m.status.begin(), name: "atlas", phase: closeSending}
	m.onBranchClosed(branchClosedMsg{attempt, fleetclient.CloseReport{Targets: []fleetclient.CloseOutcome{{CloseTarget: target, Terminal: "closed"}}}})
	if m.status.result() != nil || len(m.closeIssues()) != 0 {
		t.Fatalf("successful close left window feedback: %#v", m.status.result())
	}
}

func TestCloseStatusScopeAndFit(t *testing.T) {
	m, row, live := closeFixture(t, "macbook")
	m.width, m.height, m.cursor = 24, 9, -1
	target := fleetclient.CloseTarget{Ref: row.Session.Ref.Reference, Name: "atlas", Label: "macbook"}
	other := target
	other.Name = "other"
	other.Ref.ConversationID = api.NewUUID()
	d := m.openCloseTarget(target.Ref, target.Name, target.Label, target.Managed, nil)
	if m.statusPresentation().questionFits {
		t.Fatal("clipped subject was confirmable")
	}
	for _, k := range m.branchKeys() {
		if k.show == "y" && k.refusal(&m) == "" {
			t.Fatal("resize permitted invisible yes")
		}
	}
	m.cancelBranch()
	m.width = 80
	d = m.openCloseTarget(target.Ref, target.Name, target.Label, target.Managed, nil)
	d.phase, m.closing, m.busy = closeSending, d, true
	m.leaveClose()
	plan := &api.ClosePlan{ID: d.lifecycle.key.ID, Members: []api.CloseMember{{Target: live}, {Target: live}}}
	if cmd := m.onExactClose(exactCloseMsg{dialog: d, result: api.LifecycleCloseResult{Phase: "needs_confirmation", Plan: plan}}); cmd != nil || m.fold.branch != nil || d.phase != closeSettled {
		t.Fatal("a widened proposal survived leaving its view")
	}
	d = m.openCloseTarget(target.Ref, target.Name, target.Label, target.Managed, nil)
	d.phase, m.closing, m.busy = closeSending, d, true
	m.leaveClose()
	effect := &api.CloseEffect{Phase: "closed", Terminal: "closed"}
	m.onExactClose(exactCloseMsg{dialog: d, result: api.LifecycleCloseResult{Phase: "closed", Effect: effect}})
	if !slices.Contains(d.lifecycle.confirmed, live) {
		t.Fatal("leaving the view suppressed an already authorized leaf")
	}
	d.phase, d.plan = closeAskAll, &fleetclient.ClosePlan{Targets: []fleetclient.CloseTarget{other, target}}
	_, named, _ := d.body(1, 4)
	if named {
		t.Fatal("one wrapped fragment concealed the full branch target")
	}
}

func TestPartialCloseRetainsOnlyUnconfirmedWriter(t *testing.T) {
	m := model{ctx: t.Context(), client: &fleetclient.Client{}, cursor: -1}
	sibling := fleetclient.CloseTarget{Name: "first", Ref: fleetclient.Reference{Machine: "host", ConversationID: api.NewUUID()}, Managed: api.PeerForeground{Provider: "Codex", PID: 1, StartIdentity: "first"}}
	target := fleetclient.CloseTarget{Name: "atlas", Ref: fleetclient.Reference{Machine: "host", ConversationID: api.NewUUID()}, Managed: api.PeerForeground{Provider: "Codex", PID: 2, StartIdentity: "second"}}
	third := fleetclient.CloseTarget{Name: "third", Ref: fleetclient.Reference{Machine: "host", ConversationID: api.NewUUID()}}
	batch := fleetclient.CloseReport{Failure: &fleetclient.Failure{Code: "ManagedWriterExitUnconfirmed", Dispatch: "unknown"}, Targets: []fleetclient.CloseOutcome{{CloseTarget: sibling, Terminal: "closed"}, {CloseTarget: target, Terminal: "closed"}, {CloseTarget: third, Terminal: "remaining", Attempt: "skipped"}}}
	one := &branchDialog{operation: m.status.begin(), phase: closeSending, name: "atlas"}
	m.onBranchClosed(branchClosedMsg{one, batch})
	if m.status.result() != nil || len(m.unresolvedCloses) != 1 || m.unresolvedCloses[0].target.Ref != target.Ref {
		t.Fatal("wrong partial result or another target inherited the last writer's uncertainty")
	}
	m.reconcileCloses(fleetclient.Peer{Machine: "host", OK: true})
	if len(m.unresolvedCloses) != 1 {
		t.Fatal("missing terminal cannot establish writer exit")
	}
	two := &branchDialog{operation: m.status.begin(), phase: closeSending, name: "atlas"}
	m.onBranchClosed(branchClosedMsg{two, fleetclient.CloseReport{Targets: []fleetclient.CloseOutcome{{CloseTarget: target, Terminal: "closed"}}}})
	if len(m.unresolvedCloses) != 0 {
		t.Fatal("later confirmed close did not settle the exact writer")
	}
}
