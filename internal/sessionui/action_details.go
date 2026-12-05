package sessionui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
)

// Details retain exceptional attempts and local drafts for this browser run.
type actionDetail struct {
	id             uint64
	name, host     string
	request        fleetclient.Request
	previewFailure *fleetclient.Failure
	report         *fleetclient.CloseReport
	draft          *lostDraft
}

func (m *model) rememberDetail(d actionDetail) {
	m.nextDetail++
	d.id = m.nextDetail
	m.history = append(m.history, d)
}

func (d actionDetail) closeSummary() string {
	r := d.report
	closed, remaining, unknown := 0, 0, 0
	for _, t := range r.Targets {
		switch t.Terminal {
		case "closed":
			closed++
		case "remaining":
			remaining++
		case "unknown":
			unknown++
		}
	}
	if r.Failure != nil && r.Failure.Code == "ManagedWriterExitUnconfirmed" {
		return d.name + " · terminal closed, local agent exit unconfirmed"
	}
	if closed > 0 && closed == len(r.Targets) && r.CleanupFailure != nil && r.Failure == nil && len(r.FenceFailures) == 0 {
		return d.name + " closed · former parent cleanup unconfirmed"
	}
	var parts []string
	for _, count := range []struct {
		n     int
		label string
	}{{closed, "closed"}, {remaining, "remaining"}, {unknown, "unknown"}} {
		if count.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", count.n, count.label))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "close could not be confirmed")
	}
	if closed > 0 && closed == len(r.Targets) {
		parts = append(parts, "review close details")
	}
	return d.name + " · " + strings.Join(parts, ", ")
}

func (m *model) historyText() []string {
	d := m.history[m.detailIndex]
	lines := []string{fmt.Sprintf("%d of %d · #%d", len(m.history)-m.detailIndex, len(m.history), d.id)}
	if d.draft != nil {
		s := d.draft
		lines = append(lines, s.field+" for "+s.name+" on "+s.host, s.verdict(m), s.field+"  "+s.text, "session  "+d.request.Ref.Handle())
		if s.field == "parent" {
			lines = append(lines, "selected parent  "+s.selectedLabel)
			if s.selected != nil {
				lines = append(lines, "parent reference  "+s.selected.Handle())
			}
			if s.highlightedLabel != "" {
				lines = append(lines, "highlighted choice  "+s.highlightedLabel)
			}
		}
		return lines
	}
	lines = append(lines, "close · "+d.name+" on "+d.host, "session  "+d.request.Ref.Handle())
	if d.previewFailure != nil {
		if d.request.TerminalOnly {
			lines = append(lines, "close without interrupting")
		} else {
			lines = append(lines, "close sessions")
		}
		lines = append(lines, "couldn’t check what would close · nothing sent", "preview · "+d.previewFailure.Code)
		if d.previewFailure.Message != "" {
			lines = append(lines, d.previewFailure.Message)
		}
		return lines
	}
	r := d.report
	if r.TerminalOnly {
		lines = append(lines, "close without interrupting")
	} else {
		lines = append(lines, "close sessions")
	}
	if r.Failure != nil {
		reason := fleetview.ErrorMessage(*r.Failure, d.request)
		if r.Failure.Dispatch == "unknown" && r.Failure.Code != "ManagedCloseUnconfirmed" && r.Failure.Code != "ManagedWriterExitUnconfirmed" {
			reason = "step unconfirmed · " + r.Failure.Code
		}
		lines = append(lines, "operation · "+reason)
	}
	if r.CleanupFailure != nil {
		lines = append(lines, "former parent cleanup unconfirmed · "+r.CleanupFailure.Code)
	}
	for _, f := range r.FenceFailures {
		lines = append(lines, f.Name+" on "+f.Label+" · close fence release unconfirmed · "+f.Failure.Code)
	}
	for _, t := range r.Targets {
		line := t.Name + " on " + t.Label + " · " + t.Terminal
		switch t.Attempt {
		case "skipped":
			line += " · skipped"
		case "refused":
			line += " · close refused"
		case "not_sent":
			line += " · close not sent"
		}
		if t.WillInterrupt(r.TerminalOnly) {
			line += " · interrupt " + strings.ReplaceAll(t.Interrupt, "_", " ")
		}
		lines = append(lines, line)
	}
	return lines
}

