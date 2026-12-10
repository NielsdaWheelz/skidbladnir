package sessionui

import (
	"cmp"
	"context"
	"errors"

	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type lifecycleMenu struct {
	window                               *windowStatus
	operation                            statusOperation
	browser                              *model
	host                                 savedHost
	undo                                 *triageNotice
	ctx                                  context.Context
	client                               *fleetclient.Client
	machine, thread, provider            string
	current                              *api.AppLifecycle
	selection                            *api.SavedConversationScope
	id                                   string
	change                               *api.AppLifecycleChange
	busy, custom, missing, confirmDelete bool
	clock, sampled                       time.Time
	date                                 field
	notice, problem                      string
}
type lifecycleReply struct {
	operation statusOperation
	menu      *lifecycleMenu
	result    api.AppLifecycleReceipt
	err       error
}

func (l *lifecycleMenu) send(change *api.AppLifecycleChange, observe bool) tea.Cmd {
	if l.busy {
		return nil
	}
	l.busy, l.missing, l.problem = true, false, ""
	if change != nil || observe && l.change != nil {
		if l.window == nil && l.browser != nil {
			l.window = &l.browser.status
		}
		if l.window != nil {
			l.operation = l.window.begin()
		}
	}
	if change != nil {
		if l.browser != nil {
			scope := retainedScope{l.machine, l.selection.Profile, l.provider, l.selection.Account}
			if why := l.browser.savedScopeProblem(scope); why != "" {
				l.busy = false
				l.problem = why
				return nil
			}
		}
		change.Selection = l.selection
		a := triageAction{l.machine, l.thread, newUUID(), *change, l.current, l.provider, l.host}
		id, err := rememberSavedVisibility(l.ctx, l.client, a)
		if err != nil {
			l.busy = false
			l.problem = "could not save local reminder · change not sent"
			return nil
		}
		l.change, l.id = change, id
	}
	id, q := l.id, l.change
	if observe {
		q = nil
	}
	op, seen := l.operation, l.current
	if q != nil && l.window != nil {
		l.window.track(op)
	}
	request := func() tea.Msg {
		var result api.AppLifecycleReceipt
		var err error
		if q != nil {
			switch {
			case l.host.route == "":
				result, err = l.client.EditTriage(l.ctx, l.machine, l.thread, id, *q, seen)
			case q.Operation == "delete":
				result, err = l.client.ConversationLifecycleAt(l.ctx, l.host.authority, l.host.route, l.thread, id, q)
			default:
				result, err = l.client.EditTriageAt(l.ctx, l.host.authority, l.host.route, l.thread, id, *q, seen)
			}
			err = finishSavedVisibility(l.ctx, l.client, triageAction{l.machine, l.thread, id, *q, seen, l.provider, l.host}, result, err)
		} else if local, ok := l.client.PendingTriages(l.ctx, l.machine)[l.thread]; id == "" && ok {
			result = local
		} else if l.host.route != "" {
			result, err = l.client.ConversationLifecycleAt(l.ctx, l.host.authority, l.host.route, l.thread, id, nil)
		} else {
			result, err = l.client.ConversationLifecycle(l.ctx, l.machine, l.thread, id, nil)
		}
		return lifecycleReply{op, l, result, err}
	}
	if change != nil && l.browser != nil {
		return tea.Batch(l.browser.readSavedReminders(), request)
	}
	return request
}
func (l *lifecycleMenu) accept(r lifecycleReply) {
	if !l.busy || r.operation != l.operation {
		return
	}
	if l.window != nil && l.change != nil {
		operation := l.operation
		defer func() {
			if l.problem != "" {
				l.window.finish(operation, statusFailure{l.problem})
			} else {
				l.window.finish(operation, nil)
			}
		}()
	}
	l.busy = false
	if r.err != nil {
		var failure *fleetclient.Failure
		if l.id != "" && errors.As(r.err, &failure) && failure.Code == "LifecycleNotFound" {
			l.missing = true
			l.problem = "the host has no record of this change"
		} else if l.id != "" {
			l.problem = "change unconfirmed · check again"
		} else {
			l.problem = "visibility unavailable · check again"
		}
		return
	}
	if l.id != "" && l.change != nil && r.result.ID == l.id && (r.result.State == "applied" || r.result.State == "queued") {
		l.undo.remember(triageAction{l.machine, l.thread, l.id, *l.change, l.current, l.provider, l.host})
	}
	if r.result.Lifecycle != nil && r.result.State != "queued" {
		if serverTime, err := time.Parse(time.RFC3339Nano, r.result.Lifecycle.ObservedAt); err == nil {
			l.clock, l.sampled = serverTime, time.Now()
		}
	}
	if r.result.State == "pending" {
		l.notice = "generating title · press r to check"
		return
	}
	l.id, l.change = "", nil
	l.current, l.notice = r.result.Lifecycle, r.result.Reason
	if r.result.State == "refused" {
		l.problem, l.notice = l.notice, ""
		if l.problem == "" {
			l.problem = "change refused"
		}
	}
}
func lifecycleLabel(s *api.AppLifecycle) string {
	if s == nil {
		return ""
	}
	if s.State == "snoozed" {
		if until, e := time.Parse(time.RFC3339Nano, s.SnoozedUntil); e == nil {
			return "snoozed until " + until.Local().Format("Mon 2 Jan 15:04")
		}
	}
	return s.State
}
func (l *lifecycleMenu) problemText() string {
	if l.problem == "" && l.undo != nil {
		return l.undo.problem
	}
	return l.problem
}
func (l *lifecycleMenu) lines(width int) []line {
	lines := []line{{{text: "conversation visibility"}}}
	add := func(texts ...string) {
		for _, text := range texts {
			lines = append(lines, line{{text: text}})
		}
	}
	if l.current != nil {
		add(lifecycleLabel(l.current))
		switch l.current.State {
		case "deleted":
		case "archived":
			add("restore before reopening or sending.")
		case "snoozed":
			add("work keeps running.", "agent history → snoozed", "wake now returns it to active.")
		case "settled":
			add("find this chat in the settled section or in agent history.")
		default:
			add("snooze keeps work running.", "settle closes the idle session.", "find both in saved conversations.")
		}
	}
	if label := l.undo.caption(); label != "" {
		add("u   " + label)
	}
	if message := l.undo.status(); message != "" {
		add(message)
	}

	if l.busy {
		add("checking…")
		return lines
	}
	if l.missing {
		add("r   check again", "esc back")
		return lines
	}
	if l.id != "" || l.current == nil {
		add("r   check again", "esc back")
		return lines
	}
	if l.current.State == "deleted" {
		add("esc back")
		return lines
	}
	if l.confirmDelete {
		add("attached side chats will be deleted. native provider history is kept.")
		return lines
	}
	if l.custom {
		add("wake at · local date and time")
		lines = append(lines, l.date.paint(width, 1, true, nil)...)
		add("yyyy-mm-dd hh:mm · enter to snooze · esc back")
		return lines
	}
	if l.current.State == "archived" {
		add("a   restore conversation", "d   delete app conversation", "esc back")
		return lines
	}
	if l.current.Read != nil && l.selection != nil {
		label := "mark read"
		if *l.current.Read {
			label = "mark unread"
		}
		add("m   " + label)
	}
	auto := "never auto-settle this conversation"
	if l.current.AutoSettleDisabled {
		auto = "follow auto-settle settings"
	}
	add("t   " + auto)
	pin := "pin"
	if l.current.PinnedAt != "" {
		pin = "unpin"
	}
	add("p   "+pin, "a   archive conversation", "d   delete app conversation", "g   regenerate title")
	if l.current.State == "settled" {
		add("s   return to active")
	} else {
		add("s   settle when idle")
		if l.current.SnoozedUntil != "" {
			add("w   wake now")
		}
		add("1   snooze for an hour", "9   snooze until tomorrow at 9", "c   choose wake time")
	}
	add("esc back")
	return lines
}
func (l *lifecycleMenu) deleteQuestion() statusQuestion {
	return statusQuestion{text: "delete " + cmp.Or(l.current.Title, l.thread) + " and its side chats?", yes: "enter", bodyFits: true}
}
func (l *lifecycleMenu) key(k tea.KeyPressMsg, browser *model) (tea.Cmd, bool) {
	key := k.String()
	editing := l.custom && !l.busy && (l.undo == nil || !l.undo.busy)
	if l.custom && !editing && key == "ctrl+c" {
		return nil, false
	}
	if editing {
		if key == "ctrl+c" && l.date.clear() {
			browser.selectField(nil)
			browser.status.publish(statusReceipt{"cleared · cmd+z restores"})
			return nil, false
		}
		if input := l.date.key(tea.Key(k)); input.handled {
			return browser.fieldEffect(&l.date, input), false
		}
	}
	if key == "esc" || key == "ctrl+c" || l.confirmDelete && key == "n" {
		if l.confirmDelete {
			l.confirmDelete = false
			return nil, false
		}
		if l.custom {
			l.custom = false
			browser.selectField(nil)
			return nil, false
		}
		return nil, true
	}
	if l.busy || l.undo != nil && l.undo.busy {
		return nil, false
	}
	if l.confirmDelete {
		if key != "enter" || !browser.statusCanConfirm() {
			return nil, false
		}
		l.confirmDelete = false
		return l.send(&api.AppLifecycleChange{Operation: "delete", Confirm: true}, false), false
	}
	if l.custom {
		if key != "enter" {
			return nil, false
		}
		t, err := time.ParseInLocation("2006-01-02 15:04", l.date.text(), time.Local)
		if err != nil || !t.After(time.Now()) {
			l.problem = "enter a future local date and time"
			return nil, false
		}
		l.custom = false
		browser.selectField(nil)
		l.notice = ""
		return l.send(&api.AppLifecycleChange{Operation: "snooze", Until: t.Format(time.RFC3339)}, false), false
	}
	if key == "u" && l.undo != nil {
		return l.undo.reverse(l.ctx, l.client), false
	}
	if key == "r" {
		return l.send(nil, true), false
	}
	if l.current == nil || l.id != "" {
		return nil, false
	}
	if l.current.State == "deleted" {
		return nil, false
	}

	if key == "d" {
		l.confirmDelete = true
		return nil, false
	}
	q := api.AppLifecycleChange{}
	if l.current.State == "archived" && key != "a" {
		return nil, false
	}
	switch key {
	case "g":
		q.Operation = "regenerate-title"
	case "t":
		q.Operation = "auto-settle-never"
		if l.current.AutoSettleDisabled {
			q.Operation = "auto-settle-follow"
		}
	case "a":
		q.Operation = "archive"
		if l.current.State == "archived" {
			q.Operation = "restore"
		}
	case "m":
		if l.current.Read == nil || l.selection == nil {
			return nil, false
		}
		q.Operation = "mark-read"
		if *l.current.Read {
			q.Operation = "mark-unread"
		}
		q.CompletedRevision = l.current.CompletedRevision
	case "p":
		q.Operation = "pin"
		if l.current.PinnedAt != "" {
			q.Operation = "unpin"
		}
	case "s":
		q.Operation = "settle"
		q.ExpectedLatestRunID = l.current.LatestRunID
		if l.current.State == "settled" {
			q.Operation = "unsettle"
			q.ExpectedLatestRunID = ""
		}
	case "w":
		if l.current.SnoozedUntil == "" {
			return nil, false
		}
		q.Operation = "unsnooze"
	case "1", "9", "c":
		if l.current.State == "settled" {
			return nil, false
		}
		if key == "c" {
			l.date = newField("", textedit.Line, func(text string) bool {
				return len(text) <= 16 && strings.IndexFunc(text, func(r rune) bool {
					return !strings.ContainsRune("0123456789- :", r)
				}) < 0
			})
			l.custom = true
			l.notice = ""
			return nil, false
		}
		q = l.snoozeChange(key == "9")
	default:
		return nil, false
	}
	return l.send(&q, false), false
}

func (l *lifecycleMenu) snoozeChange(tomorrow bool) api.AppLifecycleChange {
	now := time.Now()
	if !l.clock.IsZero() {
		now = l.clock.Add(time.Since(l.sampled)).Local()
	}
	until := now.Add(time.Hour)
	if tomorrow {
		future := now.AddDate(0, 0, 1)
		until = time.Date(future.Year(), future.Month(), future.Day(), 9, 0, 0, 0, now.Location())
	}
	return api.AppLifecycleChange{Operation: "snooze", Until: until.Format(time.RFC3339)}
}
