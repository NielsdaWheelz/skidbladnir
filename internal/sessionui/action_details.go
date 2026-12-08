package sessionui

import (
	"fmt"
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func (m *model) historyText() []string {
	d := m.history[m.detailIndex]
	lines := []string{
		fmt.Sprintf("%d of %d · #%d", len(m.history)-m.detailIndex, len(m.history), d.id),
		d.field + " for " + d.name + " on " + d.host, d.verdict(m), d.field + "  " + d.text, "session  " + d.ref.Handle(),
	}
	if d.field == "parent" {
		lines = append(lines, "selected parent  "+d.selectedLabel)
		if d.selected != nil {
			lines = append(lines, "parent reference  "+d.selected.Handle())
		}
		if d.highlightedLabel != "" {
			lines = append(lines, "highlighted choice  "+d.highlightedLabel)
		}
	}
	return lines
}

func (m *model) historyWindow(capacity, width int) textWindow {
	return textWindow{rows: wrappedParagraphs(m.historyText(), width), room: capacity}
}

func (m *model) browserDraftRows(ref api.SessionRef) []browserRow {
	var rows []browserRow
	for _, d := range slices.Backward(m.history) {
		target := d.ref.SessionRef()
		if ref != (api.SessionRef{}) && target != ref || ref == (api.SessionRef{}) && m.rowIndex(d.ref) >= 0 {
			continue
		}
		rows = append(rows, browserRow{key: browserRowKey{kind: browserDraft, id: strconv.FormatUint(d.id, 10)}, title: "recover draft", detail: d.name + " on " + d.host, section: "recovery"})
	}
	return rows
}

func (m *model) openBrowserDraft(row browserRow) tea.Cmd {
	for i, d := range m.history {
		if row.key.kind == browserDraft && row.key.id == strconv.FormatUint(d.id, 10) {
			m.detailIndex, m.detailOffset = i, 0
			m.fold = fold{kind: foldDetails}
			return nil
		}
	}
	m.fail("this draft has been discarded")
	return nil
}

func (m *model) parkedDraftKeys() []key {
	keys := []key{
		{keys: []string{"up", "k"}, keepsResult: true, show: "↑↓", label: "choose draft", act: func(m *model) tea.Cmd { m.move(-1); return nil }},
		{keys: []string{"down", "j"}, keepsResult: true, act: func(m *model) tea.Cmd { m.move(1); return nil }},
	}
	if r := m.selectedEntry(); r != nil && r.key.kind == browserDraft {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: r.title, rank: 1, act: func(m *model) tea.Cmd { return m.openBrowserDraft(*r) }})
	}
	return keys
}

func (m *model) detailKeys() []key {
	entry := m.history[m.detailIndex]
	keys := []key{
		{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd { m.fold = fold{}; return nil }},
		{keys: []string{"up", "k"}, keepsResult: true, show: "↑↓", label: "scroll", rank: 3, act: func(m *model) tea.Cmd { m.scrollDetail(-1); return nil }},
		{keys: []string{"down", "j"}, keepsResult: true, act: func(m *model) tea.Cmd { m.scrollDetail(1); return nil }},
	}
	if m.detailIndex < len(m.history)-1 {
		keys = append(keys, key{keys: []string{"left", "h"}, keepsResult: true, show: "←", label: "newer", rank: 2, act: func(m *model) tea.Cmd { m.detailIndex++; m.detailOffset = 0; return nil }})
	}
	if m.detailIndex > 0 {
		keys = append(keys, key{keys: []string{"right", "l"}, keepsResult: true, show: "→", label: "older", rank: 2, act: func(m *model) tea.Cmd { m.detailIndex--; m.detailOffset = 0; return nil }})
	}
	keys = append(keys, key{keys: []string{"c"}, show: "c", label: "copy", rank: 1, act: func(m *model) tea.Cmd {
		return terminalClipboard(entry.copyText(), m.status.beginEffect(), "request details")
	}})
	return append(keys, key{keys: []string{"d"}, show: "d", label: "discard", rank: 2, act: func(m *model) tea.Cmd {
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
	id                              uint64
	ref                             fleetclient.Reference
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
	if d.metadata != nil {
		d.ref = d.metadata.request.Ref
	} else {
		d.ref = d.parent.ref
	}
	if m.busy {
		m.parkedWrite = d
	} else {
		m.releaseDraftOwner(d)
	}
	m.nextDetail++
	d.id = m.nextDetail
	m.history = append(m.history, d)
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
		{keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "park and move", rank: 1, act: func(m *model) tea.Cmd { m.parkLostDraft(); m.move(-1); return nil }},
		{keys: []string{"down"}, keepsResult: true, act: func(m *model) tea.Cmd { m.parkLostDraft(); m.move(1); return nil }},
		{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear field", rank: 2, act: func(*model) tea.Cmd { d.text = ""; return nil }},
		{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace},
	}
}
