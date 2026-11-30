package sessionui

import (
	"slices"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type parentEditor struct {
	ref         fleetclient.Reference
	expected    api.Relationship
	parent      *api.SessionRef
	query       string
	choice      fieldSelection[api.SessionRef]
	saveFocused bool
	edit        *api.ParentEdit
	unconfirmed bool
	committed   bool
	applied     bool // the exact change was acknowledged, even if settlement is still pending
	pending     *api.ParentGrant
	settling    bool
}

func (m *model) openParent() {
	row := m.selectedRow()
	id := row.Session.Ref.SessionRef()
	m.fold = fold{kind: foldParent, name: row.Session.Name, machine: row.Label}
	if editor := m.parkedParents[id]; editor != nil {
		m.parentEditor = editor
		delete(m.parkedParents, id)
		if editor.unconfirmed {
			editor.saveFocused = true
			m.inform("parent change unconfirmed; reconcile or leave for later")
		} else if editor.committed {
			editor.saveFocused = true
			m.inform("parent changed; settlement pending · ctrl-e review")
		} else {
			m.inform("previous parent change pending · ctrl-e review")
		}
		m.fold.ownsNotice = true
	} else {
		m.parentEditor = &parentEditor{ref: row.Session.Ref.Reference, expected: api.Relationship{Parent: row.Session.Parent, Revision: row.Session.Revision}, parent: row.Session.Parent}
		m.parentCandidate()
		m.inform("")
	}
}

// A parked draft belongs to its exact subject; it must not block independent
// edits, including local clears that do not need the hub slot.
func (m *model) parkParentEditor() {
	e := m.parentEditor
	if e != nil && (e.unconfirmed || e.committed || e.pending != nil) {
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
	seen := map[api.SessionRef]bool{}
	for node := m.tree[id]; node != nil; {
		ref := node.row.Session.Ref.SessionRef()
		if node.row.Session.ParentUnresolved || ref == root || seen[ref] {
			return true
		}
		seen[ref] = true
		if node.row.Session.Parent == nil {
			break
		}
		node = m.tree[*node.row.Session.Parent]
	}
	return false
}

func (m *model) parentEditorChoices() []api.SessionRef {
	id := m.parentEditor.ref.SessionRef()
	return m.parentChoices(m.parentEditor.query, &id)
}

func (m *model) parentCandidate() {
	e := m.parentEditor
	e.choice.choice = nil
	choices := m.parentEditorChoices()
	if e.query == "" && e.parent == nil {
		e.choice.choice = &choices[0]
	} else if e.query == "" && e.parent != nil && slices.Contains(choices, *e.parent) {
		e.choice.choice = e.parent
	} else if e.query != "" && len(choices) > 0 {
		e.choice.choice = &choices[0]
	}
}
func (m *model) editParentQuery(text string) {
	e := m.parentEditor
	if e.unconfirmed || e.committed || e.settling {
		return
	}
	e.query, e.edit, e.unconfirmed = text, nil, false
	if text == "" {
		e.parent = nil
	}
	m.parentCandidate()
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
	if e.query != "" {
		return "choose a parent first"
	}
	row := m.rowForReference(e.ref)
	if row == nil {
		return "session no longer listed; save disabled"
	}
	if !m.rowAvailable(*row) {
		return m.rowRefusal(*row, "save")
	}
	if row.Session.ParentUnresolved && !e.unconfirmed {
		return "parent unresolved; save disabled"
	}
	if !(api.Relationship{Parent: row.Session.Parent, Revision: row.Session.Revision}).Equal(e.expected) && !e.unconfirmed {
		return "parent changed; review again"
	}
	width := max(0, m.chrome().rowWidth-rowNameStart)
	if len(wrapped("parent  "+m.parentLabel(e.parent), width))+1 > m.fold.capacity(m.chrome().body) {
		return "window too small to review parent"
	}
	if api.SameParent(e.parent, e.expected.Parent) {
		return "unchanged; save disabled"
	}
	if !e.unconfirmed && e.parent != nil && (m.parentRow(*e.parent) == nil || !slices.Contains(m.parentEditorChoices(), *e.parent)) {
		return "selected parent unavailable"
	}
	return ""
}
func (m *model) parentKeys() []key {
	e := m.parentEditor
	if e.settling {
		return []key{
			{keys: []string{"enter"}, show: "enter", label: "settle", rank: 1, can: func(m *model) string {
				width := max(0, m.chrome().rowWidth-rowNameStart)
				if len(m.parentLines(width)) > m.fold.capacity(m.chrome().body) {
					return "window too small to review previous change"
				}
				return ""
			}, act: func(m *model) tea.Cmd {
				return m.execute(fleetclient.Request{Operation: "settle-parent", ParentGrant: e.pending}, "previous parent change")
			}},
			{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(*model) tea.Cmd { e.settling = false; return nil }},
		}
	}
	entries := []key{{keys: []string{"esc"}, show: "esc", label: "close", keep: true, act: func(m *model) tea.Cmd {
		m.fold = fold{}
		if e.unconfirmed {
			m.inform("parent change unconfirmed; reopen p to reconcile")
		} else if e.committed {
			m.inform("parent changed; settlement pending · reopen p to review")
		} else if e.pending != nil {
			m.inform("previous parent change pending; reopen p to review")
		}
		m.parkParentEditor()
		return nil
	}}}
	if e.pending != nil {
		entries = append(entries, key{keys: []string{"ctrl+e"}, show: "ctrl-e", label: "settle previous…", rank: 2, act: func(*model) tea.Cmd { e.settling = true; return nil }})
	}
	save := key{keys: []string{"ctrl+s"}, show: "ctrl-s", label: "save", rank: 1, can: (*model).parentRefusal, act: func(m *model) tea.Cmd {
		if e.edit == nil {
			e.edit = &api.ParentEdit{ID: fleetclient.NewBranchID(), Child: e.ref.SessionRef(), Expected: e.expected, Parent: e.parent}
		}
		return m.execute(fleetclient.Request{Operation: "set-parent", Ref: e.ref, ParentEdit: e.edit}, m.fold.name+" on "+m.fold.machine)
	}}
	if e.committed {
		return entries
	}
	if e.unconfirmed {
		save.keys = append(save.keys, "enter")
		save.show, save.label = "enter", "reconcile"
		return append(entries, save)
	}
	if e.saveFocused {
		save.keys = append(save.keys, "enter")
		save.show = "enter"
		entries = append(entries, save, key{keys: []string{"shift+tab", "tab"}, show: "shift-tab", label: "back", rank: 2, act: func(*model) tea.Cmd { e.saveFocused = false; return nil }})
		return entries
	}
	entries = append(entries, save,
		key{keys: []string{"enter", "tab"}, show: "enter", label: "choose", rank: 2, can: func(*model) string {
			if e.query != "" && e.choice.choice == nil || e.choice.choice != nil && !slices.Contains(m.parentEditorChoices(), *e.choice.choice) {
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
				if !api.SameParent(e.parent, parent) {
					e.edit = nil
					e.unconfirmed = false
				}
				e.parent = parent
			}
			e.query = ""
			if row := m.rowForReference(e.ref); row != nil && !e.unconfirmed {
				current := api.Relationship{Parent: row.Session.Parent, Revision: row.Session.Revision}
				if !current.Equal(e.expected) {
					e.edit = nil
					e.expected = current
					m.inform("parent changed; review choice")
					m.fold.ownsNotice = true
				}
			}
			e.saveFocused = true
			return nil
		}},
		key{keys: []string{"left"}, show: "←→", label: "choose", rank: 3, act: func(*model) tea.Cmd { e.choice.cycle(m.parentEditorChoices(), true); return nil }},
		key{keys: []string{"right"}, act: func(*model) tea.Cmd { e.choice.cycle(m.parentEditorChoices(), false); return nil }},
		key{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear", rank: 4, act: func(*model) tea.Cmd { m.editParentQuery(""); return nil }},
		key{keys: []string{"backspace"}, act: func(*model) tea.Cmd {
			if e.query != "" {
				_, n := utf8.DecodeLastRuneInString(e.query)
				m.editParentQuery(e.query[:len(e.query)-n])
			} else {
				m.editParentQuery("")
			}
			return nil
		}},
	)
	return entries
}
func (m *model) parentLines(width int) []line {
	e := m.parentEditor
	if e.settling {
		id := e.pending.Edit.Child
		subject := id.TmuxID + " on " + id.Machine
		if node := m.tree[id]; node != nil {
			subject = node.row.Session.Name + " on " + node.row.Label
		}
		var lines []line
		for _, part := range wrapped("settle previous parent change for "+subject+"?", width) {
			lines = append(lines, line{{text: part}})
		}
		for _, part := range wrapped("may abort an uncommitted change", width) {
			lines = append(lines, line{{text: part, role: quietRole}})
		}
		return lines
	}
	var lines []line
	if e.committed {
		return []line{{{text: "parent changed", bold: true}}, {{text: "settlement pending", role: quietRole}}}
	}
	if e.saveFocused {
		for _, part := range wrapped("parent  "+m.parentLabel(e.parent), width) {
			lines = append(lines, line{{text: part}})
		}
		label := "save"
		if e.unconfirmed {
			label = "reconcile"
		}
		lines = append(lines, line{{text: label, bold: true}})
	} else {
		value := e.query
		if value == "" {
			value = m.parentLabel(e.parent)
		}
		lines = append(lines, line{{text: "parent  "}, {text: trimField(value, max(0, width-8), true)}})
		if e.query != "" || e.choice.choice != nil && (e.parent == nil && *e.choice.choice != (api.SessionRef{}) || e.parent != nil && *e.choice.choice != *e.parent) {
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
