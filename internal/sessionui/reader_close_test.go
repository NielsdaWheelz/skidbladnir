package sessionui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func TestCloseChordTargetsTheVisibleReader(t *testing.T) {
	ref := fleetclient.Reference{Machine: "host", ConversationID: api.NewUUID()}
	m := &model{ctx: t.Context(), cursor: -1}
	p := &passageView{browser: m, ref: ref, name: "visible", width: 80, height: 24}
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
	if cmd, handled := m.updateReader(x); !handled || cmd == nil {
		t.Fatal("missing close preview")
	}
	d := m.fold.branch
	if d == nil || d.reader != p || d.request.Ref != ref {
		t.Fatal("close preview lost the viewed conversation")
	}
	target := fleetclient.CloseTarget{Ref: ref, Name: p.name, Label: "host"}
	m.updateReader(branchPreviewMsg{dialog: d, plan: fleetclient.ClosePlan{Targets: []fleetclient.CloseTarget{target}}})
	if m.closing != nil || !strings.Contains(p.View().Content, "visible on host") {
		t.Fatal("a leaf must present its own confirmation")
	}
	m.updateReader(tea.KeyPressMsg{Code: 'n', Text: "n"})
	if m.fold.branch != nil || m.closing != nil || m.managed != p {
		t.Fatal("cancel must leave the original reader open")
	}

	// A shell drawer can be visiting a different session on the same host.
	shell := fleetclient.Reference{Machine: ref.Machine, TmuxID: "$2", PaneID: "%3"}
	p.terminalDrawer = &passageTerminal{mode: "live", choice: shellChoice{target: fleetclient.RawTerminalTarget{Reference: shell, Generation: api.NewUUID()}}}
	m.updateReader(passageTerminalEvent{view: p, drawer: p.terminalDrawer, err: compositor.ErrCloseRequested})
	if d := m.fold.branch; d == nil || d.request.Ref != shell {
		t.Fatal("closing the drawer targeted its containing conversation")
	}
	m.fold.branch.cancel()
}
