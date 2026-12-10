package sessionui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type parentEditor struct {
	exact    *exactParentEditor
	ref      fleetclient.Reference
	expected api.Relationship
	parent   *api.SessionRef
	query    field
	choice   fieldSelection[api.SessionRef]
	review   bool
}

func (e *parentEditor) locked() bool {
	return e.exact.busy || e.exact.request != nil
}

func (e *parentEditor) choosing() bool {
	return !e.review && !e.locked()
}

func (m *model) openParent() tea.Cmd {
	row := m.selectedRow()
	id := row.Session.Ref.SessionRef()
	m.fold = fold{kind: foldParent, name: row.Session.Name, machine: row.Label}
	editor := m.parkedParents[id]
	delete(m.parkedParents, id)
	m.parentEditor = editor
	if editor != nil && editor.exact.request != nil {
		return nil
	}
	p, err := m.exactParentRow(row)
	if err != nil {
		m.fold = fold{}
		m.parentEditor = nil
		m.fail(err.Error())
		return nil
	}
	e := &parentEditor{ref: row.Session.Ref.Reference, exact: &exactParentEditor{child: p}}
	m.parentEditor = e
	return m.readParentEditor(e)
}

// A parked draft belongs to its exact subject; it must not block independent
// edits, including local clears that do not need the hub slot.
func (m *model) parkParentEditor() {
	e := m.parentEditor
	if e != nil && e.exact.request != nil {
		if m.parkedParents == nil {
			m.parkedParents = make(map[api.SessionRef]*parentEditor)
		}
		m.parkedParents[e.ref.SessionRef()] = e
	}
	m.parentEditor = nil
}

// parentMoveExcluded follows observed relationships across all filters. A held
// ancestor or repeated lifetime cannot establish a safe destination.
func (m *model) parentMoveExcluded(id, root api.SessionRef) bool {
	for node := m.tree[id]; node != nil; node = node.relatedParent {
		if node.row.Session.Ref.SessionRef() == root || node.unresolved {
			return true
		}
	}
	return false
}

func (m *model) parentEditorChoices() []api.SessionRef {
	id := m.parentEditor.ref.SessionRef()
	return m.parentChoices(m.parentEditor.query.text(), &id)
}

