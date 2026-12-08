package sessionui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func TestCloseChordTargetsTheVisibleReader(t *testing.T) {
	ref := fleetclient.Reference{Machine: "host", ConversationID: api.NewUUID()}
	m := &model{ctx: t.Context(), cursor: -1, width: 80, height: 24}
	p := &passageView{browser: m, ref: ref, name: "visible", width: 80, height: 24, ground: &m.ground, triage: &m.triage}
	m.managed = p
	prefix := tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl}
	x := tea.KeyPressMsg{Code: 'x', Text: "x"}

	m.updateReader(prefix)
	p.latest.Epoch = "new writer"
	m.updateReader(x)
	if m.fold.branch != nil {
		t.Fatal("a stale prefix opened a close dialog")
	}
	m.updateReader(prefix)
	if cmd, handled := m.updateReader(x); !handled || cmd != nil {
		t.Fatal("opening the confirmation must not contact a host")
	}
	d := m.fold.branch
	if d == nil || d.reader != p || d.request.Ref != ref {
		t.Fatal("close preview lost the viewed conversation")
	}
	if m.closing != nil || !strings.Contains(p.View().Content, "close visible on host? [y/n]") {
		t.Fatal("missing immediate named confirmation")
	}
	m.updateReader(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if m.fold.branch != nil || m.closing != nil || m.managed != p {
		t.Fatal("cancel must leave the original reader open")
	}

	m.peers = []fleetclient.Peer{{Machine: ref.Machine, Sessions: []fleetclient.Session{{
		Ref: fleetclient.Ref{Reference: ref}, ManagedCloseUnqualified: true,
	}}}}
	m.updateReader(prefix)
	m.updateReader(x)
	if m.fold.branch != nil || m.closing != nil {
		t.Fatal("unqualified writer offered a close confirmation")
	}

	// A shell drawer can be visiting a different session on the same host.
	shell := fleetclient.Reference{Machine: ref.Machine, TmuxID: "$2", PaneID: "%3"}
	p.terminalDrawer = &passageTerminal{mode: "live", choice: shellChoice{target: fleetclient.RawTerminalTarget{Reference: shell, Generation: api.NewUUID()}}}
	m.updateReader(prefix)
	m.updateReader(x)
	if d := m.fold.branch; d == nil || d.request.Ref != shell || d.terminal == nil || *d.terminal != p.terminalDrawer.choice.target {
		t.Fatal("closing the drawer targeted its containing conversation")
	}
}

func TestBrowserCloseConfirmsOnlyTheSelectedWriter(t *testing.T) {
	ref := fleetclient.Reference{Machine: "host", ConversationID: api.NewUUID()}
	row := fleetclient.Row{Label: "laptop", Available: true, Session: fleetclient.Session{
		Ref: fleetclient.Ref{Reference: ref}, Name: "selected", Open: api.SessionOpen{Kind: "managed"},
		Agent: &fleetclient.Agent{Provider: "Codex", PID: 1234, StartIdentity: "first"},
	}}
	root := fleetclient.CloseTarget{Ref: ref, Name: row.Session.Name, Label: row.Label, Managed: sessionBrowserRow(&row).key.actor}
	for _, scenario := range []string{"leaf", "descendants", "replacement"} {
		t.Run(scenario, func(t *testing.T) {
			m := &model{ctx: t.Context(), client: &fleetclient.Client{}, width: 80, height: 24, rows: []browserRow{sessionBrowserRow(&row)}}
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
			plan := fleetclient.ClosePlan{Targets: []fleetclient.CloseTarget{root}}
			switch scenario {
			case "leaf":
				if cmd := m.onPreview(branchPreviewMsg{dialog: d, plan: plan}); cmd == nil || m.closing != d {
					t.Fatal("one yes must close a leaf without another question")
				}
			case "descendants":
				child := fleetclient.CloseTarget{Ref: fleetclient.Reference{Machine: "server", ConversationID: api.NewUUID()}, Name: "child", Label: "server"}
				plan.Targets = []fleetclient.CloseTarget{child, root}
				if cmd := m.onPreview(branchPreviewMsg{dialog: d, plan: plan}); cmd != nil || m.busy || m.fold.branch != d {
					t.Fatal("the first yes must not close a descendant")
				}
				q := m.actionStatus().(statusQuestion)
				if q.text != "close all 2 sessions?" || q.yes != "enter" || !strings.Contains(m.render(d.lines(6, 80)), "child on server") {
					t.Fatal("the second confirmation must name the additional target")
				}
				if press('y') != nil || m.busy || m.fold.branch != d {
					t.Fatal("a held y must not confirm the expanded scope")
				}
				if m.onKey(tea.KeyPressMsg{Code: tea.KeyEnter}) == nil || m.closing != d {
					t.Fatal("enter must submit the named branch")
				}
			case "replacement":
				plan.Targets[0].Managed.StartIdentity = "replacement"
				if cmd := m.onPreview(branchPreviewMsg{dialog: d, plan: plan}); cmd != nil || m.busy || m.fold.branch != nil {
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
	target := fleetclient.CloseTarget{Ref: fleetclient.Reference{Machine: "host", ConversationID: api.NewUUID()}, Name: "atlas", Label: "macbook"}
	other := target
	other.Name = "other"
	other.Ref.ConversationID = api.NewUUID()
	m := model{ctx: t.Context(), client: &fleetclient.Client{}, width: 24, height: 9, cursor: -1}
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
	d.phase, m.closing, m.busy = closeChecking, d, true
	m.leaveClose()
	if cmd := m.onPreview(branchPreviewMsg{dialog: d, plan: fleetclient.ClosePlan{Targets: []fleetclient.CloseTarget{other, target}}}); cmd != nil || m.fold.branch != nil || d.phase != closeSettled {
		t.Fatal("a widened proposal survived leaving its view")
	}
	d.phase = closeChecking
	if cmd := m.onPreview(branchPreviewMsg{dialog: d, plan: fleetclient.ClosePlan{Targets: []fleetclient.CloseTarget{target}}}); cmd == nil {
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