func (m *model) historyWindow(capacity, width int) textWindow {
	return textWindow{rows: wrappedParagraphs(m.historyText(), width), room: capacity}
}

func (m *model) browserReportRows(ref api.SessionRef) []browserRow {
	var rows []browserRow
	for _, d := range slices.Backward(m.history) {
		target := d.request.Ref.SessionRef()
		if ref != (api.SessionRef{}) && target != ref || ref == (api.SessionRef{}) && m.rowIndex(d.request.Ref) >= 0 {
			continue
		}
		title := "view close report"
		if d.draft != nil {
			title = "recover draft"
		}
		rows = append(rows, browserRow{key: browserRowKey{kind: browserReport, id: strconv.FormatUint(d.id, 10)}, title: title, detail: d.name + " on " + d.host, section: "recovery"})
	}
	return rows
}

func (m *model) openBrowserReport(row browserRow) tea.Cmd {
	for i, d := range m.history {
		if row.key.kind == browserReport && row.key.id == strconv.FormatUint(d.id, 10) {
			m.detailIndex, m.detailOffset = i, 0
			m.fold = fold{kind: foldDetails}
			return nil
		}
	}
	m.fail("this report has been dismissed")
	return nil
}

func (m *model) parkedReportKeys() []key {
	keys := []key{
		{keys: []string{"up", "k"}, show: "↑↓", label: "choose report", act: func(m *model) tea.Cmd { m.move(-1); return nil }},
		{keys: []string{"down", "j"}, act: func(m *model) tea.Cmd { m.move(1); return nil }},
	}
	if r := m.selectedEntry(); r != nil && r.key.kind == browserReport {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: r.title, rank: 1, act: func(m *model) tea.Cmd { return m.openBrowserReport(*r) }})
	}
	return keys
}

func (m *model) detailKeys() []key {
	entry := m.history[m.detailIndex]
	keys := []key{
		{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd { m.fold = fold{}; return nil }},
		{keys: []string{"up", "k"}, show: "↑↓", label: "scroll", rank: 3, act: func(m *model) tea.Cmd { m.scrollDetail(-1); return nil }},
		{keys: []string{"down", "j"}, act: func(m *model) tea.Cmd { m.scrollDetail(1); return nil }},
	}
	if m.detailIndex < len(m.history)-1 {
		keys = append(keys, key{keys: []string{"left", "h"}, show: "←", label: "newer", rank: 2, act: func(m *model) tea.Cmd { m.detailIndex++; m.detailOffset = 0; return nil }})
	}
	if m.detailIndex > 0 {
		keys = append(keys, key{keys: []string{"right", "l"}, show: "→", label: "older", rank: 2, act: func(m *model) tea.Cmd { m.detailIndex--; m.detailOffset = 0; return nil }})
	}
	label := "clear"
	if entry.draft != nil {
		label = "discard"
		keys = append(keys, key{keys: []string{"c"}, show: "c", label: "copy", rank: 1, act: func(*model) tea.Cmd {
			return tea.SetClipboard(entry.draft.copyText())
		}})
	}
	return append(keys, key{keys: []string{"d"}, show: "d", label: label, rank: 2, act: func(m *model) tea.Cmd {
		m.history = slices.Delete(m.history, m.detailIndex, m.detailIndex+1)
		m.detailIndex = min(m.detailIndex, len(m.history)-1)
		m.detailOffset = 0
		if len(m.history) == 0 {
			m.fold = fold{}
		}
		m.rebuild()
		return nil
	}})
}

func (m *model) scrollDetail(delta int) {
	f := m.chrome()
	last := m.historyWindow(m.fold.capacity(f.body), max(0, f.rowWidth-rowNameStart)).last()
	m.detailOffset = min(last, max(0, min(last, m.detailOffset)+delta))
}

