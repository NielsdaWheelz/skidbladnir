package sessionui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type retainedScope struct {
	machine, profile, provider, account string
}

type retainedSelection struct {
	scope retainedScope
	row   api.AgentConversationRow
}

// The worktree picker owns a new-session draft. A browser detail owns an
// exact row key instead, including when that row disappears behind the fold.
type conversationPicker struct {
	recovery       *recoveryChoice
	opening        string
	draft          fold
	scope          retainedScope
	cwd, query     string
	worktrees      *api.AgentWorktreePage
	worktreeQuery  field
	cursor         int
	search         *conversationSearch
	problem        string
	confirmRemoval *api.AgentWorktreeRemoval
	worktreeOffer  *worktreeRemoval

	anchor                        browserRowKey
	target                        *retainedSelection
	screen                        string
	choice                        string
	history                       *savedHistoryView
	lifecycle                     *lifecycleMenu
	changes                       *savedChangeMenu
	changeResult                  *savedChangeResult
	changeOperation               statusOperation
	sendingChange, planning       bool
	confirmDelete                 *api.AgentConversationRow
	page                          api.AgentConversationPage
	selected                      []retainedSelection
	bulk, bulkConfirm, bulkCustom bool
	bulkWake                      field
}
type conversationSearch struct{ cancel context.CancelFunc }
type conversationSearchMsg struct {
	search *conversationSearch
	result fleetclient.Result
}

func (m *model) retainedScope() (retainedScope, string) {
	if refusal := m.hostRefusal(); refusal != "" {
		return retainedScope{}, refusal
	}
	profile := m.draftProfile()
	if profile.Supports(api.LaunchManaged) && profile.Provider != "" && profile.RetainedAccountScope() != "" {
		return retainedScope{m.form.machine.Handle, profile.Key, profile.Provider, profile.RetainedAccountScope()}, ""
	}
	return retainedScope{}, "saved conversations unavailable for this profile"
}

func (m *model) openWorktrees() tea.Cmd {
	scope, _ := m.retainedScope()
	p := &conversationPicker{draft: m.fold, scope: scope, cwd: m.form.checkout().path, worktrees: &api.AgentWorktreePage{}, worktreeQuery: newField("", textedit.Line, acceptConversationSearch)}
	m.fold = fold{kind: foldConversations, conversations: p}
	m.clearDirectorySearch()
	return m.searchConversations()
}

func acceptConversationSearch(query string) bool {
	return len(query) <= 256 && !strings.ContainsFunc(query, displaytext.IsControl)
}

func (p *conversationPicker) stop() {
	if p.search != nil {
		p.search.cancel()
		p.search = nil
	}
}

func (m *model) conversationScopeProblem() string {
	if m.blurred {
		return "search paused"
	}
	p := m.fold.conversations
	if p == nil {
		return "selection changed"
	}
	if p.worktrees == nil {
		return m.savedScopeProblem(p.scope)
	}
	scope, reason := m.retainedScope()
	if reason != "" {
		return reason
	}
	if p.scope != scope {
		return "profile changed · reopen worktrees"
	}
	return ""
}

func (m *model) searchConversations() tea.Cmd {
	p := m.fold.conversations
	if p == nil {
		return nil
	}
	if p.worktrees == nil {
		// The shared lifecycle key handler returns here when its menu closes.
		if p.screen == "visibility" && p.lifecycle == nil {
			return m.closeSavedDetail(p)
		}
		return nil
	}
	p.stop()
	p.confirmRemoval = nil
	p.cursor, p.problem = 0, ""
	if m.conversationScopeProblem() != "" {
		return nil
	}
	if p.worktrees.Account != "" {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	search := &conversationSearch{cancel}
	p.search = search
	client, scope, cwd := m.client, p.scope, p.cwd
	return func() tea.Msg {
		defer cancel()
		result := client.Worktrees(ctx, scope.machine, api.AgentWorktreesRequest{Profile: scope.profile, Account: scope.account, CWD: cwd})
		return conversationSearchMsg{search, result}
	}
}

func (m *model) onConversationSearch(msg conversationSearchMsg) {
	p := m.fold.conversations
	if p == nil || p.worktrees == nil || p.search != msg.search {
		return
	}
	p.stop()
	if m.conversationScopeProblem() != "" {
		return
	}
	if !msg.result.OK {
		p.problem = "worktrees unavailable for this profile and folder"
		m.invalidateAccess(p.scope.machine, msg.result.Error)
		return
	}
	page := msg.result.Value.(api.AgentWorktreePage)
	if page.Account != p.scope.account {
		p.problem = "worktree account changed"
		return
	}
	p.worktrees = &page
}

func (m *model) leaveWorktrees() {
	p := m.fold.conversations
	p.stop()
	m.fold = p.draft
}

func (m *model) closeConversations(field formField) tea.Cmd {
	m.leaveWorktrees()
	return m.focusForm(field)
}

func (m *model) conversationKeys() []key {
	p := m.fold.conversations
	switch {
	case p.worktrees != nil:
		return m.worktreeKeys(p)
	case p.history != nil:
		return m.savedHistoryKeys(p)
	case p.changes != nil:
		return m.savedChangeKeys(p)
	default:
		return m.savedDetailKeys(p)
	}
}

func (m *model) conversationLines(capacity, width int) []line {
	p := m.fold.conversations
	switch {
	case p.worktrees != nil:
		return m.worktreeLines(p, capacity, width)
	case p.history != nil:
		if reason := m.savedScopeProblem(p.scope); reason != "" {
			return []line{{{text: "saved history", bold: true}}}
		}
		return p.history.lines(*p.target, m.profileIdentity(p.target.scope.machine, p.target.scope.provider, p.target.scope.profile), capacity, width)
	case p.changes != nil:
		return m.savedChangeLines(p, capacity)
	case p.lifecycle != nil:
		var result []line
		for _, s := range p.lifecycle.lines() {
			result = append(result, line{{text: s}})
		}
		return result
	default:
		return m.savedDetailLines(p, capacity, width)
	}
}

func retainedLabel(row api.AgentConversationRow) string {
	key := sha256.Sum256([]byte(row.Conversation.Thread))
	parts := []string{fmt.Sprintf("%x", key[:4])}
	if row.Archived && (row.Lifecycle == nil || row.Lifecycle.State != "archived") {
		parts[0] = "archived " + parts[0]
	}
	name := displaytext.SingleLine(row.Name)
	if name == "" {
		name = "untitled"
	}
	parts = append(parts, name)
	if row.NativePrior != nil {
		parts = append(parts, "native")
	}
	if row.Lifecycle != nil && row.Lifecycle.State != "active" {
		parts = append(parts, lifecycleLabel(row.Lifecycle))
	}
	if row.Pinned != nil && *row.Pinned {
		parts = append(parts, "pinned")
	}
	if row.Read != nil && !*row.Read {
		parts = append(parts, "unread")
	}
	if project := displaytext.SingleLine(row.Project); project != "" {
		parts = append(parts, project)
	}
	if tag := displaytext.SingleLine(row.Tag); tag != "" {
		parts = append(parts, tag)
	}
	return strings.Join(parts, " · ")
}

func (m *model) draftCreateLabel() string {
	if selected := m.form.retained; selected != nil {
		if selected.row.Archived {
			return "restore conversation"
		}
		return "resume conversation"
	}
	return "create"
}
