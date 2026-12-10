package sessionui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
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
		kind: textSlot, label: "to", placeholder: "automatic title", text: value, caret: utf8.RuneCountInString(value),
	}}
	q.check = func(m *model) barFacts {
		current, f := m.boundSubject(row.Session.Ref.SessionRef(), opener, nil)
		if current == nil || f.why != "" {
			return f
		}
		name := q.slot.text
		switch {
		case expected != current.Session.Naming():
			f.ended = statusFailure{opener + " was renamed meanwhile · press r to try again"}
		case name == "" && expected.Mode == "automatic":
			f.why = "already automatic · type a name"
		case name != "" && name == expected.Name:
			f.why = "already named " + name + " · type a new name"
		case utf8.RuneCountInString(name) > 64:
			f.why = "64 characters at most · shorten it"
		default:
			for i, c := range name {
				if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
					continue
				}
				if i == 0 {
					f.why = "start with a letter or digit"
					break
				}
				if c != '-' && c != '_' {
					f.why = fmt.Sprintf("%q isn't allowed · use letters, digits, - or _", c)
					break
				}
			}
		}
		return f
	}
	q.perform = func(m *model) tea.Cmd {
		naming := fleetclient.Naming{Mode: "automatic"}
		if name := q.slot.text; name != "" {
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
		kind: textSlot, label: "to group", placeholder: "none", text: value, caret: utf8.RuneCountInString(value),
	}}
	q.check = func(m *model) barFacts {
		current, f := m.boundSubject(row.Session.Ref.SessionRef(), opener, nil)
		if current == nil {
			return f
		}
		text := q.slot.text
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
			switch {
			case utf8.RuneCountInString(text) > 64:
				f.why = "64 characters at most · shorten it"
			case strings.HasPrefix(text, " ") || strings.HasSuffix(text, " "):
				f.why = "no space at the start or end · trim it"
			default:
				f.why = "only plain spaces · remove tabs and controls"
			}
		case label == current.Session.Group:
			if label.IsUnassigned() {
				f.why = "already ungrouped · type a group"
			} else {
				f.why = "already in " + label.String() + " · type another group"
			}
		}
		return f
	}
	q.perform = func(m *model) tea.Cmd {
		label, _ := group.ParseDraft(q.slot.text)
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

func (m *model) metadataFailure(msg actionMsg, host int) statusResult {
	r, subject, failure := msg.request, msg.subject, msg.result.Error
	if failure.Dispatch == "unknown" {
		if r.Operation == "rename" {
			return statusUnconfirmed{"rename of " + subject + " unconfirmed · check its name in the list"}
		}
		return statusUnconfirmed{"group change for " + subject + " unconfirmed · check the list"}
	}
	problem := fleetview.ErrorMessage(*failure, r)
	verb := "move"
	if r.Operation == "rename" {
		verb = "rename"
	}
	switch failure.Code {
	case "SessionNotFound":
		return statusReceipt{subject + " is gone"}
	case "SessionNameChanged":
		return statusFailure{subject + " was renamed meanwhile · press r to try again"}
	case "SessionNameConflict":
		label := r.Ref.Machine
		if host >= 0 {
			label = m.peers[host].Label
		}
		problem = label + " already has " + r.Naming.Name
	}
	return statusFailure{"can't " + verb + " " + subject + " · " + problem}
}
