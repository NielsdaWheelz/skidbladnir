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

func parentKey(endpoint api.ParentEndpoint) string {
	key, _ := api.EncodeJSON(endpoint)
	return string(key)
}

func (m *model) parentOption(row fleetclient.Row) (barOption, api.ParentEndpoint) {
	option := barOption{label: m.barSubject(row)}
	endpoint, err := m.exactParentRow(&row)
	if err == nil {
		option.key = parentKey(endpoint)
	}
	if option.key == "" {
		option.key = row.Session.Ref.Handle()
		option.refusal = option.label + " isn't live · pick another parent"
	}
	if !row.Available {
		option.refusal = row.Label + " is unavailable"
	}
	return option, endpoint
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
	return barOption{key: parentKey(*endpoint), label: name}
}

func (m *model) parentDestination(p *api.ParentEndpoint) string {
	if p == nil {
		return "to top level"
	}
	return "under " + m.boundParentOption(p).label
}

func (m *model) parentSubject(child api.ParentEndpoint, opener string) barFacts {
	_, facts := m.boundSubject(endpointRef(child), opener, func(row *fleetclient.Row) bool {
		exact, err := m.exactParentRow(row)
		return err == nil && exact == child
	})
	return facts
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
		move = &parentMove{origin: child, opener: subject}
	}
	top := m.boundParentOption(nil)
	selected := top
	if parent := row.Session.Parent; parent != nil {
		selected = barOption{key: parent.Handle(), label: parent.Handle()}
		if node := m.tree[*parent]; node != nil {
			selected, _ = m.parentOption(node.row)
		}
	}
	q := &question{verb: "move", slot: &slot{kind: pickSlot, label: "under", selected: selected}}
	s := q.slot
	q.check = func(m *model) barFacts {
		facts := m.parentSubject(child, subject)
		facts.options = []barOption{top}
		expected := move.request.Expected
		alreadyUnder := false
		for _, node := range m.nodes {
			if !m.parentMoveExcluded(node.row.Session.Ref.SessionRef(), id) {
				option, endpoint := m.parentOption(node.row)
				if expected.Parent != nil && option.key == s.selected.key && expected.Parent.Session() == endpoint.Session() {
					alreadyUnder = true
				}
				facts.options = append(facts.options, option)
			}
		}
		if s.selected.key == top.key {
			facts.label = "to"
		}
		if facts.ended != nil || facts.why != "" {
			return facts
		}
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
		case alreadyUnder:
			facts.why = "already under " + facts.options[at].label + " · pick another parent"
		}
		return facts
	}
	q.perform = func(m *model) tea.Cmd {
		move.request.Next = nil
		if s.selected.key != top.key {
			for _, node := range m.nodes {
				option, endpoint := m.parentOption(node.row)
				if option.key == s.selected.key && option.refusal == "" {
					move.request.Next = &endpoint
					break
				}
			}
			if move.request.Next == nil {
				m.fail(s.selected.label + " is gone · pick another parent")
				return nil
			}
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
	subject := m.boundParentOption(&child).label
	move.subject = subject
	hadChild := m.parentSubject(child, subject).ended == nil
	q := &question{verb: "finish"}
	phase := cmp.Or(move.phase, "unconfirmed")
	evidence := "an earlier move is " + phase
	switch {
	case phase == "checking" || phase == "preparing":
		q.verb = "stop"
		evidence += " · nothing has moved yet"
	case move.phase == "" && move.stopping:
		q.verb = "stop"
	}
	if child != move.origin {
		evidence = phase + " · blocks moving " + move.opener
	}
	q.check = func(m *model) barFacts {
		facts := m.parentSubject(child, subject)
		if !hadChild && facts.ended != nil {
			// An already absent child still has a sealed hub operation to settle.
			facts = barFacts{subject: subject}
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
