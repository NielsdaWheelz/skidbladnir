package sessionui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
)

type closePhase uint8

const (
	closeAskOne closePhase = iota
	closeChecking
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
	plan        *fleetclient.ClosePlan
	offset      int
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
	row := m.selectedEntry()
	var terminal *fleetclient.RawTerminalTarget
	if row.key.id != "" && row.key.ref.Generation == "" {
		terminal = &fleetclient.RawTerminalTarget{Reference: row.key.ref, Generation: row.key.id}
	}
	if d := m.openCloseTarget(row.key.ref, row.owner.Session.Name, row.owner.Label, row.key.actor, terminal); d != nil {
		d.source = row.key
	}
	return nil
}

func (m *model) openCloseTarget(ref fleetclient.Reference, name, label string, actor api.PeerForeground, terminal *fleetclient.RawTerminalTarget) *branchDialog {
	if m.closing != nil {
		m.fail("a close is still pending")
		return nil
	}
	if m.busy || m.fold.branch != nil {
		return nil
	}
	d := &branchDialog{operation: m.status.begin(), request: fleetclient.Request{Operation: "close", Ref: ref}, name: name, label: label, actor: actor, terminal: terminal, reader: m.managed}
	if err := m.bindCloseSelection(d); err != nil {
		m.fail(err.Error())
		return nil
	}
	m.fold = fold{kind: foldBranch, branch: d}
	return d
}

func (m *model) onPreview(msg branchPreviewMsg) tea.Cmd {
	d := msg.dialog
	if d.phase != closeChecking {
		return nil
	}
	if msg.failure == nil && len(msg.plan.Targets) == 0 {
		msg.failure = fleetclient.Failed("BranchChanged", "not_sent").Error
	}
	if msg.failure == nil {
		root := msg.plan.Targets[len(msg.plan.Targets)-1]
		if root.Managed != d.actor || !root.Ref.SessionEqual(d.request.Ref) || d.terminal == nil && root.Ref != d.request.Ref {
			msg.failure = fleetclient.Failed("TerminalTargetChanged", "not_sent").Error
		}
	}
	if msg.failure != nil {
		failure := *msg.failure
		failure.Dispatch = "not_sent" // preview only reads
		return m.onBranchClosed(branchClosedMsg{d, fleetclient.CloseReport{Failure: &failure}})
	}
	d.plan = &msg.plan
	if len(msg.plan.Targets) == 1 {
		return m.dispatchClose(d)
	}
	if m.closing == d {
		m.closing = nil
		if m.fold.branch == d {
			m.busy = false
		}
	}
	if d.here(m) {
		d.phase = closeAskAll
	} else {
		d.phase = closeSettled
		if m.fold.branch == d {
			m.fold = fold{}
		}
	}
	return nil
}

func (d *branchDialog) here(m *model) bool {
	if m.fold.branch != d || m.blurred || !m.ownsStatusKeys() || d.reader != m.managed {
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
	var names []string
	if d.lifecycle != nil && d.lifecycle.plan != nil {
		for i, target := range d.plan.Targets {
			member := d.lifecycle.plan.Members[len(d.lifecycle.plan.Members)-1-i]
			effect := "close terminal"
			switch member.Mode {
			case "interrupt":
				effect = "interrupt and close terminal"
			case "managed":
				effect = "retire writer"
			}
			names = append(names, displaytext.SingleLine(target.Name)+" on "+displaytext.SingleLine(target.Label)+" · "+effect)
		}
	} else {
		_, _, names = fleetview.ClosePreview(d.plan.Targets, d.plan.TerminalOnly)
	}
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
			if !presentStatus(m.actionStatus(), nil, nil, m.statusWidth()).questionFits {
				return "enlarge to confirm"
			}
			return ""
		},
		act: func(m *model) tea.Cmd {
			m.busy = true
			m.closing = d
			if d.lifecycle != nil {
				return m.sendExactClose(d)
			}
			if d.phase == closeAskAll {
				return m.dispatchClose(d)
			}
			d.phase = closeChecking
			client, ctx := m.client, m.ctx
			return func() tea.Msg {
				if d.terminal != nil {
					plan, failure := client.PreviewTerminalClose(ctx, *d.terminal)
					return branchPreviewMsg{d, plan, failure}
				}
				plan, failure := client.PreviewClose(ctx, d.request)
				return branchPreviewMsg{d, plan, failure}
			}
		},
	})
}

