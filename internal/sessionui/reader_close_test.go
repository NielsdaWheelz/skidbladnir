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
		LifecycleAuthority: &api.LaunchHostCapabilities{HostCapabilities: api.HostCapabilities{Host: host, Enrollment: enrollment, StoreIncarnation: api.StoreIncarnation(api.NewUUID())}}}
	return model{ctx: t.Context(), client: &fleetclient.Client{}, width: 80, height: 24,
		peers: []fleetclient.Peer{peer}, rows: []browserRow{sessionBrowserRow(&row)}}, row, target
}

func TestCloseChordTargetsTheVisibleReader(t *testing.T) {
	fixture, row, target := closeFixture(t, "host")
	m := &fixture
	ref := row.Session.Ref.Reference
	p := &passageView{browser: m, ref: ref, name: "visible", live: &target, width: 80, height: 24, ground: &m.ground, triage: &m.triage}
	m.standalone, p.height = true, m.height-3
	m.tenant = p
	// Reserve the tty owner. This test inspects the dialog handed to it.
	m.closeInput = &branchDialog{}
	prefix := tea.KeyPressMsg{Code: ']', Mod: tea.ModCtrl}
	x := tea.KeyPressMsg{Code: 'x', Text: "x"}

	m.updatePaneInput(prefix)
	p.latest.Epoch = "new writer"
	if _, handled := m.updatePaneInput(x); !handled || m.fold.branch != nil {
		t.Fatal("a stale suffix reached the new writer")
	}
	p.latest.Epoch = target.Binding.(api.ManagedBinding).Epoch
	m.updatePaneInput(prefix)
	m.updatePaneInput(x)
	d := m.fold.branch
	if d == nil || d.reader != p || d.request.Ref != ref || d.lifecycle.target != target || m.closing != nil {
		t.Fatal("preview lost the viewed conversation")
	}
	m.cancelBranch()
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
	m.updatePaneInput(prefix)
	m.updatePaneInput(x)
	if d := m.fold.branch; d == nil || d.request.Ref != shell || d.terminal == nil || *d.terminal != p.terminalDrawer.choice.target || !d.here(m) || p.terminalDrawer.mode != "live" {
		t.Fatal("closing the drawer targeted its containing conversation")
	}
}

func TestReaderShortcutKeepsTheVisitAndHistoryDistinct(t *testing.T) {
	m := &model{}
	p := &passageView{browser: m, previous: &passageHistory{reader: &passageView{}}}
	p.leave = func() tea.Msg { return passageLeave{p} }
	m.tenant = p
	prefix := tea.KeyPressMsg{Code: ']', Mod: tea.ModCtrl}
	suffix := func(key rune) tea.Cmd {
		t.Helper()
		cmd, handled := m.updatePaneInput(tea.KeyPressMsg{Code: key, Text: string(key)})
		if !handled {
			t.Fatalf("suffix %q escaped to the editor", key)
		}
		return cmd
	}
	m.updatePaneInput(prefix)
	if back := suffix('b')(); back != (passageBack{p, p.previous}) {
		t.Fatalf("back returned %#v", back)
	}
	m.updatePaneInput(prefix)
	if leave := suffix('d')(); leave != (passageLeave{p}) {
		t.Fatalf("detach returned %#v", leave)
	}
	m.updatePaneInput(prefix)
	p.previous = nil
	if cmd := suffix('d'); cmd != nil {
		t.Fatal("a different history entry accepted an old prefix")
	}
	m.updatePaneInput(prefix)
	if _, handled := m.updatePaneInput(tea.PasteMsg{Content: "x"}); handled || m.shortcutOrigin != nil {
		t.Fatal("marked paste must return to the working editor")
	}
	if _, handled := m.updatePaneInput(tea.KeyPressMsg{Code: 'x', Text: "x"}); handled {
		t.Fatal("bare x must reach the editor")
	}
}