// Text at a vanished opening stays local. Its submitted request, if any, is
// held separately by the original editor so a later keystroke cannot revise it.
type lostDraft struct {
	field, name, host, text         string
	selectedLabel, highlightedLabel string
	selected                        *api.SessionRef
	metadata                        *metadataEditor
	parent                          *parentEditor
}

func (d *lostDraft) verdict(m *model) string {
	if e := d.metadata; e != nil && e.submitted {
		if e.observed && e.acknowledged {
			return "previous save observed"
		}
		if e.observed && e.failure != nil && e.failure.Dispatch == "unknown" {
			return "save unconfirmed · requested value observed"
		}
		if e.failure == nil || e.failure.Dispatch == "unknown" {
			return "save unconfirmed"
		}
	}
	if e := d.parent; e != nil {
		if e.applied != nil {
			return "previous parent change committed"
		}
		if e.retry != nil || e == m.parentEditor && m.busy && m.pending.Operation == "set-parent" {
			return "save unconfirmed"
		}
	}
	return d.field + " not saved"
}

func (d *lostDraft) copyText() string {
	if d.field == "parent" && d.text == "" {
		return d.selectedLabel
	}
	return d.text
}

func (e *metadataEditor) lostDraft() *lostDraft {
	field := "name"
	if e.request.Operation == "group" {
		field = "group"
	}
	return &lostDraft{name: e.name, host: e.host, field: field, metadata: e, text: e.draft}
}

func (m *model) captureLostDraft() {
	if m.fold.metadata() {
		m.fold.lost = m.metadata.lostDraft()
		return
	}
	e := m.parentEditor
	d := &lostDraft{name: m.fold.name, host: m.fold.machine, field: "parent", text: e.query, parent: e, selected: e.parent}
	d.selectedLabel = m.parentLabel(d.selected)
	if d.selected != nil {
		if previous := m.relatedNode(*d.selected); previous != nil {
			d.selectedLabel = previous.row.Session.Name + " on " + previous.row.Label
		}
	}
	if choice := e.choice.choice; e.choosing() && choice != nil && !api.SameParent(d.selected, choice) {
		if label := m.parentLabel(choice); label != d.selectedLabel {
			d.highlightedLabel = label
		}
	}
	m.fold.lost = d
}

func (m *model) parkLostDraft() {
	m.retainDraft(m.fold.lost)
	m.fold = fold{}
	m.rebuild()
}

func (m *model) retainDraft(d *lostDraft) {
	var ref fleetclient.Reference
	if d.metadata != nil {
		ref = d.metadata.request.Ref
	} else {
		ref = d.parent.ref
	}
	if m.busy {
		m.parkedWrite = d
	} else {
		m.releaseDraftOwner(d)
	}
	m.rememberDetail(actionDetail{name: d.name, host: d.host, request: fleetclient.Request{Ref: ref}, draft: d})
}

func (m *model) releaseDraftOwner(d *lostDraft) {
	if d.metadata == nil {
		m.parkParentEditor()
		return
	}
	if d.metadata.checking {
		m.metadataChecks = append(m.metadataChecks, d.metadata)
	}
	m.metadata = nil
}

func (m *model) lostKeys() []key {
	d := m.fold.lost
	return []key{
		{keys: []string{"enter", "ctrl+s", "ctrl+a", "tab", "shift+tab"}, act: func(m *model) tea.Cmd { return nil }},
		{keys: []string{"esc"}, show: "esc", label: "park draft", keep: true, act: func(m *model) tea.Cmd { m.parkLostDraft(); return nil }},
		{keys: []string{"up"}, show: "↑↓", label: "park and move", rank: 1, act: func(m *model) tea.Cmd { m.parkLostDraft(); m.move(-1); return nil }},
		{keys: []string{"down"}, act: func(m *model) tea.Cmd { m.parkLostDraft(); m.move(1); return nil }},
		{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear field", rank: 2, act: func(*model) tea.Cmd { d.text = ""; return nil }},
		{keys: []string{"backspace"}, act: (*model).backspace},
	}
}
