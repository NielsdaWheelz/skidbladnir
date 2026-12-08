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

func closeFixtureReceipt(d *branchDialog, result api.LifecycleCloseResult) exactCloseMsg {
	w := d.lifecycle
	receipt, err := (fleetclient.CloseSelection{Target: w.target, Key: w.key, Plan: w.plan}).CheckReceipt(result)
	return exactCloseMsg{dialog: d, receipt: receipt, err: err}
}

func TestCloseChordTargetsTheVisibleReader(t *testing.T) {
	fixture, row, target := closeFixture(t, "host")
	m := &fixture
	ref := row.Session.Ref.Reference
	p := &passageView{browser: m, ref: ref, name: "visible", live: &target, width: 80, height: 24, ground: &m.ground, triage: &m.triage}
	m.standalone, p.height = true, m.height-2
	m.tenant = p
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
	frame := m.View().Content
	if m.closing != nil || !strings.Contains(frame, "close visible on host? [y/n]") ||
		!strings.Contains(frame, "unfinished work may be lost · codex may stop another program") {
		t.Fatal("missing immediate named confirmation or consequence")
	}
	m.updateReader(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if m.fold.branch != nil || m.closing != nil || m.chat() != p {
		t.Fatal("cancel must leave the original reader open")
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
				effect := &api.CloseEffect{Phase: "closed", Terminal: "closed", Writer: "provider_released", ExitProof: "fixture-exit"}
				m.onExactClose(closeFixtureReceipt(d, api.LifecycleCloseResult{Root: root.Address, Phase: "closed", Effect: effect}))
				if m.closing != nil || len(d.lifecycle.confirmed) != 1 || d.lifecycle.confirmed[0] != root {
					t.Fatal("one yes must close only its exact leaf")
				}
			case "descendants":
				child := root
				child.Address.Instance = api.InstanceID(api.NewUUID())
				child.Binding = api.ManagedBinding{Conversation: api.NewUUID(), Account: api.BoundSubscriber(strings.Repeat("3", 64)), Epoch: api.NewUUID()}
				m.peers[0].Sessions[0].Name = row.Session.Name
				plan := &api.ClosePlan{ID: d.lifecycle.key.ID, Digest: strings.Repeat("1", 64), Members: []api.CloseMember{
					{Target: root, Name: row.Session.Name, Incarnation: d.lifecycle.key.Incarnation},
					{Target: child, Name: "child", Incarnation: d.lifecycle.key.Incarnation},
				}}
				if cmd := m.onExactClose(closeFixtureReceipt(d, api.LifecycleCloseResult{Root: d.lifecycle.target.Address, Phase: "needs_confirmation", Plan: plan})); cmd != nil || m.busy || m.fold.branch != d {
					t.Fatal("the first yes must not close a descendant")
				}
				q := m.actionStatus().(statusQuestion)
				if !strings.HasPrefix(q.text, "close all 2 sessions?") || q.yes != "enter" || !strings.Contains(m.render(d.lines(6, 80)), "child on laptop") {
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
				if cmd := m.onExactClose(closeFixtureReceipt(d, api.LifecycleCloseResult{Root: d.lifecycle.target.Address, Phase: "needs_confirmation", Plan: plan})); cmd != nil || m.busy || m.fold.branch != nil {
					t.Fatal("a replacement writer must leave only an inline failure")
				}
			}
		})
	}
}

func TestCloseReceiptOutlivesItsReader(t *testing.T) {
	m, row, live := closeFixture(t, "laptop")
	d := m.openCloseTarget(row.Session.Ref.Reference, "atlas", "laptop", api.PeerForeground{}, nil, nil)
	d.phase = closeSending
	newer := m.status.begin()
	m.status.finish(newer, statusReceipt{"copied"})
	partial := &api.CloseEffect{Phase: "unresolved", Reason: "conversation_exit_unconfirmed"}
	msg := closeFixtureReceipt(d, api.LifecycleCloseResult{Root: live.Address, Phase: "unresolved", Effect: partial})
	m.onExactClose(msg)
	m.onExactClose(msg)
	if m.status.result() != (statusReceipt{"copied"}) || len(m.closeIssues()) != 1 ||
		!strings.Contains(m.closeIssues()[0].(statusIssue).text, "close unconfirmed") {
		t.Fatal("an old or repeated receipt overwrote the current result or duplicated an issue")
	}
	m.status.begin()
	m.reconcileCloses(fleetclient.Peer{Machine: live.Address.Host, OK: true})
	if len(m.closeIssues()) != 1 {
		t.Fatal("clearing a result or missing inventory discarded outstanding uncertainty")
	}
	_ = m.checkClose(d)
	proof := &api.CloseEffect{Phase: "closed", Terminal: "closed", Writer: "provider_released", ExitProof: "fixture-exit"}
	m.onExactClose(closeFixtureReceipt(d, api.LifecycleCloseResult{Root: live.Address, Phase: "closed", Effect: proof}))
	if len(m.closeIssues()) != 0 || len(m.peers[0].Sessions) != 0 {
		t.Fatal("verified issue survived, or receipt did not remove the exact writer")
	}
}