func (m *model) parentCandidate() {
	e := m.parentEditor
	e.choice.choice = nil
	choices := m.parentEditorChoices()
	query := e.query.text()
	if query == "" && e.parent == nil {
		e.choice.choice = &choices[0]
	} else if query == "" && e.parent != nil && slices.Contains(choices, *e.parent) {
		e.choice.choice = e.parent
	} else if query != "" && len(choices) > 0 {
		e.choice.choice = &choices[0]
	}
}
func (m *model) parentQueryChanged() tea.Cmd {
	if m.parentEditor.query.text() == "" {
		m.parentEditor.parent = nil
	}
	m.parentCandidate()
	return nil
}
func (m *model) parentLabel(ref *api.SessionRef) string {
	if ref == nil || *ref == (api.SessionRef{}) {
		return "top-level"
	}
	row := m.parentRow(*ref)
	if row == nil {
		return "current parent unavailable"
	}
	return row.Session.Name + " on " + row.Label
}
func (m *model) parentRefusal() string {
	e := m.parentEditor
	if e.query.text() != "" {
		return "choose a parent first"
	}
	row := m.rowForReference(e.ref)
	if row == nil {
		return "session no longer listed; save disabled"
	}
	if !row.Available {
		return m.rowRefusal(*row, "save")
	}
	width := max(0, m.chrome().rowWidth-rowNameStart)
	if len(wrapped("parent  "+m.parentLabel(e.parent), width))+1 > m.fold.capacity(m.chrome().body) {
		return "window too small to review parent"
	}
	if api.SameParent(e.parent, e.expected.Parent) {
		return "unchanged; save disabled"
	}
	if e.parent != nil && (m.parentRow(*e.parent) == nil || !slices.Contains(m.parentEditorChoices(), *e.parent)) {
		return "selected parent unavailable"
	}
	return ""
}
func (m *model) parentKeys() []key {
	e := m.parentEditor
	if w := e.exact; w != nil && (w.busy || w.request != nil || !w.expected.Child.Valid()) {
		return m.parentReconcileKeys(e)
	}
	entries := []key{{keys: []string{"esc"}, show: "esc", label: "close", keep: true, act: func(m *model) tea.Cmd {
		m.fold = fold{}
		m.parkParentEditor()
		return nil
	}}}
	save := key{keys: []string{"ctrl+s"}, show: "ctrl-s", label: "save", rank: 1, can: (*model).parentRefusal, act: func(m *model) tea.Cmd {
		return m.sendParentEditor(e, false)
	}}
	if !e.choosing() {
		save.keys = append(save.keys, "enter")
		save.show = "enter"
		entries = append(entries, save)
		if e.review {
			entries = append(entries, key{keys: []string{"shift+tab", "tab"}, keepsResult: true, show: "shift-tab", label: "back", rank: 2, act: func(*model) tea.Cmd { e.review = false; return nil }})
		}
		return entries
	}
	entries = append(entries, save,
		key{keys: []string{"enter", "tab"}, show: "enter", label: "choose", rank: 2, can: func(*model) string {
			if e.query.text() != "" && e.choice.choice == nil || e.choice.choice != nil && !slices.Contains(m.parentEditorChoices(), *e.choice.choice) {
				return "choose a matching parent or clear the field"
			}
			if e.choice.choice != nil {
				width := max(0, m.chrome().rowWidth-rowNameStart)
				if 1+len(wrapped("‹ "+m.parentLabel(e.choice.choice)+" ›", width)) > m.fold.capacity(m.chrome().body) {
					return "window too small to review parent"
				}
			}
			return ""
		}, act: func(*model) tea.Cmd {
			if e.choice.choice != nil {
				choice := *e.choice.choice
				var parent *api.SessionRef
				if choice != (api.SessionRef{}) {
					parent = &choice
				}
				e.parent = parent
			}
			m.selectField(nil)
			e.query = field{}
			if !m.pinParentChoice(e) {
				return nil
			}
			e.review = true
			return nil
		}},
		key{keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "choose", rank: 3, act: func(*model) tea.Cmd { e.choice.cycle(m.parentEditorChoices(), true); return nil }},
		key{keys: []string{"down"}, keepsResult: true, act: func(*model) tea.Cmd { e.choice.cycle(m.parentEditorChoices(), false); return nil }},
	)
	return entries
}

func (m *model) parentLines(width int) []line {
	e := m.parentEditor
	if w := e.exact; w != nil {
		if w.request != nil {
			subject := m.parentLabel(endpointRef(&w.request.Expected.Child))
			dest := m.parentLabel(endpointRef(w.request.Next))
			text := "move " + subject + " to " + dest
			if w.foreign {
				text = "other session: " + text
			}
			if w.cancelReview {
				text = "cancel " + text + "?"
			}
			return []line{{{text: text}}, {{text: w.phase + " · " + w.key.String(), role: quietRole}}}
		}
		if w.busy {
			return []line{{{text: "checking current parent…"}}}
		}
		if !w.expected.Child.Valid() {
			return []line{{{text: "current parent unavailable"}}}
		}
	}

	var lines []line
	if !e.choosing() {
		for _, part := range wrapped("parent  "+m.parentLabel(e.parent), width) {
			lines = append(lines, line{{text: part}})
		}
		lines = append(lines, line{{text: "save", bold: true}})
	} else {
		query := e.query.text()
		row := line{{text: "parent  "}}
		if fields := e.query.paint(width-8, 1, !m.busy, nil); len(fields) > 0 {
			row = append(row, fields[0]...)
		}
		if query == "" {
			row = append(row, span{text: trimField(m.parentLabel(e.parent), max(0, width-8), true), role: quietRole})
		}
		lines = append(lines, row)
		if query != "" || e.choice.choice != nil && (e.parent == nil && *e.choice.choice != (api.SessionRef{}) || e.parent != nil && *e.choice.choice != *e.parent) {
			label := "no matching sessions"
			if e.choice.choice != nil && slices.Contains(m.parentEditorChoices(), *e.choice.choice) {
				label = "‹ " + m.parentLabel(e.choice.choice) + " ›"
			}
			for _, part := range wrapped(label, width) {
				lines = append(lines, line{{text: part, role: quietRole}})
			}
		}
	}
	return lines
}
