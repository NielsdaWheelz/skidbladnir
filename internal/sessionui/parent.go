package sessionui

import (
	"cmp"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// A held ancestor or repeated lifetime cannot establish a safe destination.
func (m *model) parentMoveExcluded(id, root api.SessionRef) bool {
	for node := m.tree[id]; node != nil; node = node.relatedParent {
		if node.row.Session.Ref.SessionRef() == root || node.unresolved {
			return true
		}
	}
	return false
}

func (m *model) parentOption(row fleetclient.Row) barOption {
	option := barOption{key: row.Session.Ref.Handle(), label: m.barSubject(row)}
	endpoint, err := m.exactParentRow(&row)
	option.parent = endpoint
	switch {
	case !row.Available:
		option.refusal = row.Label + " is unavailable"
	case err != nil:
		option.refusal = option.label + " isn't live · pick another parent"
	}
	return option
}

func (m *model) boundParentOption(endpoint *api.ParentEndpoint) barOption {
	if endpoint == nil {
		return barOption{key: "top", label: "top level"}
	}
	id := endpointRef(*endpoint)
	name := id.Handle()
	if node := m.tree[id]; node != nil {
		if exact, err := m.exactParentRow(&node.row); err == nil && exact == *endpoint {
			name = m.barSubject(node.row)
		}
	}
	return barOption{key: id.Handle(), label: name, parent: *endpoint}
}

func (m *model) parentDestination(p *api.ParentEndpoint) string {
	if p == nil {
		return "to top level"
	}
	return "under " + m.boundParentOption(p).label
}

func (m *model) parentSubject(child api.ParentEndpoint, subject string) barFacts {
	node := m.tree[endpointRef(child)]
	if node != nil {
		if !node.row.Available {
			return barFacts{subject: m.barSubject(node.row), why: node.row.Label + " is unavailable · wait for it to answer"}
		}
		if exact, err := m.exactParentRow(&node.row); err == nil && exact == child {
			return barFacts{subject: m.barSubject(node.row)}
		}
	}
	return barFacts{ended: statusReceipt{subject + " is gone"}}
}

func (m *model) openParent() tea.Cmd {
	row := m.selectedRow()
	subject, id := m.barSubject(*row), row.Session.Ref.SessionRef()
	child, err := m.exactParentRow(row)
	if err != nil {
		m.fail(subject + " changed · press p again")
		return nil
	}
	move := m.parkedParents[id]
	if move != nil && move.origin != child {
		delete(m.parkedParents, id)
		move = nil
	}
	if move == nil {
		if row.Session.ParentUnresolved {
			m.fail(subject + "'s parent is unresolved · parent changes are off")
			return nil
		}
		move = &parentMove{origin: child, opener: subject, subject: subject}
	}
	top := m.boundParentOption(nil)
	selected := top
	if parent := row.Session.Parent; parent != nil {
		selected = barOption{key: parent.Handle(), label: parent.Handle()}
		if node := m.tree[*parent]; node != nil {
			selected = m.parentOption(node.row)
		}
	}
	q := &question{verb: "move", subject: subject, slots: []slot{{kind: pickSlot, label: "under", selected: selected}}}
	s := &q.slots[0]
	q.check = func(m *model) barFacts {
		facts := m.parentSubject(child, subject)
		facts.options = []barOption{top}
		for _, node := range m.nodes {
			if !m.parentMoveExcluded(node.row.Session.Ref.SessionRef(), id) {
				facts.options = append(facts.options, m.parentOption(node.row))
			}
		}
		if s.selected.key == top.key {
			facts.label = "to"
		}
		if facts.ended != nil || facts.why != "" {
			return facts
		}
		expected := move.request.Expected
		at := s.index(facts.options)
		switch {
		case move.key.Valid() || expected.Revision == "":
			facts.note, facts.why = "checking "+facts.subject+"'s parent…", "checking the current parent · wait a moment"
		case s.selected.key == "":
			facts.why = "nothing matches '" + s.query + "' · backspace to widen"
		case at >= 0 && facts.options[at].refusal != "":
			facts.why = facts.options[at].refusal
		case at < 0:
			facts.why = s.selected.label + " is gone · pick another parent"
			facts.note = facts.why
		case s.selected.key == top.key && expected.Parent == nil:
			facts.why = "already top level · pick a parent"
		case expected.Parent != nil && expected.Parent.Session() == s.selected.parent.Session():
			facts.why = "already under " + facts.options[at].label + " · pick another parent"
		}
		return facts
	}
	q.perform = func(m *model) tea.Cmd {
		if s.selected.key != top.key {
			parent := s.selected.parent
			move.request.Next = &parent
		}
		move.key = api.OperationKey{Incarnation: move.request.Hub.StoreIncarnation, ID: api.NewUUID()}
		return m.sendParent(move, q.verb)
	}
	m.ask(q)
	return m.readParent(q, move)
}

func (m *model) askParentRecovery(move *parentMove) {
	r := move.request
	child := r.Expected.Child
	move.subject = m.boundParentOption(&child).label
	hadChild := m.parentSubject(child, move.subject).ended == nil
	q := &question{verb: "finish"}
	phase := cmp.Or(move.phase, "unconfirmed")
	evidence := "an earlier move is " + phase
	switch {
	case phase == "checking" || phase == "preparing":
		q.verb = "stop"
		evidence += " · nothing has moved yet"
	case move.phase == "" && move.verb == "stop":
		q.verb = "stop"
	}
	if child != move.origin {
		evidence = phase + " · blocks moving " + move.opener
	}
	q.check = func(m *model) barFacts {
		facts := m.parentSubject(child, move.subject)
		if !hadChild && facts.ended != nil {
			// An already absent child still has a sealed hub operation to settle.
			facts = barFacts{subject: move.subject}
		}
		if phase == "aborting" {
			facts.subject = "stopping the move of " + facts.subject
		} else {
			facts.subject = "moving " + facts.subject + " " + m.parentDestination(r.Next)
		}
		facts.evidence = []string{evidence, phase, ""}
		return facts
	}
	q.perform = func(m *model) tea.Cmd { return m.sendParent(move, q.verb) }
	m.ask(q)
}