func (m *model) dispatchClose(d *branchDialog) tea.Cmd {
	d.phase = closeSending
	if current := m.rail.visit; current != nil && slices.ContainsFunc(d.plan.Targets, func(t fleetclient.CloseTarget) bool { return t.Ref.SessionEqual(current.ref) }) {
		m.rail.closing = &closingVisit{visit: current, proposal: d}
	}
	client, ctx, plan := m.client, m.ctx, *d.plan
	return func() tea.Msg { return branchClosedMsg{d, client.ConfirmClose(ctx, plan)} }
}

func (m *model) cancelBranch() tea.Cmd {
	d := m.fold.branch
	m.leaveClose()
	if d.onCancel != nil {
		return d.onCancel()
	}
	return nil
}

func (m *model) onBranchClosed(msg branchClosedMsg) tea.Cmd {
	d := msg.dialog
	if d.phase != closeSending && d.phase != closeChecking {
		return nil
	}
	d.phase = closeSettled
	if m.closing == d {
		m.closing = nil
		if m.fold.branch == d {
			m.busy = false
		}
	}
	if m.fold.branch == d {
		m.fold = fold{}
	}
	var result statusResult
	if msg.report.Complete() {
		result = statusSuccess{d.name + " closed"}
		if len(msg.report.Targets) > 1 {
			result = statusSuccess{fmt.Sprintf("%d sessions closed", len(msg.report.Targets))}
		}
	} else {
		result = statusFailure{closeFailure(msg.report, d.request, d.name)}
	}
	var writerIssue *fleetclient.CloseOutcome
	if f := msg.report.Failure; f != nil && (f.Code == "ManagedWriterExitUnconfirmed" || f.Code == "ManagedCloseUnconfirmed") {
		// ConfirmClose leaves unattempted targets marked skipped.
		for i := len(msg.report.Targets) - 1; i >= 0; i-- {
			if msg.report.Targets[i].Attempt == "" {
				writerIssue = &msg.report.Targets[i]
				break
			}
		}
	}
	for i := range msg.report.Targets {
		t := &msg.report.Targets[i]
		if t.Terminal == "closed" && t != writerIssue {
			// A correlated success for the same exact actor also resolves a
			// previous ambiguous attempt, including a native writer exit.
			m.unresolvedCloses = slices.DeleteFunc(m.unresolvedCloses, func(issue unresolvedClose) bool {
				return !issue.operation.Valid() && issue.attempt < d.operation && issue.target.Ref == t.Ref && issue.target.Managed == t.Managed && (issue.raw == nil || d.terminal != nil && *issue.raw == *d.terminal)
			})
		}
		if t.Terminal == "unknown" || t == writerIssue {
			exit := t == writerIssue && msg.report.Failure.Code == "ManagedWriterExitUnconfirmed"
			issue := unresolvedClose{attempt: d.operation, target: t.CloseTarget, writerExit: exit}
			if d.lifecycle != nil {
				issue.operation = d.lifecycle.key
			}
			if t.Ref.SessionEqual(d.request.Ref) {
				issue.raw = d.terminal
			}
			m.unresolvedCloses = append(m.unresolvedCloses, issue)
		}
	}
	m.status.finish(d.operation, result)
	m.settleClosingVisit(d, msg.report)
	// A confirmed closure supersedes reads already in flight even across a fleet rejoin.
	affected := map[int]bool{}
	if len(msg.report.Targets) == 0 {
		if index := m.peerIndex(d.request.Ref.Machine); index >= 0 {
			affected[index] = true
		}
	}
	for _, result := range msg.report.Targets {
		index := m.peerIndex(result.Ref.Machine)
		if index < 0 {
			continue
		}
		affected[index] = true
		if result.Terminal == "closed" {
			peer := &m.peers[index]
			peer.Sessions = slices.DeleteFunc(peer.Sessions, func(s fleetclient.Session) bool {
				if d.lifecycle != nil {
					return len(s.LiveTargets) > 0 && !slices.ContainsFunc(s.LiveTargets, func(t api.LiveTarget) bool { return !slices.Contains(d.lifecycle.confirmed, t) })
				}
				row := peer.Row(s)
				return s.Ref.Reference == result.Ref && sessionBrowserRow(&row).key.actor == result.Managed && (d.terminal == nil || !result.Ref.SessionEqual(d.request.Ref) || s.HasTerminal(*d.terminal))
			})
		}
	}
	m.rebuild()
	var reads []tea.Cmd
	if p := d.reader; p != nil && p == m.managed {
		if slices.ContainsFunc(msg.report.Targets, func(t fleetclient.CloseOutcome) bool {
			if d.lifecycle != nil {
				return p.live != nil && slices.Contains(d.lifecycle.confirmed, *p.live)
			}
			return t.Terminal == "closed" && t.Ref.SessionEqual(p.ref) && t.Managed == p.tabWriter
		}) {
			reads = append(reads, p.detach())
		}
	}
	if d.lifecycle != nil {
		return tea.Batch(reads...)
	}
	for index := range affected {
		reads = append(reads, m.refreshMutation(index))
	}
	return tea.Batch(reads...)
}

