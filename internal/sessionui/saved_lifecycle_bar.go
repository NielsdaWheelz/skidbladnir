package sessionui

import (
	"cmp"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (m *model) askSavedOptions(p *conversationPicker, verb string, options []savedOption) tea.Cmd {
	if len(options) == 0 {
		return m.closeSavedDetail(p)
	}
	choices := make([]barOption, len(options))
	for i, o := range options {
		choices[i] = barOption{key: o.id, label: o.label}
	}
	q := &question{verb: verb, slot: &slot{selected: choices[0]}}
	q.check = func(m *model) barFacts {
		if !m.savedDetailCurrent(p) {
			return barFacts{ended: statusFailure{"saved selection changed"}}
		}
		facts := barFacts{options: choices}
		if p.target != nil {
			facts.subject = p.target.title()
		}
		if i := q.slot.index(choices); i >= 0 {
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
	l := p.lifecycle
	if l == nil || !m.savedDetailCurrent(p) {
		return nil
	}
	if l.problem != "" {
		m.fail(l.problem)
	}
	if l.id != "" || l.current == nil {
		return m.askSavedOptions(p, "visibility", []savedOption{
			{key{label: "check again", act: func(*model) tea.Cmd { return l.send(nil, true) }}, "check"},
		})
	}
	if l.current.State == "deleted" {
		return m.closeSavedDetail(p)
	}
	r := l.current
	type lifecycleChoice struct {
		label  string
		change api.AppLifecycleChange
	}
	var items []lifecycleChoice
	add := func(op, label string) {
		items = append(items, lifecycleChoice{label: label, change: api.AppLifecycleChange{Operation: op}})
	}
	if r.State == "archived" {
		add("restore", "restore conversation")
	} else {
		if r.Read != nil {
			op := "mark-read"
			if *r.Read {
				op = "mark-unread"
			}
			add(op, strings.ReplaceAll(op, "-", " "))
			items[len(items)-1].change.CompletedRevision = r.CompletedRevision
		}
		op, label := "auto-settle-never", "never auto-settle"
		if r.AutoSettleDisabled {
			op, label = "auto-settle-follow", "follow auto-settle settings"
		}
		add(op, label)
		op = "pin"
		if r.PinnedAt != "" {
			op = "unpin"
		}
		add(op, op)
		add("archive", "archive conversation")
		add("regenerate-title", "regenerate title")
		if r.State == "settled" {
			add("unsettle", "return to active")
		} else {
			add("settle", "settle when idle")
			items[len(items)-1].change.ExpectedLatestRunID = r.LatestRunID
			if r.SnoozedUntil != "" {
				add("unsnooze", "wake now")
			}
			add("hour", "snooze for an hour")
			add("tomorrow", "snooze until tomorrow at 9")
			add("time", "choose wake time")
		}
	}
	add("delete", "delete app conversation")
	items[len(items)-1].change.Confirm = true
	undo := slices.Clone(m.triage.lastGroup())
	if label := m.triage.caption(); label != "" {
		add("undo", label)
	}
	choices := make([]barOption, len(items))
	for i, item := range items {
		choices[i] = barOption{key: item.change.Operation, label: item.label}
	}
	q := &question{verb: "visibility", slot: &slot{selected: choices[0]}}
	q.check = func(m *model) barFacts {
		if !m.savedDetailCurrent(p) || p.lifecycle != l || l.current != r {
			return barFacts{ended: statusFailure{"conversation changed · choose it again"}}
		}
		if why := cmp.Or(p.host.refusal(m), m.savedScopeProblem(p.scope)); why != "" {
			return barFacts{ended: statusFailure{why}}
		}
		facts := barFacts{subject: cmp.Or(r.Title, p.target.title()) + " on " + p.scope.machine, options: choices}
		q.destructive = q.slot.selected.key == "delete"
		if q.slot.selected.key == "undo" && !slices.EqualFunc(undo, m.triage.lastGroup(), func(a, b triageAction) bool { return a.id == b.id }) {
			facts.why = "reversible change expired · choose again"
		}
		if q.destructive {
			now := m.currentSaved(*p.target)
			if p.anchor.kind == browserSaved && (now == nil || !savedDeleteSame(p.target.row, now.row)) {
				return barFacts{ended: statusFailure{"saved history changed · choose it again"}}
			}
			facts.note = "app history and side chats · native history kept"
			facts.evidence = []string{facts.note}
		}
		if q.slot.index(choices) < 0 {
			facts.why = "choose an available action"
		}
		return facts
	}
	q.perform = func(m *model) tea.Cmd {
		change := items[q.slot.index(choices)].change
		switch change.Operation {
		case "undo":
			return m.triage.reverse(m.ctx, m.client)
		case "time":
			return m.askSavedWake(p, func(_ *model, at string) tea.Cmd {
				return l.send(&api.AppLifecycleChange{Operation: "snooze", Until: at}, false)
			})
		case "hour", "tomorrow":
			change = l.snoozeChange(change.Operation == "tomorrow")
		}
		return l.send(&change, false)
	}
	m.ask(q)
	return nil
}

func (m *model) settleBrowserLifecycle(p *conversationPicker, r lifecycleReply) tea.Cmd {
	l := r.menu
	reading := l.id == ""
	l.accept(r)
	if reading && m.savedDetailCurrent(p) && p.lifecycle == l {
		return m.askSavedLifecycle(p)
	}
	if m.savedDetailCurrent(p) && l.notice != "" && l.id == "" {
		m.receipt(l.notice)
	}
	if reading {
		return nil
	}
	return tea.Batch(m.readSavedReminders(), m.invalidateSavedCatalog())
}