func TestCloseStatusScopeAndFit(t *testing.T) {
	m, row, live := closeFixture(t, "macbook")
	m.width, m.height, m.cursor = 24, 9, -1
	target := struct {
		Ref         fleetclient.Reference
		Name, Label string
		Managed     api.PeerForeground
	}{Ref: row.Session.Ref.Reference, Name: "atlas", Label: "macbook"}
	other := target
	other.Name = "other"
	other.Ref.ConversationID = api.NewUUID()
	d := m.openCloseTarget(target.Ref, target.Name, target.Label, target.Managed, nil, nil)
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
	d = m.openCloseTarget(target.Ref, target.Name, target.Label, target.Managed, nil, nil)
	d.phase, m.closing, m.busy = closeSending, d, true
	m.leaveClose()
	plan := &api.ClosePlan{ID: d.lifecycle.key.ID, Members: []api.CloseMember{{Target: live}, {Target: live}}}
	if cmd := m.onExactClose(closeFixtureReceipt(d, api.LifecycleCloseResult{Root: d.lifecycle.target.Address, Phase: "needs_confirmation", Plan: plan})); cmd != nil || m.fold.branch != nil || d.phase != closeSettled {
		t.Fatal("a widened proposal survived leaving its view")
	}
	d = m.openCloseTarget(target.Ref, target.Name, target.Label, target.Managed, nil, nil)
	d.phase, m.closing, m.busy = closeSending, d, true
	m.leaveClose()
	effect := &api.CloseEffect{Phase: "closed", Terminal: "closed", Writer: "provider_released", ExitProof: "fixture-exit"}
	m.onExactClose(closeFixtureReceipt(d, api.LifecycleCloseResult{Root: live.Address, Phase: "closed", Effect: effect}))
	if !slices.Contains(d.lifecycle.confirmed, live) {
		t.Fatal("leaving the view suppressed an already authorized leaf")
	}
	d.phase, d.lifecycle.members = closeAskAll, []string{other.Name + " on " + other.Label, target.Name + " on " + target.Label}
	_, named, _ := d.body(1, 4)
	if named {
		t.Fatal("one wrapped fragment concealed the full branch target")
	}
}

func TestPartialCloseRetainsOnlyUnconfirmedWriter(t *testing.T) {
	m, row, root := closeFixture(t, "laptop")
	d := m.openCloseTarget(row.Session.Ref.Reference, "atlas", "laptop", api.PeerForeground{}, nil, nil)
	inc := d.lifecycle.key.Incarnation
	planKey := api.OperationKey{Incarnation: inc, ID: api.NewUUID()}
	child := root
	child.Address.Instance = api.InstanceID(api.NewUUID())
	d.lifecycle.plan = &api.ClosePlan{ID: planKey.ID, Digest: strings.Repeat("1", 64), Members: []api.CloseMember{
		{Target: root, Incarnation: inc}, {Target: child, Incarnation: inc},
	}}
	a := api.CloseAttempt{Root: root.Address, ID: d.lifecycle.key.ID, Plan: planKey, Digest: d.lifecycle.plan.Digest}
	d.phase = closeSending
	proof := &api.CloseEffect{Phase: "closed", Terminal: "closed", Writer: "provider_released", ExitProof: "fixture-exit"}
	m.onExactClose(closeFixtureReceipt(d, api.LifecycleCloseResult{Root: root.Address, Phase: "unresolved", Attempt: &a,
		Members: []api.MemberReceipt{{Participant: api.CloseParticipant{Attempt: a, Instance: child.Address.Instance, Incarnation: inc}, Phase: "closed", Effect: proof}}}))
	if !slices.Equal(d.lifecycle.confirmed, []api.LiveTarget{child}) || len(m.closeIssues()) != 1 || len(m.peers[0].Sessions) != 1 {
		t.Fatal("closed child must not settle unresolved root")
	}
}
