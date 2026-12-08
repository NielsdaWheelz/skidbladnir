package sessionui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
)

type parentEditor struct {
	exact    *exactParentEditor
	ref      fleetclient.Reference
	expected api.Relationship
	parent   *api.SessionRef
	query    string
	choice   fieldSelection[api.SessionRef]
	review   bool
	retry    *api.ParentEdit // unknown outcome, preserved across a refused retry
	applied  *api.ParentEdit // acknowledged by the child, possibly still settling
	pending  *api.ParentGrant
	settling bool // review of pending, layered over the underlying editor
}

func (e *parentEditor) committed() bool {
	return e.applied != nil && e.pending != nil && e.pending.Edit.Equal(*e.applied)
}

func (e *parentEditor) locked() bool {
	return e.retry != nil || e.committed()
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
	if i := m.peerIndex(row.Session.Ref.Machine); i >= 0 && (m.peers[i].LifecycleAuthority != nil || m.peers[i].Current != nil || len(row.Session.LiveTargets) > 0) {
		if editor != nil && editor.exact != nil && editor.exact.request != nil {
			return nil
		}
		p, err := m.exactParentRow(row)
		if err != nil {
			m.fold = fold{}
			m.parentEditor = nil
			m.inform(err.Error())
			return nil
		}
		e := &parentEditor{ref: row.Session.Ref.Reference, exact: &exactParentEditor{child: p}}
		m.parentEditor = e
		return m.readParentEditor(e)
	}
	if editor == nil || editor.applied != nil && !editor.committed() {
		m.parentEditor = &parentEditor{
			ref: row.Session.Ref.Reference, parent: row.Session.Parent,
			expected: api.Relationship{Parent: row.Session.Parent, Revision: row.Session.Revision},
		}
		if editor != nil {
			// The finished edit keeps its receipt. Only the grant carries forward.
			m.parentEditor.pending = editor.pending
		}
		m.parentCandidate()
	}
	switch {
	case editor == nil:
		return nil
	case editor.retry != nil:
		m.inform("parent change unconfirmed; reconcile or leave for later")
	case editor.committed():
		m.inform("parent changed; settlement pending · ctrl-e review")
	default:
		m.inform("previous parent change pending · ctrl-e review")
	}
	return nil
}

