package sessionui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type triageAction struct {
	machine, thread, id string
	change              api.AppLifecycleChange
	seen                *api.AppLifecycle
	provider            string
	host                savedHost
}
type triageOutcome struct {
	action  triageAction
	receipt api.AppLifecycleReceipt
	err     error
}
type triageBatch struct {
	notice  *triageNotice
	results []triageOutcome
}
type triageNotice struct {
	messageUntil     time.Time
	undo             []triageAction
	expires          time.Time
	busy             bool
	message, problem string
	retry            []triageAction
}

func (a triageAction) observe(ctx context.Context, c *fleetclient.Client) (api.AppLifecycleReceipt, error) {
	if a.host.route != "" {
		return c.ConversationLifecycleAt(ctx, a.host.authority, a.host.route, a.thread, a.id, nil)
	}
	return c.ConversationLifecycle(ctx, a.machine, a.thread, a.id, nil)
}

func inverseOf(operation string) string {
	switch operation {
	case "settle":
		return "unsettle"
	case "snooze":
		return "unsnooze"
	case "unpin":
		return "pin"
	case "archive":
		return "restore"
	}
	return ""
}
func (n *triageNotice) remember(a triageAction) {
	if n == nil {
		return
	}
	keep := n.undo[:0]
	for _, old := range n.undo {
		if old.machine == a.machine && old.thread == a.thread {
			kind := old.change.Operation
			if a.change.Operation == "reorder-pinned" && kind == "unpin" || a.change.Operation == "archive" || a.change.Operation == "delete" || a.change.Operation == "settle" || a.change.Operation == "pin" && kind != "archive" || a.change.Operation == kind || a.change.Operation == inverseOf(kind) {
				continue
			}
		}
		keep = append(keep, old)
	}
	if !time.Now().Before(n.expires) {
		keep = nil
	}
	n.undo = keep
	if inverseOf(a.change.Operation) != "" && a.change.UndoOf == "" {
		n.undo = append(n.undo, a)
		n.expires = time.Now().Add(5 * time.Second)
	}
}
func (n *triageNotice) lastGroup() []triageAction {
	if n == nil || len(n.undo) == 0 || !time.Now().Before(n.expires) {
		return nil
	}
	i := len(n.undo) - 1
	for i > 0 && n.undo[i-1].change.Operation == n.undo[i].change.Operation {
		i--
	}
	return n.undo[i:]
}
func (n *triageNotice) status() string {
	if n == nil || !n.messageUntil.IsZero() && !time.Now().Before(n.messageUntil) {
		return ""
	}
	return n.message
}

func (n *triageNotice) caption() string {
	if group := n.lastGroup(); len(group) > 0 {
		return fmt.Sprintf("undo %s (%d)", group[0].change.Operation, len(group))
	}
	return ""
}
func (n *triageNotice) run(ctx context.Context, client *fleetclient.Client, actions []triageAction) tea.Cmd {
	if n.busy || len(actions) == 0 {
		return nil
	}
	observing := map[string]bool{}
	for _, a := range n.retry {
		observing[a.id] = true
	}
	n.busy = true
	n.retry, n.problem = nil, ""
	return func() tea.Msg {
		results := make([]triageOutcome, 0, len(actions))
		for _, a := range actions {
			var r api.AppLifecycleReceipt
			var e error
			if observing[a.id] {
				r, e = a.observe(ctx, client)
			} else {
				a.id, e = rememberSavedVisibility(ctx, client, a)
				if e == nil {
					if a.host.route != "" {
						r, e = client.ConversationLifecycleAt(ctx, a.host.authority, a.host.route, a.thread, a.id, &a.change)
					} else {
						r, e = client.EditTriage(ctx, a.machine, a.thread, a.id, a.change, a.seen)
					}
				}
			}
			results = append(results, triageOutcome{a, r, e})
		}
		for i := range results {
			r := &results[i]
			for r.err == nil && r.receipt.State == "pending" {
				select {
				case <-ctx.Done():
					r.err = ctx.Err()
				case <-time.After(500 * time.Millisecond):
					a := r.action
					r.receipt, r.err = a.observe(ctx, client)
				}
			}
		}
		for i := range results {
			r := &results[i]
			r.err = finishSavedVisibility(ctx, client, r.action, r.receipt, r.err)
		}
		return triageBatch{n, results}
	}
}
func (n *triageNotice) reverse(ctx context.Context, client *fleetclient.Client) tea.Cmd {
	group := n.lastGroup()
	if n.busy || len(group) == 0 {
		return nil
	}
	actions := make([]triageAction, 0, len(group))
	for _, a := range group {
		a.change = api.AppLifecycleChange{Operation: inverseOf(a.change.Operation), Selection: a.change.Selection, UndoOf: a.id}
		a.id = newUUID()
		actions = append(actions, a)
	}
	n.undo = n.undo[:len(n.undo)-len(group)]
	return n.run(ctx, client, actions)
}
func (n *triageNotice) accept(msg triageBatch) {
	n.busy = false
	applied, queued, unchanged := 0, 0, 0
	var failed []string
	for _, o := range msg.results {
		switch {
		case o.err != nil:
			failed = append(failed, o.action.thread+" · unconfirmed")
			n.retry = append(n.retry, o.action)
		case o.receipt.TitleOutcome == "unchanged":
			unchanged++
		case o.receipt.State == "refused":
			failed = append(failed, o.action.thread+" · "+o.receipt.Reason)
		default:
			if o.receipt.State == "queued" {
				queued++
			} else {
				applied++
			}
			n.remember(o.action)
		}
	}
	n.problem = ""
	n.message = fmt.Sprintf("applied %d", applied)
	if unchanged > 0 {
		n.message += fmt.Sprintf(" · unchanged %d", unchanged)
	}
	if queued > 0 {
		n.message += fmt.Sprintf(" · waiting to sync %d", queued)
	}
	n.messageUntil = time.Now().Add(5 * time.Second)
	if len(failed) > 0 {
		n.messageUntil = time.Time{}
		n.problem = fmt.Sprintf("%d changes failed · %s", len(failed), strings.Join(failed, ", "))
		if len(msg.results) == 1 {
			n.message = ""
			n.problem = strings.TrimPrefix(failed[0], msg.results[0].action.thread+" · ")
		}
	}
}

