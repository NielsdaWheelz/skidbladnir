package sessionui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

func (m *model) barSubject(row fleetclient.Row) string {
	if m.client != nil && row.Session.Ref.Machine == m.client.DefaultMachine().Handle {
		return row.Session.Name
	}
	return row.Session.Name + " on " + row.Label
}

func (m *model) boundSubject(id api.SessionRef, opener string, matches func(*fleetclient.Row) bool) (*fleetclient.Row, barFacts) {
	if node := m.tree[id]; node != nil {
		row := &node.row
		f := barFacts{subject: m.barSubject(*row)}
		if !row.Available {
			f.why = row.Label + " is unavailable · wait for it to answer"
			return row, f
		}
		if matches == nil || matches(row) {
			return row, f
		}
	}
	return nil, barFacts{subject: opener, ended: statusReceipt{opener + " is gone"}}
}

func (m *model) newRename(row fleetclient.Row) *question {
	expected := row.Session.Naming()
	value := expected.Name
	opener := m.barSubject(row)
	q := &question{verb: "rename", slot: &slot{
		kind: textSlot, label: "to", placeholder: "automatic title", input: newField(value, textedit.Line, nil),
	}}
	q.check = func(m *model) barFacts {
		current, f := m.boundSubject(row.Session.Ref.SessionRef(), opener, nil)
		if current == nil || f.why != "" {
			return f
		}
		const alnum = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
		name := q.slot.input.text()
		switch {
		case current.Session.NameMode == "":
			f.why = "checking the title of " + opener + " · wait a moment"
		case expected != current.Session.Naming():
			f.ended = statusFailure{opener + " was renamed meanwhile · press r to try again"}
		case name == "" && expected.Mode == "automatic":
			f.why = "already automatic · type a name"
		case name != "" && name == expected.Name:
			f.why = "already named " + name + " · type a new name"
		case name != "" && (len(name) > 64 || strings.IndexByte(alnum, name[0]) < 0 || strings.Trim(name, alnum+"-_") != ""):
			f.why = "use 1–64 ascii letters, digits, - or _ · start with a letter or digit"
		}
		return f
	}
	q.perform = func(m *model) tea.Cmd {
		naming := fleetclient.Naming{Mode: "automatic"}
		if name := q.slot.input.text(); name != "" {
			naming = fleetclient.Naming{Mode: "manual", Name: name}
		}
		request := fleetclient.Request{Operation: "rename", Ref: row.Session.Ref.Reference, ExpectedNaming: &expected, Naming: &naming}
		subject := m.barFrame.facts.subject
		return m.execute(request, subject, "renaming "+subject+"…")
	}
	return q
}

func (m *model) newGroup(row fleetclient.Row) *question {
	value := row.Session.Group.String()
	opener := m.barSubject(row)
	q := &question{verb: "move", slot: &slot{
		kind: textSlot, label: "to group", placeholder: "none", input: newField(value, textedit.Line, nil),
	}}
	q.check = func(m *model) barFacts {
		current, f := m.boundSubject(row.Session.Ref.SessionRef(), opener, nil)
		if current == nil {
			return f
		}
		text := q.slot.input.text()
		label, err := group.ParseDraft(text)
		if text != "" {
			f.label = "to new group"
		}
		groups := fleetclient.ObservedGroups(m.peers)
		f.options = make([]barOption, 0, len(groups))
		for _, g := range groups {
			if g.IsUnassigned() {
				continue
			}
			f.options = append(f.options, barOption{key: g.String(), label: g.String()})
			if g == label {
				f.label = "to group"
			}
		}
		if f.why != "" {
			return f
		}
		switch {
		case err != nil:
			f.why = "use up to 64 characters · only interior ordinary spaces, no controls"
		case label == current.Session.Group && label.IsUnassigned():
			f.why = "already ungrouped · type a group"
		case label == current.Session.Group:
			f.why = "already in " + label.String() + " · type another group"
		}
		return f
	}
	q.perform = func(m *model) tea.Cmd {
		label, _ := group.ParseDraft(q.slot.input.text())
		request := fleetclient.Request{Operation: "group", Ref: row.Session.Ref.Reference, Group: label}
		subject := m.barFrame.facts.subject
		pending := "moving " + subject + " to " + label.String() + "…"
		if label.IsUnassigned() {
			pending = "ungrouping " + subject + "…"
		}
		return m.execute(request, subject, pending)
	}
	return q
}
