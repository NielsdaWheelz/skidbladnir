package sessionui

import (
	"cmp"
	"reflect"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (p *passageView) visibilityScope() api.SavedConversationScope {
	return api.SavedConversationScope{Profile: p.profile, Account: p.latest.Conversation.Account, CWD: cmp.Or(p.latest.WorkspaceCWD, p.cwd)}
}

func (p *passageView) openVisibility() tea.Cmd {
	m := p.browser
	if m.bar != nil || p.latest.Conversation == nil || p.latest.Lifecycle == nil {
		return nil
	}
	subject, scope := *p.latest.Conversation, p.visibilityScope()
	if !api.ValidUUID(subject.Thread) || !api.ValidSHA256(scope.Account) || scope.Profile == "" || scope.CWD == "" {
		p.fail("conversation visibility scope unavailable")
		return nil
	}
	host, why := m.currentSavedHost(p.ref.Machine)
	if why != "" {
		host = savedHost{api.HostIdentity{Host: p.ref.Machine, StoreIncarnation: p.visitStore}, p.client.CurrentRoute(p.ref.Machine)}
	}
	if p.live != nil {
		address := p.live.Address
		if host.authority.Host != address.Host || host.authority.Enrollment != "" && host.authority.Enrollment != address.Enrollment || p.visitStore != "" && host.authority.StoreIncarnation != p.visitStore {
			p.fail("conversation host changed · reopen it")
			return nil
		}
		host.authority.Enrollment = address.Enrollment
	}
	if host.route == "" || !p.legacyActionsAllowed() {
		p.fail("conversation host changed · reopen it")
		return nil
	}
	l, seen := p.lifecycle, *p.latest.Lifecycle
	seen.ObservedAt = ""
	same := l != nil && l.thread == subject.Thread && l.provider == subject.Provider && l.host == host && *l.selection == scope
	if same && l.current != nil && l.current.State == "deleted" {
		p.fail("conversation deleted")
		return nil
	}
	read := !same || !l.busy && l.id == ""
	if read {
		l = &lifecycleMenu{window: &m.status, undo: p.triage, ctx: p.ctx, client: p.client, host: host,
			machine: p.ref.Machine, thread: subject.Thread, provider: subject.Provider, selection: &scope, current: p.latest.Lifecycle}
		p.lifecycle = l
	}
	guard := func() string {
		if p.lifecycle != l || p.latest.Conversation == nil || *p.latest.Conversation != subject || p.visibilityScope() != scope || p.latest.Lifecycle == nil || p.client.CurrentRoute(p.ref.Machine) != host.route || !p.legacyActionsAllowed() {
			return "conversation or host changed · reopen visibility"
		}
		latest := *p.latest.Lifecycle
		latest.ObservedAt = ""
		if !reflect.DeepEqual(latest, seen) {
			return "conversation visibility changed · reopen it"
		}
		return ""
	}
	m.status.begin()
	p.askVisibility(l, guard)
	if read && m.bar != nil {
		return l.send(nil)
	}
	return nil
}

func (p *passageView) askVisibility(l *lifecycleMenu, guard func() string) {
	action := &slot{}
	wake := &slot{kind: textSlot, label: "until", placeholder: "yyyy-mm-dd hh:mm", steps: true}
	q := &question{verb: "visibility", slot: action}
	var picked api.AppLifecycleChange
	var title string
	q.check = func(*model) barFacts {
		if why := guard(); why != "" {
			return barFacts{ended: statusFailure{why}}
		}
		facts := barFacts{subject: cmp.Or(p.name, l.thread)}
		if l.current != nil {
			facts.subject = cmp.Or(l.current.Title, facts.subject)
			if l.current.State == "deleted" {
				return barFacts{ended: statusFailure{"conversation deleted"}}
			}
		}
		title = facts.subject
		var items []lifecycleChoice
		if l.id != "" || l.current == nil || l.problem != "" {
			items = []lifecycleChoice{{"check again", api.AppLifecycleChange{Operation: "check"}}}
			facts.note = l.problem
		} else {
			items = lifecycleChoices(l.current)
			if group := l.undo.lastGroup(); len(group) == 1 && group[0].machine == l.machine && group[0].thread == l.thread && group[0].host == l.host &&
				group[0].change.Selection != nil && *group[0].change.Selection == *l.selection {
				items = append(items, lifecycleChoice{l.undo.caption(), api.AppLifecycleChange{Operation: "undo"}})
				facts.grant = group[0].id
			}
		}
		for _, item := range items {
			facts.options = append(facts.options, barOption{key: item.change.Operation, label: item.label})
		}
		if action.selected.key == "" && action.query == "" {
			action.selected = facts.options[0]
		}
		q.verb = "visibility"
		picked = api.AppLifecycleChange{}
		if i := action.index(facts.options); i >= 0 {
			picked = items[i].change
			q.verb = strings.ReplaceAll(picked.Operation, "-", " ")
			switch picked.Operation {
			case "hour", "tomorrow", "time":
				q.verb = "snooze"
			case "delete":
				q.verb = "review"
			}
		} else {
			facts.why = "choose an available action"
		}
		if picked.Operation == "time" {
			if !action.steps {
				action.steps = true
				q.slots, q.slot = []*slot{action, wake}, wake
			}
			if until := localWakeTime(wake.text()); until != "" {
				picked = api.AppLifecycleChange{Operation: "snooze", Until: until}
			} else {
				facts.why = "enter a future local date and time"
			}
			if q.slot == wake {
				facts.options = nil
			} else if wake.text() != "" {
				facts.evidence = []string{"local wake time " + wake.text()}
			}
		} else if action.steps {
			action.steps = false
			q.slots, q.slot = nil, action
		}
		if l.busy || l.undo != nil && l.undo.busy {
			facts.why = "checking conversation visibility…"
		}
		return facts
	}
	q.perform = func(*model) tea.Cmd {
		switch picked.Operation {
		case "check":
			return l.send(nil)
		case "undo":
			return l.undo.reverse(l.ctx, l.client)
		case "delete":
			confirm := &question{verb: "delete", destructive: true}
			confirm.check = func(*model) barFacts {
				if why := guard(); why != "" {
					return barFacts{ended: statusFailure{why}}
				}
				return barFacts{subject: title, evidence: []string{"app history and side chats · native history kept"}}
			}
			confirm.perform = func(*model) tea.Cmd { return l.send(&picked) }
			p.askInBar(confirm)
			return nil
		case "hour", "tomorrow":
			picked = l.snoozeChange(picked.Operation == "tomorrow")
		}
		return l.send(&picked)
	}
	p.askInBar(q)
}
