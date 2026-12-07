package sessionui

import (
	"context"
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
)

// A dialog owns one read-only proposal and at most one confirmation of that proposal.
type branchDialog struct {
	request     fleetclient.Request
	name, label string
	plan        *fleetclient.ClosePlan
	offset      int
	cancel      context.CancelFunc
	onCancel    func() tea.Cmd
	reader      *passageView
}

type branchPreviewMsg struct {
	dialog  *branchDialog
	plan    fleetclient.ClosePlan
	failure *fleetclient.Failure
}

type branchClosedMsg struct {
	dialog *branchDialog
	report fleetclient.CloseReport
}

func (m *model) openClose() tea.Cmd {
	row := m.selectedRow()
	return m.openCloseTarget(row.Session.Ref.Reference, row.Session.Name, row.Label, nil)
}

func (m *model) openCloseTarget(ref fleetclient.Reference, name, label string, terminal *fleetclient.RawTerminalTarget) tea.Cmd {
	if m.busy || m.fold.branch != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	d := &branchDialog{request: fleetclient.Request{Operation: "close", Ref: ref}, name: name, label: label, cancel: cancel, reader: m.managed}
	m.fold = fold{kind: foldBranch, branch: d}
	m.inform("")
	client := m.client
	return func() tea.Msg {
		defer cancel()
		if terminal != nil {
			plan, failure := client.PreviewTerminalClose(ctx, *terminal)
			return branchPreviewMsg{d, plan, failure}
		}
		plan, failure := client.PreviewClose(ctx, d.request)
		return branchPreviewMsg{d, plan, failure}
	}
}

func (m *model) onPreview(msg branchPreviewMsg) {
	if m.fold.branch != msg.dialog {
		return
	}
	if msg.failure != nil {
		d := msg.dialog
		m.fold = fold{}
		m.rememberDetail(actionDetail{name: d.name, host: d.label, request: d.request, previewFailure: msg.failure})
		m.rebuild()
		m.feedback = actionCaption{text: "couldn’t check " + d.name + " on " + d.label + " · nothing sent", role: emberRole}
		if d.reader != nil {
			d.reader.notice = d.name + " · " + reviewError(msg.failure)
		}
		return
	}
	root := msg.plan.Targets[len(msg.plan.Targets)-1]
	msg.dialog.name, msg.dialog.label = root.Name, root.Label
	msg.dialog.plan = &msg.plan
}

func (d *branchDialog) text(width int) (header, rows []string) {
	subject := d.name + " on " + d.label
	switch {
	case d.plan == nil:
		header = wrapped("checking what would close with "+subject+"…", width)
	default:
		question, effect, targets := fleetview.ClosePreview(d.plan.Targets, d.plan.TerminalOnly)
		header = append(wrapped(question, width), wrapped(effect, width)...)
		for _, target := range targets {
			rows = append(rows, wrapped(target, width)...)
		}
	}
	return
}

func (d *branchDialog) page(capacity, width int) (header, rows []string, room int, scroll bool) {
	header, rows = d.text(width)
	room = max(0, capacity-len(header))
	scroll = len(rows) > room && room >= 2
	if scroll {
		room--
	}
	return
}

func (d *branchDialog) lines(capacity, width int) []line {
	header, rows, room, scroll := d.page(capacity, width)
	var lines []line
	for _, s := range header {
		lines = append(lines, line{{text: s, role: emberRole, bold: true}})
	}
	at := min(d.offset, max(0, len(rows)-room))
	for _, s := range rows[at:min(len(rows), at+room)] {
		part := span{text: s}
		if d.plan != nil {
			part.preview = d
		}
		lines = append(lines, line{part})
	}
	if scroll {
		lines = append(lines, line{{text: fmt.Sprintf("%d–%d of %d · ↑↓ scroll", at+1, at+room, len(rows)), role: quietRole}})
	}
	return lines
}

func (m *model) scrollBranch(delta int) {
	d := m.fold.branch
	capacity, width := m.branchSpace(d)
	_, rows, room, _ := d.page(capacity, width)
	if room > 0 {
		last := max(0, len(rows)-room)
		d.offset = min(max(0, min(d.offset, last)+delta), last)
	}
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
		{keys: []string{"esc", "n", "q"}, show: "esc", label: "cancel", keep: true, act: (*model).cancelBranch},
		{keys: []string{"up", "k"}, act: func(m *model) tea.Cmd { m.scrollBranch(-1); return nil }},
		{keys: []string{"down", "j"}, act: func(m *model) tea.Cmd { m.scrollBranch(1); return nil }},
	}
	if d.plan == nil {
		return append(keys, key{keys: []string{"enter", "y"}, act: func(*model) tea.Cmd { return nil }})
	}
	return append(keys, key{keys: []string{"enter", "y"}, show: "enter", label: "close", rank: 1,
		can: func(m *model) string {
			capacity, width := m.branchSpace(d)
			header, _ := d.text(width)
			if width < 8 || len(header)+1 > capacity {
				return "window too small to confirm this close."
			}
			return ""
		},
		act: func(m *model) tea.Cmd {
			m.busy = true
			m.closing = d
			if current := m.rail.visit; current != nil && slices.ContainsFunc(d.plan.Targets, func(t fleetclient.CloseTarget) bool { return t.Ref.SessionEqual(current.ref) }) {
				m.rail.closing = &closingVisit{visit: current, proposal: d}
			}
			client, ctx, plan := m.client, m.ctx, *d.plan
			return func() tea.Msg { return branchClosedMsg{d, client.ConfirmClose(ctx, plan)} }
		},
	})
}

func (m *model) cancelBranch() tea.Cmd {
	d := m.fold.branch
	d.cancel()
	m.fold = fold{}
	if d.onCancel != nil {
		return d.onCancel()
	}
	return nil
}

func (m *model) onBranchClosed(msg branchClosedMsg) tea.Cmd {
	d := msg.dialog
	if m.closing != d {
		return nil
	}
	m.closing = nil
	m.busy = false
	if m.fold.branch == d {
		m.fold = fold{}
	}
	if !msg.report.Complete() {
		entry := actionDetail{name: d.name, host: d.label, request: d.request, report: &msg.report}
		m.rememberDetail(entry)
		m.rebuild()
		m.feedback = actionCaption{text: entry.closeSummary(), role: emberRole}
	}
	m.settleClosingVisit(d, msg.report)
	// A confirmed closure supersedes reads already in flight even across a fleet rejoin.
	affected := map[int]bool{}
	for _, result := range msg.report.Targets {
		index := m.peerIndex(result.Ref.Machine)
		if index < 0 {
			continue
		}
		affected[index] = true
		if result.Terminal == "closed" {
			peer := &m.peers[index]
			peer.Sessions = slices.DeleteFunc(peer.Sessions, func(s fleetclient.Session) bool { return s.Ref.SessionEqual(result.Ref) })
		}
	}
	m.rebuild()
	var reads []tea.Cmd
	if p := d.reader; p != nil {
		if msg.report.Complete() {
			if slices.ContainsFunc(msg.report.Targets, func(t fleetclient.CloseOutcome) bool { return t.Ref.SessionEqual(p.ref) }) && p == m.managed {
				reads = append(reads, p.detach())
			} else {
				p.notice = d.name + " closed"
			}
		} else {
			p.notice = m.feedback.text
		}
	}
	for index := range affected {
		reads = append(reads, m.refreshMutation(index))
	}
	return tea.Batch(reads...)
}
