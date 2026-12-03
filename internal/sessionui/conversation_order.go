package sessionui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"net/http"
)

type conversationOrderMsg struct {
	picker             *conversationPicker
	thread, query, cwd string
	page               api.AgentConversationPage
	err                error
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
		var page api.AgentConversationPage
		err := m.client.Review(m.ctx, p.scope.machine, http.MethodPost, api.AgentConversationsPath, input, &page)
		return conversationOrderMsg{p, input.Move.Thread, input.Query, input.CWD, page, err}
	}
}

func (m *model) acceptConversationOrder(msg conversationOrderMsg) tea.Cmd {
	p := m.fold.conversations
	if p != msg.picker {
		return nil
	}
	p.planning = false
	if p.query != msg.query || p.cwd != msg.cwd || p.worktrees != nil || p.shelf != "" && p.shelf != "active" || m.conversationScopeProblem() != "" {
		return nil
	}
	if msg.err != nil || len(msg.page.OrderPlan) == 0 {
		m.inform("conversation order changed or move unavailable")
		return m.searchConversations(p.query)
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
			actions = append(actions, triageAction{p.scope.machine, a.Thread, newUUID(), change, row.Lifecycle})
			break
		}
	}
	if len(actions) != len(msg.page.OrderPlan) {
		m.inform("saved selection changed")
		return nil
	}
	p.keepThread = msg.thread
	return m.triage.run(m.ctx, m.client, actions)
}