func (m *model) bulkConversationKeys(p *conversationPicker) []key {
	keys := []key{{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(*model) tea.Cmd { p.bulk = false; p.bulkCustom = false; return nil }}}
	if m.triage.busy {
		return keys
	}
	if p.bulkCustom {
		return append(keys, key{keys: []string{"enter"}, show: "enter", label: "snooze at local time", act: func(*model) tea.Cmd {
			at, err := time.ParseInLocation("2006-01-02 15:04", p.bulkWake, time.Local)
			if err != nil || !at.After(time.Now()) {
				m.triage.problem = "enter a future local date and time"
				return nil
			}
			p.bulkCustom = false
			return m.runSelected(p, "snooze", at.Format(time.RFC3339))
		}})
	}
	add := func(k, label, op, until string) {
		keys = append(keys, key{keys: []string{k}, show: k, label: label, rank: 1, act: func(*model) tea.Cmd {
			if op == "delete" {
				return m.askBulkHistoryDelete(p)
			}
			return m.runSelected(p, op, until)
		}})
	}
	canSnooze, canSettle, pinned := true, false, false
	for _, selected := range p.selected {
		row := selected.row
		canSnooze = canSnooze && row.Lifecycle.CanQueueSnooze
		canSettle = canSettle || row.Lifecycle.State != "settled"
		pinned = pinned || row.Lifecycle.PinnedAt != ""
	}
	if canSettle {
		add("s", "settle", "settle", "")
	}
	if canSnooze {
		keys = append(keys, key{keys: []string{"c"}, show: "c", label: "choose wake time", act: func(*model) tea.Cmd { p.bulkCustom, p.choice, p.bulkWake = true, "", ""; return nil }})
		add("1", "snooze for an hour", "snooze", "1")
		add("9", "snooze until tomorrow at 9", "snooze", "9")
	}
	if pinned {
		add("p", "unpin", "unpin", "")
	}
	add("u", "mark unread", "mark-unread", "")
	add("t", "regenerate titles", "regenerate-title", "")
	add("d", "delete app histories…", "delete", "")
	return keys
}
func (m *model) runSelected(p *conversationPicker, op, until string) tea.Cmd {
	return m.runSelectedAt(p, op, until, nil)
}

func (m *model) runSelectedAt(p *conversationPicker, op, until string, hosts map[string]savedHost) tea.Cmd {
	if until == "1" || until == "9" {
		now := time.Now()
		wake := now.Add(time.Hour)
		if until == "9" {
			tomorrow := now.AddDate(0, 0, 1)
			wake = time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 9, 0, 0, 0, now.Location())
		}
		until = wake.Format(time.RFC3339)
	}
	var actions []triageAction
	for _, selected := range p.selected {
		if reason := m.savedScopeProblem(selected.scope); reason != "" {
			p.problem = reason
			return nil
		}
		row := selected.row
		if row.Lifecycle == nil {
			p.problem = "visibility changed"
			return nil
		}
		if op == "settle" && row.Lifecycle.State == "settled" || op == "unpin" && row.Lifecycle.PinnedAt == "" {
			continue
		}
		q := api.AppLifecycleChange{Operation: op, Until: until, Selection: &api.SavedConversationScope{Profile: selected.scope.profile, Account: row.Conversation.Account, CWD: row.CWD}}
		if op == "mark-unread" {
			q.CompletedRevision = row.Lifecycle.CompletedRevision
		}
		if op == "delete" {
			q.Confirm = true
		}
		actions = append(actions, triageAction{selected.scope.machine, row.Conversation.Thread, newUUID(), q, row.Lifecycle, selected.scope.provider, hosts[selected.scope.machine]})
	}
	p.bulk, p.selected = false, nil
	m.savedBrowser.selected = nil
	p.screen, p.choice = "actions", ""
	return m.triage.run(m.ctx, m.client, actions)
}

type triageSynced bool

func syncTriage(ctx context.Context, client *fleetclient.Client) tea.Cmd {
	return func() tea.Msg {
		if client.SyncTriage(ctx) {
			return triageSynced(true)
		}
		return nil
	}
}
