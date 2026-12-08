package sessionui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type closePhase uint8

const (
	closeAskOne closePhase = iota
	closeAskAll
	closeSending
	closeSettled
)

// The first yes covers the selected session. A larger plan needs its own yes.
type branchDialog struct {
	lifecycle   *lifecycleCloseDialog
	phase       closePhase
	operation   statusOperation
	source      browserRowKey
	request     fleetclient.Request
	name, label string
	actor       api.PeerForeground
	terminal    *fleetclient.RawTerminalTarget
	native      *visit
	codex       bool
	offset      int
	onCancel    func() tea.Cmd
	reader      *passageView
}

func (m *model) openClose() tea.Cmd {
	row := m.selectedEntry()
	var terminal *fleetclient.RawTerminalTarget
	if row.key.id != "" && row.key.ref.Generation == "" {
		terminal = &fleetclient.RawTerminalTarget{Reference: row.key.ref, Generation: row.key.id}
	}
	if d := m.openCloseTarget(row.key.ref, row.owner.Session.Name, row.owner.Label, row.key.actor, terminal, nil); d != nil {
		d.source = row.key
	}
	return nil
}

func (m *model) openCloseTarget(ref fleetclient.Reference, name, label string, actor api.PeerForeground, terminal *fleetclient.RawTerminalTarget, reader *passageView) *branchDialog {
	if m.closing != nil {
		m.fail("a close is still pending")
		return nil
	}
	if m.busy || m.fold.branch != nil {
		return nil
	}
	d := &branchDialog{operation: m.status.begin(), request: fleetclient.Request{Operation: "close", Ref: ref}, name: name, label: label, actor: actor, terminal: terminal, reader: reader}
	if err := m.bindCloseSelection(d); err != nil {
		m.fail(err.Error())
		return nil
	}
	if row := m.rowForReference(ref); row != nil {
		d.codex = row.Session.Agent != nil && row.Session.Agent.Provider == "Codex"
	}
	m.fold = fold{kind: foldBranch, branch: d}
	return d
}

func (d *branchDialog) here(m *model) bool {
	if m.fold.branch != d || m.blurred || !m.ownsStatusKeys() || d.reader != nil && d.reader != m.managed {
		return false
	}
	if d.source == (browserRowKey{}) {
		return true
	}
	row := m.selectedEntry()
	return row != nil && row.key == d.source
}

// Render exactly the evidence used to admit enter. Scrolling a wrapped name
// partly offscreen cannot count that fragment as a complete target.
func (d *branchDialog) body(capacity, width int) (lines []line, namedTarget bool, last int) {
	if d.phase != closeAskAll || capacity < 1 || width < 1 {
		return
	}
	names := d.lifecycle.members

	var rows []string
	var ends []int
	for _, name := range names {
		rows = append(rows, wrapped(name, width)...)
		ends = append(ends, len(rows))
	}
	room := capacity
	scroll := len(rows) > room && room > 1
	if scroll {
		room--
	}
	last = max(0, len(rows)-room)
	start := min(d.offset, last)
	end := min(len(rows), start+room)
	for _, row := range rows[start:end] {
		lines = append(lines, line{{text: row, preview: d}})
	}
	begin := 0
	for _, after := range ends {
		if start <= begin && after <= end {
			namedTarget = true
			break
		}
		begin = after
	}
	if scroll {
		lines = append(lines, line{{text: fmt.Sprintf("%d–%d of %d · ↑↓ scroll", start+1, end, len(rows)), role: quietRole}})
	}
	return
}
func (d *branchDialog) lines(capacity, width int) []line {
	lines, _, _ := d.body(capacity, width)
	return lines
}
func (m *model) scrollBranch(delta int) {
	d := m.fold.branch
	_, _, last := d.body(m.branchSpace(d))
	d.offset = max(0, min(last, d.offset+delta))
}

func (m *model) branchSpace(d *branchDialog) (capacity, width int) {
	if p := d.reader; p != nil {
		return max(0, p.height-2), max(1, p.width-1)
	}
	f := m.chrome()
	return m.fold.capacity(f.body), max(0, f.rowWidth-rowNameStart)
}

func (m *model) branchKeys() []key {
	d := m.fold.branch
	keys := []key{
		{keys: []string{"x"}, keep: true, act: func(*model) tea.Cmd { return nil }},
		{keys: []string{"n", "esc", "q"}, show: "n", label: "cancel", keep: true, act: (*model).cancelBranch},
		{keys: []string{"up", "k"}, keepsResult: true, act: func(m *model) tea.Cmd { m.scrollBranch(-1); return nil }},
		{keys: []string{"down", "j"}, keepsResult: true, act: func(m *model) tea.Cmd { m.scrollBranch(1); return nil }},
	}
	confirm := "y"
	if d.phase == closeAskAll {
		// A held y arrives as repeated ordinary keypresses on some terminals.
		confirm = "enter"
		keys = append(keys, key{keys: []string{"y"}, act: func(*model) tea.Cmd { return nil }})
	}
	return append(keys, key{keys: []string{confirm}, show: confirm, label: "close", rank: 1,
		can: func(m *model) string {
			if !m.statusCanConfirm() {
				return "enlarge to confirm"
			}
			return ""
		},
		act: func(m *model) tea.Cmd {
			m.busy, m.closing = true, d
			d.operation = m.status.beginEffect()
			return m.sendExactClose(d)
		},
	})
}

func (m *model) cancelBranch() tea.Cmd {
	d := m.fold.branch
	m.leaveClose()
	if d.onCancel != nil {
		return d.onCancel()
	}
	return nil
}