func TestBrowserCloseConfirmsOnlyTheSelectedWriter(t *testing.T) {
	m, row, root := closeFixture(t, "laptop")
	d := m.openCloseTarget(row.Session.Ref.Reference, "atlas", "laptop", nil, nil)
	if d == nil || d.lifecycle.target != root {
		t.Fatal("list close must bind the exact selected writer")
	}
	cmd, handled := m.updateReader(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if cmd != nil || handled && m.closing != nil || m.busy {
		t.Fatal("an ordinary decoded y must not submit a close")
	}
	child := root
	child.Address.Instance = api.InstanceID(api.NewUUID())
	plan := &api.ClosePlan{Members: []api.CloseMember{{Target: root, Name: "atlas"}, {Target: child, Name: "atlas"}}}
	view := describeClose(plan, map[string]string{root.Address.Host: "laptop"})
	if view.title != "close atlas and its descendant?" ||
		!strings.Contains(view.members[0], string(root.Address.Instance)) ||
		!strings.Contains(view.members[1], string(child.Address.Instance)) {
		t.Fatal("the question must disambiguate identical names")
	}
	if got := closeConsequence(plan); !strings.Contains(got, "unfinished work may be lost") || !strings.Contains(got, "another program may stop") {
		t.Fatalf("the review lost the managed close consequences: %s", got)
	}
	m.cancelBranch()
	if m.fold.branch != nil || m.closing != nil {
		t.Fatal("cancel must discard the inert question")
	}
}

func closeReceipt(d *branchDialog, target api.LiveTarget, phase api.ClosePhase, proof *api.CloseEffect) exactCloseMsg {
	inc := d.lifecycle.key.Incarnation
	if d.lifecycle.plan == nil {
		d.lifecycle.plan = &api.ClosePlan{ID: api.NewUUID(), Members: []api.CloseMember{{Target: target, Incarnation: inc, Mode: "managed"}}}
	}
	p := d.lifecycle.plan
	p.Digest, _ = p.ScopeDigest()
	a := api.CloseAttempt{Root: target.Address, ID: d.lifecycle.key.ID, Plan: api.OperationKey{Incarnation: inc, ID: p.ID}, Digest: p.Digest}
	m := api.MemberReceipt{Participant: api.CloseParticipant{Attempt: a, Instance: target.Address.Instance, Incarnation: inc}, Phase: api.CloseMemberPhase(proof.Phase), Effect: proof}
	return checkedCloseMessage(d, api.LifecycleCloseResult{Root: target.Address, Phase: phase, Attempt: &a, Members: []api.MemberReceipt{m}})
}

func checkedCloseMessage(d *branchDialog, result api.LifecycleCloseResult) exactCloseMsg {
	w := d.lifecycle
	receipt, err := (fleetclient.CloseSelection{Target: w.target, Key: w.key, Plan: w.plan}).CheckReceipt(result)
	return exactCloseMsg{dialog: d, receipt: receipt, err: err}
}

func TestCloseReceiptOutlivesItsReader(t *testing.T) {
	m, row, live := closeFixture(t, "laptop")
	d := m.openCloseTarget(row.Session.Ref.Reference, "atlas", "laptop", nil, nil)
	d.phase = closeSending
	newer := m.status.begin()
	m.status.finish(newer, statusReceipt{"copied"})
	partial := &api.CloseEffect{Phase: "unresolved", Terminal: "outer_closed", Reason: "conversation_exit_unconfirmed"}
	msg := closeReceipt(d, live, api.CloseUnresolved, partial)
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
	m.onExactClose(closeReceipt(d, live, api.CloseClosed, proof))
	if len(m.closeIssues()) != 0 || len(m.peers[0].Sessions) != 0 {
		t.Fatal("verified issue survived, or receipt did not remove the exact writer")
	}
}

func TestCloseStatusScopeAndFit(t *testing.T) {
	m, row, live := closeFixture(t, "macbook")
	m.width, m.height, m.cursor = 24, 9, -1
	open := func() *branchDialog {
		return m.openCloseTarget(row.Session.Ref.Reference, "atlas", "macbook", nil, nil)
	}
	d := open()
	if m.statusPresentation().questionFits {
		t.Fatal("browsing chrome is not allowed to confirm a close")
	}
	m.leaveClose()
	if d.phase != closeSettled || m.fold.branch != nil {
		t.Fatal("leaving must retire an unsubmitted question")
	}
	d = open()
	d.phase, m.closing, m.busy = closeSending, d, true
	m.leaveClose()
	effect := &api.CloseEffect{Phase: "closed", Terminal: "closed", Writer: "provider_released", ExitProof: "fixture-exit"}
	m.onExactClose(closeReceipt(d, live, api.CloseClosed, effect))
	if !slices.Contains(d.lifecycle.confirmed, live) {
		t.Fatal("leaving the view suppressed an already authorized leaf")
	}
}

func TestPartialCloseRetainsOnlyUnconfirmedWriter(t *testing.T) {
	m, row, root := closeFixture(t, "laptop")
	d := m.openCloseTarget(row.Session.Ref.Reference, "atlas", "laptop", nil, nil)
	inc := d.lifecycle.key.Incarnation
	planKey := api.OperationKey{Incarnation: inc, ID: api.NewUUID()}
	child := root
	child.Address.Instance = api.InstanceID(api.NewUUID())
	d.lifecycle.plan = &api.ClosePlan{ID: planKey.ID, Members: []api.CloseMember{
		{Target: root, Incarnation: inc, Mode: "managed", Children: []api.LiveTarget{child}}, {Target: child, Incarnation: inc, Mode: "managed"},
	}}
	d.lifecycle.plan.Digest, _ = d.lifecycle.plan.ScopeDigest()
	a := api.CloseAttempt{Root: root.Address, ID: d.lifecycle.key.ID, Plan: planKey, Digest: d.lifecycle.plan.Digest}
	d.phase = closeSending
	proof := &api.CloseEffect{Phase: "closed", Terminal: "closed", Writer: "provider_released", ExitProof: "fixture-exit"}
	m.onExactClose(checkedCloseMessage(d, api.LifecycleCloseResult{Root: root.Address, Phase: "unresolved", Attempt: &a,
		Members: []api.MemberReceipt{{Participant: api.CloseParticipant{Attempt: a, Instance: child.Address.Instance, Incarnation: inc}, Phase: "closed", Effect: proof}}}))
	if !slices.Equal(d.lifecycle.confirmed, []api.LiveTarget{child}) || len(m.closeIssues()) != 1 || len(m.peers[0].Sessions) != 1 {
		t.Fatal("closed child must not settle unresolved root")
	}
}
