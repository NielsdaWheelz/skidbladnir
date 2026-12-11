package sessionui

import (
	"cmp"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (m *model) askSavedOptions(p *conversationPicker, options []savedOption) tea.Cmd {
	if len(options) == 0 {
		return m.closeSavedDetail(p)
	}
	choices := make([]barOption, len(options))
	for i, o := range options {
		choices[i] = barOption{key: o.id, label: o.label}
	}
	q := &question{slot: &slot{selected: choices[0]}}
	q.check = func(m *model) barFacts {
		if !m.savedDetailCurrent(p) {
			return barFacts{ended: statusFailure{"saved selection changed"}}
		}
		facts := barFacts{options: choices}
		if p.target != nil {
			facts.subject = p.target.title()
		}
		q.verb = "visibility"
		if i := q.slot.index(choices); i >= 0 {
			q.verb = options[i].verb
			if options[i].can != nil {
				facts.why = options[i].can(m)
			}
		} else {
			facts.why = "choose an available action"
		}
		return facts
	}
	q.perform = func(m *model) tea.Cmd {
		return options[q.slot.index(choices)].act(m)
	}
	m.ask(q)
	return nil
}

func (m *model) askSavedLifecycle(p *conversationPicker) tea.Cmd {
	l, target := p.lifecycle, p.target
	if l == nil || target == nil || !m.savedDetailCurrent(p) {
		return nil
	}
	if l.problem != "" {
		m.fail(l.problem)
	}
	if l.id != "" || l.current == nil || l.problem != "" {
		return m.askSavedOptions(p, []savedOption{
			{key: key{label: "check again", act: func(*model) tea.Cmd { return l.send(nil) }}, id: "check", verb: "check"},
		})
	}
	if l.current.State == "deleted" {
		return m.closeSavedDetail(p)
	}
	r := l.current
	items := lifecycleChoices(r)
	undo := slices.Clone(m.triage.lastGroup())
	if label := m.triage.caption(); label != "" {
		items = append(items, lifecycleChoice{label, api.AppLifecycleChange{Operation: "undo"}})
	}
	choices := make([]barOption, len(items))
	for i, item := range items {
		choices[i] = barOption{key: item.change.Operation, label: item.label}
	}
	const deletion = "app history and side chats · native history kept"
	factsFor := func(m *model, deleting bool) barFacts {
		if !m.savedDetailCurrent(p) || p.target != target || p.lifecycle != l ||
			l.current != r || l.busy || l.id != "" || l.problem != "" {
			return barFacts{ended: statusFailure{"conversation changed · choose it again"}}
		}
		if why := cmp.Or(l.host.refusal(m), m.savedScopeProblem(target.scope)); why != "" {
			return barFacts{ended: statusFailure{why}}
		}
		if deleting && p.anchor.kind == browserSaved {
			now := m.currentSaved(*target)
			if now == nil || !savedDeleteSame(target.row, now.row) {
				return barFacts{ended: statusFailure{"saved history changed · choose it again"}}
			}
		}
		return barFacts{subject: cmp.Or(r.Title, target.title()) + " on " + target.scope.machine}
	}
	q := &question{slot: &slot{selected: choices[0]}}
	q.check = func(m *model) barFacts {
		op := q.slot.selected.key
		facts := factsFor(m, op == "delete")
		facts.options = choices
		if op == "delete" {
			facts.note = deletion
		}
		if op == "undo" && !slices.EqualFunc(undo, m.triage.lastGroup(), func(a, b triageAction) bool { return a.id == b.id }) {
			facts.why = "reversible change expired · choose again"
		}
		q.verb = "visibility"
		if q.slot.index(choices) < 0 {
			facts.why = "choose an available action"
		} else {
			q.verb = savedLifecycleVerb(op)
		}
		return facts
	}
	q.perform = func(m *model) tea.Cmd {
		change := items[q.slot.index(choices)].change
		switch change.Operation {
		case "undo":
			return m.triage.reverse(m.ctx, m.client)
		case "delete":
			m.ask(&question{verb: "delete", destructive: true, check: func(m *model) barFacts {
				facts := factsFor(m, true)
				facts.evidence = []string{"#" + shortID(l.thread) + " · " + deletion}
				if p.live != nil {
					facts.why = "close this session and wait for confirmed retirement first"
				}
				return facts
			}, perform: func(*model) tea.Cmd { return l.send(&change) }})
			return nil
		case "time":
			return m.askSavedWake(p, func(_ *model, at string) tea.Cmd {
				return l.send(&api.AppLifecycleChange{Operation: "snooze", Until: at})
			})
		case "hour", "tomorrow":
			change = l.snoozeChange(change.Operation == "tomorrow")
		}
		return l.send(&change)
	}
	m.ask(q)
	return nil
}

func savedLifecycleVerb(operation string) string {
	switch operation {
	case "time":
		return "choose time"
	case "auto-settle-never":
		return "disable auto-settle"
	case "auto-settle-follow":
		return "follow auto-settle settings"
	case "unsnooze":
		return "wake"
	case "unsettle":
		return "reactivate"
	default:
		return lifecycleVerb(operation)
	}
}

func (m *model) settleBrowserLifecycle(p *conversationPicker, r lifecycleReply) tea.Cmd {
	l := r.menu
	reading := l.change == nil
	l.accept(r)
	if reading && m.savedDetailCurrent(p) && p.lifecycle == l {
		return m.askSavedLifecycle(p)
	}
	if reading {
		return nil
	}
	return tea.Batch(m.readSavedReminders(), m.invalidateSavedCatalog())
}
