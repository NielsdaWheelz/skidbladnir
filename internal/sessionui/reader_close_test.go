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
		Name: "visible", Slot: &api.RecoverySlotRef{SessionID: api.RecoverySessionID(api.NewUUID()), Revision: 1}, Family: &api.CurrentFamily{}, TerminalStatus: api.UnknownStatus(api.ReasonNativeUnobserved), Open: api.SessionOpen{Kind: "managed"}, LiveTargets: []api.LiveTarget{target},
		Agent: &fleetclient.Agent{Provider: "Codex", PID: 1234, StartIdentity: "first"},
	}}
	peer := fleetclient.Peer{Machine: host, Label: label, OK: true, Sessions: []fleetclient.Session{row.Session},
		LifecycleAuthority: &api.HostAdvertisement{HostIdentity: api.HostIdentity{Host: host, Enrollment: enrollment, StoreIncarnation: api.StoreIncarnation(api.NewUUID())}}}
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
	prefix := tea.KeyPressMsg{Code: ']', Mod: tea.ModCtrl}
	x := tea.KeyPressMsg{Code: 'x', Text: "x"}

	m.updatePaneInput(prefix)
	p.latest.Epoch = "new writer"
	if _, handled := m.updatePaneInput(x); !handled || m.bar != nil {
		t.Fatal("a stale suffix reached the new writer")
	}
	p.latest.Epoch = target.Binding.(api.ManagedBinding).Epoch
	m.updatePaneInput(prefix)
	m.updatePaneInput(x)
	if m.bar == nil || m.bar.origin.(navManaged).reader != p || m.closing != nil {
		t.Fatal("close lost the viewed conversation")
	}
	m.barInput(tea.KeyPressMsg{Code: tea.KeyEscape}, 0)
	if m.bar != nil || m.closing != nil || m.chat() != p || m.listKeys {
		t.Fatal("cancel must return keys to the original reader")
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
	if m.bar == nil || m.bar.origin.(navManaged).drawer != p.terminalDrawer || !strings.Contains(m.bar.check(m).subject, "shell") || p.terminalDrawer.mode != "live" {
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
	if !m.askClose(&row, nil, nil) || m.bar.check(&m).subject != "visible on laptop" {
		t.Fatal("list close must bind the selected writer")
	}
	m.barInput(tea.KeyPressMsg{Code: 'y', Text: "y"}, 0)
	if m.closing != nil || m.bar == nil {
		t.Fatal("y changed the close question")
	}
	child := root
	child.Address.Instance = api.InstanceID(api.NewUUID())
	plan := &api.ClosePlan{Members: []api.CloseMember{{Target: root, Name: "atlas"}, {Target: child, Name: "atlas"}}}
	lines := closeProgress(plan, fleetclient.CloseReceipt{}, map[string]string{root.Address.Host: "laptop"})
	if !strings.Contains(lines[0], string(root.Address.Instance)) || !strings.Contains(lines[1], string(child.Address.Instance)) {
		t.Fatal("the receipt lost its disambiguation")
	}
}

func closeAttemptFixture(t *testing.T, m *model, row fleetclient.Row) *branchDialog {
	t.Helper()
	d := &branchDialog{request: fleetclient.Request{Ref: row.Session.Ref.Reference}, name: "atlas", label: row.Label, operation: m.status.beginWork("closing atlas…")}
	if err := m.bindCloseSelection(d); err != nil {
		t.Fatal(err)
	}
	return d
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
	d := closeAttemptFixture(t, &m, row)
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
	if !m.askClose(&row, nil, nil) {
		t.Fatal("close did not ask")
	}
	m.settleBar()
	if m.barFrame.fits {
		t.Fatal("an elided close cannot confirm")
	}
	m.barInput(tea.KeyPressMsg{Code: tea.KeyEscape}, 0)
	if m.bar != nil {
		t.Fatal("escape kept the question")
	}
	d := closeAttemptFixture(t, &m, row)
	d.phase, m.closing, m.busy = closeSending, d, true
	effect := &api.CloseEffect{Phase: "closed", Terminal: "closed", Writer: "provider_released", ExitProof: "fixture-exit"}
	m.onExactClose(closeReceipt(d, live, api.CloseClosed, effect))
	if !slices.Contains(d.lifecycle.confirmed, live) || m.busy || m.closing != nil {
		t.Fatal("leaving the view suppressed an already authorized leaf")
	}
}

func TestRestoredCloseShowsOutcomeWithoutOriginalStatusSlot(t *testing.T) {
	m, row, live := closeFixture(t, "laptop")
	d := closeAttemptFixture(t, &m, row)
	d.phase, d.operation = closeSending, 0
	m.onExactClose(checkedCloseMessage(d, api.LifecycleCloseResult{Root: live.Address, Phase: api.CloseRefused, Reason: "target_changed"}))
	if got := m.status.result(); got != (statusFailure{"atlas changed · move to it and press x"}) && got != (statusFailure{"atlas changed · press x again"}) {
		t.Fatalf("restored observation did not publish its refusal: %#v", got)
	}
}

func TestCloseMovingFrameCannotGrantQueuedEnter(t *testing.T) {
	m, _, _ := closeFixture(t, "host")
	m.rebuild()
	m.ask(&question{verb: "close", check: func(*model) barFacts { return barFacts{subject: "atlas"} },
		perform: func(*model) tea.Cmd { t.Fatal("a moving frame granted enter"); return nil }})
	m.rail.moving = true
	m.settleBar()
	writeBarFrame(t, &m)
	early := paintedEnter{tea.KeyPressMsg{Code: tea.KeyEnter}, m.navOutput.statusFrame.Load()}
	m.rail.moving = false
	m.settleBar()
	writeBarFrame(t, &m)
	m.Update(early)
	if m.bar == nil || m.bar.said != "enter ignored · not yet shown" {
		t.Fatal("the frame after handoff did not invalidate queued enter")
	}
}

func TestCloseRetiresWhenVisitGoesButRootRemains(t *testing.T) {
	m, _, live := closeFixture(t, "host")
	m.rebuild()
	v := &visit{live: &live, id: "visit", presented: true}
	m.rail.state.Live, m.rail.state.Visit, m.tenant = true, v.id, v
	q := &question{verb: "close", origin: navNative{v}, check: func(*model) barFacts { return barFacts{subject: "atlas"} }}
	m.ask(q)
	m.settleBar()
	if m.bar != q {
		t.Fatal("did not retain question for the live origin")
	}
	m.tenant = nil
	m.rail.state.Live = false
	m.settleBar()
	if m.bar != nil || m.home != nil || len(m.peers[0].Sessions) == 0 {
		t.Fatal("a retired visit retained its close or attempted to return keys")
	}
}

func TestCloseReturnWaitsForFocus(t *testing.T) {
	m := &model{blurred: true, listKeys: true}
	p := &passageView{browser: m}
	m.tenant = p
	origin := m.currentPaneBinding()
	m.home = homePending{origin}
	if cmd, handled := m.closeReturnInput(tea.KeyPressMsg{Code: 'f', Text: "f"}); cmd != nil || !handled || m.home == nil || !m.listKeys {
		t.Fatal("a queued key returned focus while the browser was blurred")
	}
	m.blurred = false
	if cmd, handled := m.closeReturnInput(tea.KeyPressMsg{Code: 'f', Text: "f"}); cmd != nil || !handled || m.home != nil || m.listKeys {
		t.Fatal("a fresh key did not return the original focus")
	}
}

func TestCloseSiblingPaneUsesItsOwnSlot(t *testing.T) {
	m, _, root := closeFixture(t, "host")
	ref := fleetclient.Reference{Machine: root.Address.Host, TmuxID: "$2", IdentityToken: "v1-" + strings.Repeat("1", 32) + ".10.20.2"}
	makePane := func(paneID string) fleetclient.Session {
		ref.PaneID = paneID
		generation := api.NewUUID()
		live := root
		live.Address.Instance = api.InstanceID(api.NewUUID())
		live.Binding = api.NewOwnedBinding(ref.Target(), generation)
		s := fleetclient.ObservedLifecycleLaunch(live, "shared", "", "").Session
		s.Slot = &api.RecoverySlotRef{SessionID: api.RecoverySessionID(api.NewUUID()), Revision: 1}
		s.RawPanes = []api.RawPane{{PaneID: paneID, Generation: generation}}
		return s
	}
	a, b := makePane("%3"), makePane("%4")
	m.peers[0].Sessions = []fleetclient.Session{a, b}
	panes := m.browserPanes(a)
	if len(panes) != 2 || len(m.peers[0].Sessions[0].RawPanes) != 1 {
		t.Fatal("siblings did not share a display without coalescing the inventory")
	}
	raw := b.RawTerminal(panes[1])
	if sibling := m.rowForClose(a.Ref.Reference, &raw); sibling == nil || sibling.Session.Slot != b.Slot || m.onlyClosePane(&raw) {
		t.Fatal("the second pane lost its authority or was treated as the whole session")
	}
}

func TestCloseScopeDeltaRemainsAfterNewerStatus(t *testing.T) {
	m, row, live := closeFixture(t, "host")
	d := closeAttemptFixture(t, &m, row)
	root := api.SessionAddress{Host: live.Address.Host, Enrollment: live.Address.Enrollment, SessionID: row.Session.Slot.SessionID}
	missing, added := root, root
	missing.SessionID, added.SessionID = api.RecoverySessionID(api.NewUUID()), api.RecoverySessionID(api.NewUUID())
	sealed := &api.ClosePlan{Members: []api.CloseMember{{Membership: &api.CloseMembership{Session: root}}, {Membership: &api.CloseMembership{Session: added}}}}
	if got := closeScopeDelta([]api.SessionAddress{root, missing}, sealed); got != "1 added · 1 left out" {
		t.Fatalf("changed scope read %q", got)
	}
	m.receipt("newer status")
	m.finishClose(d, statusReceipt{"close scope changed · 1 added · 1 left out"}, nil)
	if m.status.result() != (statusReceipt{"newer status"}) || len(m.status.late) != 1 || !strings.Contains(m.status.late[0].text, "1 left out") {
		t.Fatal("superseding status erased the exact close delta")
	}
}

func TestPartialCloseRetainsOnlyUnconfirmedWriter(t *testing.T) {
	m, row, root := closeFixture(t, "laptop")
	d := closeAttemptFixture(t, &m, row)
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