func closeFailure(report fleetclient.CloseReport, request fleetclient.Request, name string) string {
	var parts []string
	closed, interruptedUnknown := 0, false
	for _, target := range report.Targets {
		if target.Terminal == "closed" {
			closed++
			if target.WillInterrupt(report.TerminalOnly) && target.Interrupt != "written" {
				interruptedUnknown = true
			}
		}
	}
	if closed > 0 && closed < len(report.Targets) {
		return fmt.Sprintf("%d of %d sessions closed", closed, len(report.Targets))
	} else if closed == 1 && (report.Failure == nil || report.Failure.Code != "ManagedWriterExitUnconfirmed") {
		parts = append(parts, "session closed")
	} else if closed > 1 {
		parts = append(parts, fmt.Sprintf("%d sessions closed", closed))
	}
	if interruptedUnknown {
		parts = append(parts, "interrupt unconfirmed")
	}
	if f := report.Failure; f != nil {
		switch f.Code {
		case "unavailable", "inventory_incomplete", "machine_unknown":
			reason := "machine unavailable"
			if f.Dispatch == "unknown" {
				return "close unconfirmed for " + name
			}
			parts = append(parts, reason)
		case "BranchChanged", "SessionIdentityMismatch", "TerminalTargetChanged":
			parts = append(parts, "session changed")
		case "ManagedCloseBlocked":
			parts = append(parts, cmp.Or(f.Message, "agent isn’t ready to stop"))
		case "BranchPending", "BranchUnresolved":
			parts = append(parts, "couldn’t verify which sessions would close")
		default:
			parts = append(parts, fleetview.ErrorMessage(*f, request))
		}
	} else if len(report.Targets) != closed {
		parts = append(parts, "close unconfirmed for "+name)
	}
	if report.CleanupFailure != nil {
		parts = append(parts, "parent link cleanup unconfirmed")
	}
	if len(report.FenceFailures) != 0 {
		parts = append(parts, "close lock release unconfirmed")
	}
	if len(parts) == 0 {
		return "close unconfirmed for " + name
	}
	return strings.Join(parts, " · ")
}
