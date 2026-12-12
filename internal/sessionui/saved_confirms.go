package sessionui

import (
	"cmp"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type savedHost struct {
	authority api.HostIdentity
	route     string
}

func (m *model) currentSavedHost(machine string) (savedHost, string) {
	i := m.peerIndex(machine)
	if i < 0 || i >= len(m.inventoryLanes) || m.inventoryLanes[i] == nil ||
		!m.peers[i].OK || m.peers[i].LifecycleAuthority == nil {
		return savedHost{}, "machine inventory unavailable"
	}
	route := m.inventoryLanes[i].route
	if route == "" || route != m.client.CurrentRoute(machine) {
		return savedHost{}, "host changed · choose the row again"
	}
	return savedHost{m.peers[i].LifecycleAuthority.HostIdentity, route}, ""
}

func (h savedHost) refusal(m *model) string {
	now, why := m.currentSavedHost(h.authority.Host)
	if why != "" {
		return why
	}
	if now != h {
		return "host changed · choose the row again"
	}
	return ""
}

func (m *model) currentSaved(s retainedSelection) *retainedSelection {
	c := m.savedBrowser.catalog
	if c == nil {
		return nil
	}
	for _, source := range c.sources {
		if source.scope != s.scope {
			continue
		}
		for _, r := range source.observed().rows {
			if r.identity() == s.identity() {
				return &r.retainedSelection
			}
		}
	}
	return nil
}

func savedDeleteSame(before, now api.AgentConversationRow) bool {
	if before.Conversation != now.Conversation || before.CWD != now.CWD ||
		before.Name != now.Name || before.UpdatedAt != now.UpdatedAt ||
		before.Archived != now.Archived || before.DeleteArchivedTree != now.DeleteArchivedTree {
		return false
	}
	if before.Lifecycle == nil || now.Lifecycle == nil {
		return before.Lifecycle == nil && now.Lifecycle == nil
	}
	a, b := before.Lifecycle, now.Lifecycle
	return a.State == b.State && a.CompletedRevision == b.CompletedRevision && a.LatestRunID == b.LatestRunID
}

func (m *model) askNativeHistoryDelete(p *conversationPicker) tea.Cmd {
	if p.target == nil || !p.target.row.Archived || !p.target.row.DeleteArchivedTree {
		return nil
	}
	s := *p.target
	host, why := m.currentSavedHost(s.scope.machine)
	if why != "" {
		m.fail(why)
		return nil
	}
	q := &question{verb: "delete", destructive: true}
	q.check = func(m *model) barFacts {
		if why := cmp.Or(host.refusal(m), m.savedScopeProblem(s.scope)); why != "" {
			return barFacts{ended: statusFailure{why}}
		}
		now := m.currentSaved(s)
		if now == nil || !savedDeleteSame(s.row, now.row) {
			return barFacts{ended: statusFailure{"saved archive changed · choose it again"}}
		}
		scope := "codex may also delete chats spawned from this one · #" + shortID(s.row.Conversation.Thread)
		return barFacts{subject: s.title() + " on " + s.scope.machine,
			evidence: []string{scope + " · last active " + savedActivity(s.row.UpdatedAt), scope}}
	}
	q.perform = func(m *model) tea.Cmd {
		return m.sendSavedConversation(p, host, s.row, "thread.delete_archived_tree", true)
	}
	m.ask(q)
	return nil
}

func savedActivity(updated string) string {
	if at, err := time.Parse(time.RFC3339Nano, updated); err == nil {
		return strings.ToLower(at.Local().Format("Jan 2 15:04"))
	}
	return "unknown"
}

func (m *model) askBulkHistoryDelete(p *conversationPicker) tea.Cmd {
	selected := slices.Clone(p.selected)
	if len(selected) == 0 {
		return nil
	}
	hosts := make(map[string]savedHost)
	names := make([]string, len(selected))
	for i, s := range selected {
		host, why := m.currentSavedHost(s.scope.machine)
		if why != "" {
			m.fail(why)
			return nil
		}
		hosts[s.scope.machine] = host
		names[i] = s.title() + " on " + s.scope.machine + " #" + shortID(s.row.Conversation.Thread)
	}
	q := &question{verb: "delete", destructive: true}
	q.check = func(m *model) barFacts {
		if m.triage.busy || !reflect.DeepEqual(selected, p.selected) {
			return barFacts{ended: statusFailure{"selected histories changed · choose again"}}
		}
		for _, s := range selected {
			now := m.currentSaved(s)
			if why := cmp.Or(hosts[s.scope.machine].refusal(m), m.savedScopeProblem(s.scope)); why != "" {
				return barFacts{ended: statusFailure{why}}
			}
			if now == nil || now.row.Lifecycle == nil || !savedDeleteSame(s.row, now.row) {
				return barFacts{ended: statusFailure{"selected history changed · choose again"}}
			}
		}
		noun := "histories"
		if len(selected) == 1 {
			noun = "history"
		}
		summary := "app history and side chats · native history kept"
		if len(hosts) > 1 {
			summary = fmt.Sprintf("%d hosts · %s", len(hosts), summary)
		}
		return barFacts{subject: fmt.Sprintf("%d selected app %s", len(selected), noun),
			evidence: []string{strings.Join(names, " · ") + " · " + summary, summary}}
	}
	q.perform = func(m *model) tea.Cmd {
		return m.runSelectedAt(p, "delete", "", hosts)
	}
	m.ask(q)
	return nil
}

func (m *model) askDiscardRecovery(row browserRow) tea.Cmd {
	if row.recovery == nil || (row.recovery.State.Kind != "choose" && row.recovery.State.Kind != "blocked") {
		return nil
	}
	host, why := m.currentSavedHost(row.key.scope.machine)
	if why != "" {
		m.fail(why)
		return nil
	}
	target := *row.recovery
	choice := recoveryChoice{slot: target.Slot, scope: row.key.scope, authority: host.authority}
	q := &question{verb: "discard", destructive: true}
	q.check = func(m *model) barFacts {
		if why := host.refusal(m); why != "" {
			return barFacts{ended: statusFailure{why}}
		}
		peer := m.peers[m.peerIndex(host.authority.Host)]
		if !slices.ContainsFunc(peer.Pending, func(r api.CurrentRow) bool {
			return r.Slot == target.Slot && r.Name == target.Name && r.Workspace == target.Workspace &&
				r.State.Kind == target.State.Kind && r.State.Reason == target.State.Reason && reflect.DeepEqual(r.Scope, target.Scope)
		}) {
			return barFacts{ended: statusFailure{"recovery slot changed · choose it again"}}
		}
		evidence := "recovery slot · " + target.State.Reason
		if target.Workspace != "" {
			evidence += " · " + target.Workspace
		}
		return barFacts{subject: target.Name + " on " + peer.Label,
			evidence: []string{evidence, "recovery slot · " + target.State.Reason}}
	}
	q.perform = func(m *model) tea.Cmd { return m.submitRecovery(choice, nil) }
	m.ask(q)
	return nil
}