// A parked draft belongs to its exact subject; it must not block independent
// edits, including local clears that do not need the hub slot.
func (m *model) parkParentEditor() {
	e := m.parentEditor
	if e != nil && (e.retry != nil || e.pending != nil || e.exact != nil && e.exact.request != nil) {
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
	e.query = text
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
	if !row.Available {
		return m.rowRefusal(*row, "save")
	}
	if e.exact == nil && row.Session.ParentUnresolved && e.retry == nil {
		return "parent unresolved; save disabled"
	}
	if e.exact == nil && !(api.Relationship{Parent: row.Session.Parent, Revision: row.Session.Revision}).Equal(e.expected) && e.retry == nil {
		return "parent changed; review again"
	}
	width := max(0, m.chrome().rowWidth-rowNameStart)
	if len(wrapped("parent  "+m.parentLabel(e.parent), width))+1 > m.fold.capacity(m.chrome().body) {
		return "window too small to review parent"
	}
	if api.SameParent(e.parent, e.expected.Parent) {
		return "unchanged; save disabled"
	}
	if e.retry == nil && e.parent != nil && (m.parentRow(*e.parent) == nil || !slices.Contains(m.parentEditorChoices(), *e.parent)) {
		return "selected parent unavailable"
	}
	return ""
}
func (m *model) parentKeys() []key {
	e := m.parentEditor
	if w := e.exact; w != nil && (w.busy || w.request != nil || !w.expected.Child.Valid()) {
		return m.parentReconcileKeys(e)
	}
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
		if e.retry != nil {
			m.inform("parent change unconfirmed; reopen p to reconcile")
		} else if e.committed() {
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
	if e.committed() {
		return entries
	}
	save := key{keys: []string{"ctrl+s"}, show: "ctrl-s", label: e.saveLabel(), rank: 1, can: (*model).parentRefusal, act: func(m *model) tea.Cmd {
		if e.exact != nil {
			return m.sendParentEditor(e, false)
		}
		edit := e.retry
		if edit == nil {
			// Earlier lost drafts keep the verdict for their own submission.
			opening := *e
			m.parentEditor = &opening
			edit = &api.ParentEdit{ID: fleetclient.NewBranchID(), Child: e.ref.SessionRef(), Expected: e.expected, Parent: e.parent}
		}
		return m.execute(fleetclient.Request{Operation: "set-parent", Ref: e.ref, ParentEdit: edit}, m.fold.name+" on "+m.fold.machine)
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
				e.parent = parent
			}
			e.query = ""
			if e.exact != nil {
				if !m.pinParentChoice(e) {
					return nil
				}
			} else if row := m.rowForReference(e.ref); row != nil {
				current := api.Relationship{Parent: row.Session.Parent, Revision: row.Session.Revision}
				if !current.Equal(e.expected) {
					e.expected = current
					m.inform("parent changed; review choice")
				}
			}
			e.review = true
			return nil
		}},
		key{keys: []string{"left"}, keepsResult: true, show: "←→", label: "choose", rank: 3, act: func(*model) tea.Cmd { e.choice.cycle(m.parentEditorChoices(), true); return nil }},
		key{keys: []string{"right"}, keepsResult: true, act: func(*model) tea.Cmd { e.choice.cycle(m.parentEditorChoices(), false); return nil }},
		key{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear", rank: 4, act: func(*model) tea.Cmd { m.editParentQuery(""); return nil }},
		key{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace},
	)
	return entries
}

func (e *parentEditor) saveLabel() string {
	if e.retry != nil {
		return "reconcile"
	}
	return "save"
}

// The browser holds this opening until its request lands, even if the user
// has parked the lost draft and moved on to another row or details.
func (m *model) completeParent(operation statusOperation, subject string, result fleetclient.Result) {
	e := m.parentEditor
	closeLive := false
	if m.pending.Operation == "settle-parent" {
		e.settling = false
		if !result.OK {
			m.status.finish(operation, statusFailure{"previous parent change could not be settled"})
			return
		}
		report := result.Value.(fleetclient.ParentEditResult)
		if report.SettlementFailure != nil {
			m.status.finish(operation, statusFailure{"previous parent change settlement pending; use ctrl-e to review"})
			return
		}
		closeLive = e.committed()
		e.pending = nil
		switch {
		case closeLive && report.CleanupFailure != nil:
			m.status.finish(operation, statusSuccess{"parent changed · former parent cleanup pending"})
		case !closeLive && report.CleanupFailure != nil:
			m.status.finish(operation, statusSuccess{"previous parent change settled · former parent cleanup pending; review and save"})
		case !closeLive:
			m.status.finish(operation, statusSuccess{"previous parent change settled; review and save"})
		}
	} else if !result.OK {
		m.status.finish(operation, statusFailure{subject + ": " + e.saveFailure(m.pending, *result.Error)})
	} else {
		report := result.Value.(fleetclient.ParentEditResult)
		e.applied, e.retry, e.review = m.pending.ParentEdit, nil, false
		closeLive = report.SettlementFailure == nil
		text := subject + ": parent changed"
		if report.CleanupFailure != nil {
			text += " · former parent cleanup pending"
		}
		if !closeLive {
			e.pending = report.PendingGrant
			text += "; settlement pending · ctrl-e review"
		}
		if report.CleanupFailure != nil || !closeLive {
			m.status.finish(operation, statusSuccess{text})
		}
	}
	if closeLive && m.fold.lost == nil && m.parkedWrite == nil {
		m.fold = fold{}
		m.parkParentEditor()
	}
}

func (e *parentEditor) saveFailure(request fleetclient.Request, failure fleetclient.Failure) string {
	if failure.ParentEditAborted {
		e.retry, e.review = nil, false
	}
	if failure.Code == "ParentEditPending" && failure.PendingGrant != nil {
		e.pending = failure.PendingGrant
		switch {
		case failure.ParentEditAborted:
			return "parent change aborted; settlement pending · ctrl-e review"
		case e.retry != nil:
			return "parent change unconfirmed; previous change pending · ctrl-e review"
		default:
			return "previous parent change pending; use ctrl-e to review"
		}
	}
	if failure.Dispatch == "unknown" {
		e.retry, e.review = request.ParentEdit, false
		return "parent change unconfirmed"
	}
	reason := fleetview.ErrorMessage(failure, request)
	switch {
	case e.retry != nil:
		return "parent change unconfirmed · " + reason
	case failure.ParentEditAborted:
		return "parent change aborted · " + reason
	case failure.Code == "BranchChanged":
		e.review = false
		return "parent changed; choose and review again"
	default:
		return reason
	}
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

	if e.settling {
		id := e.pending.Edit.Child
		subject := id.TmuxID + " on " + id.Machine
		if node := m.relatedNode(id); node != nil {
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
	if e.committed() {
		return []line{{{text: "parent changed", bold: true}}, {{text: "settlement pending", role: quietRole}}}
	}
	if !e.choosing() {
		for _, part := range wrapped("parent  "+m.parentLabel(e.parent), width) {
			lines = append(lines, line{{text: part}})
		}
		lines = append(lines, line{{text: e.saveLabel(), bold: true}})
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
