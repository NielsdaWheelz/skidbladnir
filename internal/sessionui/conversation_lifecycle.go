package sessionui

import (
	"context"
	"errors"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type lifecycleMenu struct {
	window                    *windowStatus
	operation                 statusOperation
	browser                   *model
	host                      savedHost
	undo                      *triageNotice
	ctx                       context.Context
	client                    *fleetclient.Client
	machine, thread, provider string
	current                   *api.AppLifecycle
	selection                 *api.SavedConversationScope
	id                        string
	change                    *api.AppLifecycleChange
	busy                      bool
	clock, sampled            time.Time
	notice, problem           string
}
type lifecycleReply struct {
	operation statusOperation
	menu      *lifecycleMenu
	id        string
	result    api.AppLifecycleReceipt
	err       error
}

func (l *lifecycleMenu) send(change *api.AppLifecycleChange) tea.Cmd {
	if l.busy {
		return nil
	}
	l.busy, l.problem, l.notice = true, "", ""
	if l.window == nil && l.browser != nil {
		l.window = &l.browser.status
	}
	if l.window != nil {
		copy := "checking conversation visibility…"
		if change != nil {
			copy = "updating conversation visibility…"
		}
		l.operation = l.window.beginWork(copy)
	}
	if change != nil {
		if l.browser != nil {
			scope := retainedScope{l.machine, l.selection.Profile, l.provider, l.selection.Account}
			if why := l.browser.savedScopeProblem(scope); why != "" {
				l.busy = false
				l.problem = why
				l.window.finish(l.operation, statusFailure{why})
				return nil
			}
		}
		request := *change
		request.Selection = l.selection
		l.change = &request
		change = &request
	}
	id, q := l.id, change
	op, seen := l.operation, l.current
	return func() tea.Msg {
		var result api.AppLifecycleReceipt
		var err error
		if q != nil {
			a := triageAction{l.machine, l.thread, "", *q, seen, l.provider, l.host}
			id, err = rememberSavedVisibility(l.ctx, l.client, a)
			if err != nil {
				return lifecycleReply{op, l, "", result, err}
			}
			if q.Operation == "delete" && l.browser != nil {
				result, err = l.client.ConversationLifecycleAt(l.ctx, l.host.authority, l.host.route, l.thread, id, q)
			} else {
				result, err = l.client.EditTriageAt(l.ctx, l.host.authority, l.host.route, l.thread, id, *q, seen)
			}
			a.id = id
			err = finishSavedVisibility(l.ctx, l.client, a, result, err)
		} else if local, ok := l.client.PendingTriages(l.ctx, l.machine)[l.thread]; id == "" && ok {
			result = local
		} else {
			result, err = l.client.ConversationLifecycleAt(l.ctx, l.host.authority, l.host.route, l.thread, id, nil)
		}
		return lifecycleReply{op, l, id, result, err}
	}
}
func (l *lifecycleMenu) accept(r lifecycleReply) {
	if !l.busy || r.operation != l.operation {
		return
	}
	if l.window != nil {
		operation := l.operation
		defer func() {
			if l.problem != "" {
				l.window.finish(operation, statusFailure{l.problem})
			} else if l.notice != "" {
				l.window.finish(operation, statusReceipt{l.notice})
			} else {
				l.window.finish(operation, nil)
			}
		}()
	}
	l.busy = false
	l.id = r.id
	if r.err != nil {
		failure, _ := errors.AsType[*fleetclient.Failure](r.err)
		if l.id == "" && l.change != nil {
			l.change = nil
			l.problem = "could not save local reminder · change not sent"
		} else if l.id != "" && failure != nil && failure.Code == "LifecycleNotFound" {
			l.id, l.change = "", nil
			l.problem = "the host has no record of this change"
		} else if l.id != "" && failure != nil && failure.Code == "LifecycleWriterLive" {
			l.id, l.change = "", nil
			l.problem = "close this session and wait for confirmed retirement first"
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
		l.notice = "generating title · choose check again"
		return
	}
	change := l.change
	l.id, l.change = "", nil
	l.current, l.notice = r.result.Lifecycle, r.result.Reason
	if change != nil && r.result.State == "applied" && l.notice == "" {
		l.notice = "updated conversation visibility"
	}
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

type lifecycleChoice struct {
	label  string
	change api.AppLifecycleChange
}

func lifecycleVerb(operation string) string {
	switch operation {
	case "hour", "tomorrow", "time":
		return "snooze"
	case "delete":
		return "review"
	default:
		return strings.ReplaceAll(operation, "-", " ")
	}
}

func lifecycleChoices(r *api.AppLifecycle) []lifecycleChoice {
	var items []lifecycleChoice
	add := func(op, label string) {
		items = append(items, lifecycleChoice{label: label, change: api.AppLifecycleChange{Operation: op}})
	}
	if r.State == "archived" {
		add("restore", "restore conversation")
	} else {
		if r.Read != nil && r.CompletedRevision != "" {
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
	return items
}

func localWakeTime(input string) string {
	const layout = "2006-01-02 15:04"
	at, err := time.ParseInLocation(layout, input, time.Local)
	if err != nil || at.Format(layout) != input || !at.After(time.Now()) {
		return ""
	}
	return at.Format(time.RFC3339)
}
