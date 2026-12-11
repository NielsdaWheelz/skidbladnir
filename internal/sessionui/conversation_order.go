package sessionui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type conversationOrderMsg struct {
	picker             *conversationPicker
	thread, query, cwd string
	page               api.AgentConversationPage
	ok                 bool
}

func sameOrderSection(row, other api.AgentConversationRow) bool {
	return !other.Archived && (row.Pinned != nil && *row.Pinned) == (other.Pinned != nil && *other.Pinned)
}

func (m *model) moveConversation(p *conversationPicker, row, other api.AgentConversationRow) tea.Cmd {
	var visible []string
	for _, r := range p.page.Conversations {
		if sameOrderSection(row, r) {
			visible = append(visible, r.Conversation.Thread)
		}
	}
	input := api.AgentConversationsRequest{Profile: p.scope.profile, CWD: p.cwd, Query: p.query, Shelf: "active", Move: &api.ConversationMove{Thread: row.Conversation.Thread, Neighbor: other.Conversation.Thread, Visible: visible}}
	p.planning = true
	return func() tea.Msg {
		result := m.client.ConversationPage(m.ctx, p.scope.machine, input)
		page, ok := result.Value.(api.AgentConversationPage)
		return conversationOrderMsg{p, input.Move.Thread, input.Query, input.CWD, page, result.OK && ok}
	}
}

func (m *model) acceptConversationOrder(msg conversationOrderMsg) tea.Cmd {
	p := m.savedBrowser.detail
	if p != msg.picker {
		return nil
	}
	p.planning = false
	if p.query != msg.query || p.cwd != msg.cwd || p.screen != "order" || m.conversationScopeProblem() != "" {
		return nil
	}
	if !msg.ok || len(msg.page.OrderPlan) == 0 {
		m.fail("conversation order changed or move unavailable")
		return m.readSavedOrder(p)
	}
	var actions []triageAction
	for _, a := range msg.page.OrderPlan {
		for _, row := range p.page.Conversations {
			if row.Conversation.Thread != a.Thread || row.Lifecycle == nil {
				continue
			}
			op := "reorder-active"
			if row.Lifecycle.PinnedAt != "" {
				op = "reorder-pinned"
			}
			change := api.AppLifecycleChange{Operation: op, OrderKey: a.Key, PreviousOrderKey: a.Previous, Selection: &api.SavedConversationScope{Profile: p.scope.profile, Account: row.Conversation.Account, CWD: row.CWD}}
			actions = append(actions, triageAction{p.scope.machine, a.Thread, newUUID(), change, row.Lifecycle, p.scope.provider, savedHost{}})
			break
		}
	}
	if len(actions) != len(msg.page.OrderPlan) {
		m.fail("saved selection changed")
		return nil
	}
	p.screen = "actions"
	return m.triage.run(m.ctx, m.client, actions)
}

type savedOrderRead struct {
	picker *conversationPicker
	result fleetclient.Result
}

func (m *model) readSavedOrder(p *conversationPicker) tea.Cmd {
	if p.target == nil || m.conversationScopeProblem() != "" || p.planning {
		return nil
	}
	p.screen, p.planning, p.problem = "order", true, ""
	p.page, p.cursor = api.AgentConversationPage{}, -1
	p.cwd, p.query = p.target.row.CWD, m.savedBrowser.query.text()
	client, ctx, scope, cwd, query := m.client, m.ctx, p.scope, p.cwd, p.query
	return func() tea.Msg {
		return savedOrderRead{p, client.SearchConversations(ctx, scope.machine, scope.profile, cwd, query, "active")}
	}
}
func (m *model) acceptSavedOrder(msg savedOrderRead) tea.Cmd {
	p := msg.picker
	if m.savedBrowser.detail != p {
		return nil
	}
	p.planning = false
	if m.conversationScopeProblem() != "" || !msg.result.OK {
		p.problem = "current order unavailable"
		return nil
	}
	p.page = msg.result.Value.(api.AgentConversationPage)
	p.cursor = -1
	if p.page.Truncated || len(p.page.PartialReasons) != 0 {
		p.problem = "reordering needs a complete active list"
		return nil
	}
	for i, row := range p.page.Conversations {
		if !row.Conversation.MatchesAccount(p.scope.provider, p.scope.account) || row.CWD != p.cwd {
			p.page = api.AgentConversationPage{}
			p.problem = "order scope changed"
			return nil
		}
		if row.Conversation == p.target.row.Conversation {
			p.cursor = i
		}
	}
	if p.cursor < 0 {
		p.problem = "chat outside the current active-order page"
	} else if len(m.savedOrderOptions(p)) == 0 {
		p.problem = "no movable neighbor in this order"
	}
	if p.problem != "" {
		m.fail(p.problem)
		return m.closeSavedDetail(p)
	}
	return m.openSavedActionPrefix(p, "o")
}

func (m *model) savedOrderOptions(p *conversationPicker) []savedOption {
	if p.cursor < 0 || p.cursor >= len(p.page.Conversations) || m.triage.busy {
		return nil
	}
	row := p.page.Conversations[p.cursor]
	if row.Lifecycle == nil || row.Lifecycle.State != "active" {
		return nil
	}
	var options []savedOption
	for _, by := range []int{-1, 1} {
		i := p.cursor + by
		if i < 0 || i >= len(p.page.Conversations) {
			continue
		}
		other := p.page.Conversations[i]
		if !sameOrderSection(row, other) || row.Pinned != nil && *row.Pinned && (row.Lifecycle.PinnedAt == "" || other.Lifecycle == nil || other.Lifecycle.PinnedAt == "") {
			continue
		}
		k, label := "a", "move above "
		if by > 0 {
			k, label = "b", "move below "
		}
		options = append(options, savedOption{key: key{keys: []string{k}, show: k, label: label + retainedLabel(other), can: (*model).conversationScopeProblem, act: func(m *model) tea.Cmd { return m.moveConversation(p, row, other) }}, id: other.Conversation.Thread})
	}
	return options
}
