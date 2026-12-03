package sessionui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type retainedScope struct {
	machine, profile, provider, account string
}

type retainedSelection struct {
	scope retainedScope
	row   api.AgentConversationRow
}

type conversationPicker struct {
	planning          bool
	cached            map[[3]string]api.AgentConversationPage
	pending           map[string]api.AppLifecycleReceipt
	offline           bool
	bulkWake          string
	bulkCustom        bool
	selected          []api.AgentConversationRow
	bulk, bulkConfirm bool
	lifecycle         *lifecycleMenu
	shelf             string
	draft             fold
	scope             retainedScope
	cwd, query        string
	page              api.AgentConversationPage
	worktrees         *api.AgentWorktreePage
	cursor            int
	search            *conversationSearch
	problem           string
	pendingAction     *savedConversationAction
	keepThread        string
	confirmDelete     *api.AgentConversationRow
	confirmRemoval    *api.AgentWorktreeRemoval
	layoutCommands    *layoutCommandPicker
	worktreeNotice    string
	worktreeOffer     *worktreeRemoval
}

type conversationSearch struct{ cancel context.CancelFunc }

type conversationSearchMsg struct {
	pending map[string]api.AppLifecycleReceipt
	search  *conversationSearch
	result  fleetclient.Result
}

type savedConversationAction struct {
	id      string
	input   api.AgentConversationAction
	running bool
}

type savedConversationActionMsg struct {
	picker  *conversationPicker
	attempt *savedConversationAction
	receipt api.AgentConversationActionReceipt
	err     error
}

func (m *model) pinConversation() tea.Cmd {
	p := m.fold.conversations
	row := p.page.Conversations[p.cursor]
	return m.changeSavedConversation(row, row.PinOperation, false)
}

func (m *model) changeSavedConversation(row api.AgentConversationRow, operation string, confirm bool) tea.Cmd {
	p := m.fold.conversations
	input := api.AgentConversationAction{Profile: p.scope.profile, CWD: row.CWD, Conversation: row.Conversation, Operation: operation, Confirm: confirm}
	if p.pendingAction == nil || p.pendingAction.input != input {
		p.pendingAction = &savedConversationAction{id: newUUID(), input: input}
	}
	attempt := p.pendingAction
	if attempt.running {
		return nil
	}
	attempt.running = true
	return func() tea.Msg {
		r, err := m.client.ChangeConversation(m.ctx, p.scope.machine, attempt.id, input)
		return savedConversationActionMsg{p, attempt, r, err}
	}
}

func (m *model) settleSavedConversationAction(msg savedConversationActionMsg) tea.Cmd {
	p := m.fold.conversations
	if p == nil || p != msg.picker || p.pendingAction != msg.attempt {
		return nil
	}
	p.pendingAction.running = false
	if msg.err != nil || msg.receipt.State == "unknown" {
		m.inform("change unconfirmed · choose the same action to check")
		return nil
	}
	p.pendingAction = nil
	if (msg.receipt.State != "applied" && msg.receipt.State != "observed") || msg.receipt.ActionID != msg.attempt.id || (msg.receipt.Conversation == nil || *msg.receipt.Conversation != msg.attempt.input.Conversation) && msg.receipt.NativeID != msg.attempt.input.Conversation.Thread {
		m.inform("saved conversation changed or unavailable")
	} else if op, ok := strings.CutPrefix(msg.attempt.input.Operation, "app."); ok {
		input := msg.attempt.input
		m.triage.remember(triageAction{p.scope.machine, input.Conversation.Thread, msg.attempt.id, api.AppLifecycleChange{Operation: op, Selection: &api.SavedConversationScope{Profile: input.Profile, Account: input.Conversation.Account, CWD: input.CWD}}, nil})
	} else if selected := m.form.retained; msg.attempt.input.Confirm && selected != nil &&
		selected.row.Conversation == msg.attempt.input.Conversation {
		m.form.retained = nil
	}
	p.keepThread = msg.attempt.input.Conversation.Thread
	return m.searchConversations(p.query)
}

func (m *model) retainedScope() (retainedScope, string) {
	if refusal := m.hostRefusal(); refusal != "" {
		return retainedScope{}, refusal
	}
	if m.form.launch.kind == fleetclient.LaunchAgent {
		for _, profile := range m.draftPeer().Profiles {
			if profile.Key == m.resolvedDraftProfile() && profile.Managed && profile.Provider != "" && profile.AccountScope != "" {
				return retainedScope{m.form.machine.Handle, profile.Key, profile.Provider, profile.AccountScope}, ""
			}
		}
	}
	return retainedScope{}, "saved conversations unavailable for this profile"
}

func (m *model) openConversations() tea.Cmd {
	return m.openConversationPicker(false)
}

func (m *model) openConversationPicker(worktrees bool) tea.Cmd {
	scope, _ := m.retainedScope()
	cwd, _, _ := parseDirectoryDraft(m.form.directory)
	if m.form.directory == "" {
		cwd = ""
	}
	picker := &conversationPicker{draft: m.fold, scope: scope, cwd: cwd}
	if worktrees {
		picker.worktrees = &api.AgentWorktreePage{}
	}
	m.fold = fold{kind: foldConversations, conversations: picker}
	if m.searchState == directorySearchLoading {
		m.clearDirectorySearch()
	}
	return m.searchConversations("")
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
	scope, refusal := m.retainedScope()
	if refusal != "" {
		p := m.fold.conversations
		peer := m.draftPeer()
		if p != nil && p.worktrees == nil && len(p.cached) > 0 && peer != nil && !peer.OK && peer.Error != nil && peer.Error.Code == "unavailable" && p.scope.machine == peer.Machine && p.scope.profile == m.resolvedDraftProfile() {
			return ""
		}
		return refusal
	}
	if scope != m.fold.conversations.scope {
		return "profile changed · reopen saved conversations"
	}
	return ""
}

func (m *model) searchConversations(query string) tea.Cmd {
	p := m.fold.conversations
	p.stop()
	p.confirmDelete, p.confirmRemoval = nil, nil
	p.query, p.page, p.cursor, p.problem = query, api.AgentConversationPage{}, 0, ""
	if m.conversationScopeProblem() != "" {
		return nil
	}
	if len(query) > 256 || strings.ContainsFunc(query, displaytext.IsControl) {
		p.problem = "use search text of at most 256 bytes"
		return nil
	}
	if p.worktrees != nil && p.worktrees.Account != "" {
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	search := &conversationSearch{cancel: cancel}
	p.search = search
	client, scope, cwd, shelf := m.client, p.scope, p.cwd, p.shelf
	if shelf == "" {
		shelf = "active"
	}
	if p.worktrees != nil {
		return func() tea.Msg {
			defer cancel()
			result := client.Worktrees(ctx, scope.machine, api.AgentWorktreesRequest{Profile: scope.profile, Account: scope.account, CWD: cwd})
			return conversationSearchMsg{search: search, result: result}
		}
	}
	return func() tea.Msg {
		defer cancel()
		if query != "" {
			timer := time.NewTimer(150 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return nil
			case <-timer.C:
			}
		}
		result := client.SearchConversations(ctx, scope.machine, scope.profile, cwd, query, shelf)
		return conversationSearchMsg{search: search, result: result, pending: client.PendingTriages(ctx, scope.machine)}
	}
}

func (m *model) onConversationSearch(message conversationSearchMsg) {
	p := m.fold.conversations
	if p == nil || p.search != message.search {
		return
	}
	p.stop()
	if m.conversationScopeProblem() != "" {
		return
	}
	p.offline = false
	if !message.result.OK && p.worktrees == nil && message.result.Error != nil && message.result.Error.Code == "unavailable" && len(p.cached) > 0 {
		p.offline = true
		p.project(message.pending)
		return
	}
	if !message.result.OK {
		p.problem = "saved conversation search unavailable"
		if p.worktrees != nil {
			p.problem = "worktrees unavailable for this profile and folder"
		}
		m.invalidateAccess(p.scope.machine, message.result.Error)
		return
	}
	if p.worktrees != nil {
		page := message.result.Value.(api.AgentWorktreePage)
		if page.Account != p.scope.account {
			p.problem = "worktree account changed"
			return
		}
		p.worktrees = &page
		return
	}
	page := message.result.Value.(api.AgentConversationPage)
	p.page.Truncated = page.Truncated
	for _, row := range page.Conversations {
		cwd, _, _ := parseDirectoryDraft(row.CWD)
		if row.Conversation.MatchesAccount(p.scope.provider, p.scope.account) && api.ValidAgentThread(row.Conversation.Thread) && strings.HasPrefix(cwd, "/") {
			p.page.Conversations = append(p.page.Conversations, row)
		}
	}
	if p.cached == nil {
		p.cached = make(map[[3]string]api.AgentConversationPage)
	}
	p.cached[[3]string{p.cwd, p.query, p.shelfLabel()}] = p.page
	p.project(message.pending)
	for i, row := range p.page.Conversations {
		if row.Conversation.Thread == p.keepThread {
			p.cursor = i
			break
		}
	}
	p.keepThread = ""
}

func (p *conversationPicker) selectionIndex(thread string) int {
	return slices.IndexFunc(p.selected, func(row api.AgentConversationRow) bool { return row.Conversation.Thread == thread })
}

func (m *model) closeConversations(field int) tea.Cmd {
	p := m.fold.conversations
	p.stop()
	m.fold = p.draft
	m.inform("")
	return m.focusForm(field)
}

func (m *model) conversationKeys() []key {
	p := m.fold.conversations
	if p.worktrees != nil {
		return m.worktreeKeys(p)
	}
	if p.bulk {
		return m.bulkConversationKeys(p)
	}
	if p.lifecycle != nil {
		return []key{{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd {
			p.lifecycle = nil
			return m.searchConversations(p.query)
		}}}
	}
	if selected := p.confirmDelete; selected != nil {
		return []key{
			{keys: []string{"enter"}, show: "enter", label: "delete permanently", rank: 1,
				can: (*model).conversationScopeProblem,
				act: func(m *model) tea.Cmd {
					p.confirmDelete = nil
					return m.changeSavedConversation(*selected, "thread.delete_archived", true)
				}},
			{keys: []string{"esc"}, show: "esc", label: "cancel", keep: true,
				act: func(*model) tea.Cmd { p.confirmDelete = nil; return nil }},
		}
	}
	move := func(by int) tea.Cmd {
		p.cursor = min(max(0, p.cursor+by), max(0, len(p.page.Conversations)-1))
		return nil
	}
	choose := "choose"
	if len(p.page.Conversations) > 0 && p.page.Conversations[p.cursor].Archived {
		choose = "choose for restore"
	}
	keys := []key{
		{keys: []string{"enter"}, show: "enter", label: choose, rank: 1,
			can: func(m *model) string {
				if problem := m.conversationScopeProblem(); problem != "" {
					return problem
				}
				if len(p.page.Conversations) == 0 {
					return "choose a saved conversation"
				}
				return m.foldRoom(m.fold)
			},
			act: func(m *model) tea.Cmd {
				row := p.page.Conversations[p.cursor]
				m.form.newWorktree, m.form.scratch = false, false
				m.form.retained = &retainedSelection{scope: p.scope, row: row}
				m.form.directory = row.CWD
				m.defaultDirectories()
				return m.closeConversations(formCreate)
			}},
		{keys: []string{"up"}, show: "↑↓", label: "move", rank: 2, act: func(*model) tea.Cmd { return move(-1) }},
		{keys: []string{"down"}, act: func(*model) tea.Cmd { return move(1) }},
		{keys: []string{"backspace"}, act: (*model).backspace},
		{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear search", rank: 4,
			act: func(m *model) tea.Cmd { return m.searchConversations("") }},
		{keys: []string{"esc"}, show: "esc", label: "back", keep: true,
			act: func(m *model) tea.Cmd { return m.closeConversations(m.field) }},
	}
	keys = append(keys, key{keys: []string{"ctrl+l"}, show: "ctrl-l", label: "active / snoozed / settled / archived", rank: 2, act: func(m *model) tea.Cmd { p.nextShelf(); return m.searchConversations(p.query) }})
	if m.triage.caption() != "" {
		keys = append(keys, key{keys: []string{"ctrl+z"}, show: "ctrl-z", label: m.triage.caption(), rank: 1, act: func(*model) tea.Cmd { return m.triage.reverse(m.ctx, m.client) }})
	}
	if len(m.triage.retry) > 0 {
		keys = append(keys, key{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "retry unconfirmed", act: func(*model) tea.Cmd { return m.triage.run(m.ctx, m.client, m.triage.retry) }})
	}
	if len(p.selected) > 0 {
		keys = append(keys, key{keys: []string{"ctrl+b"}, show: "ctrl-b", label: "selected actions", rank: 1, act: func(*model) tea.Cmd { p.bulk = true; return nil }})
	}
	if p.cwd != "" {
		keys = append(keys, key{keys: []string{"ctrl+a"}, show: "ctrl-a", label: "all directories", rank: 3,
			act: func(m *model) tea.Cmd {
				p.cwd = ""
				return m.searchConversations(p.query)
			}})
	}
	if len(p.page.Conversations) > 0 {
		row := p.page.Conversations[p.cursor]
		if row.Lifecycle != nil && row.Lifecycle.State == "active" && !p.planning && !m.triage.busy {
			for _, delta := range []int{-1, 1} {
				next := p.cursor + delta
				if next < 0 || next >= len(p.page.Conversations) {
					continue
				}
				other := p.page.Conversations[next]
				if !sameOrderSection(row, other) || row.Pinned != nil && *row.Pinned && (row.Lifecycle.PinnedAt == "" || other.Lifecycle == nil || other.Lifecycle.PinnedAt == "") {
					continue
				}
				k, label := "alt+up", "move up"
				if delta > 0 {
					k, label = "alt+down", "move down"
				}
				keys = append(keys, key{keys: []string{k}, show: k, label: label, rank: 2, can: (*model).conversationScopeProblem, act: func(m *model) tea.Cmd { return m.moveConversation(p, row, other) }})
			}
		}
		if row.Lifecycle != nil && !row.Archived {
			keys = append(keys, key{keys: []string{"ctrl+space", "ctrl+@"}, show: "ctrl-space", label: "select row", rank: 2, act: func(*model) tea.Cmd {
				i := p.selectionIndex(row.Conversation.Thread)
				if i >= 0 {
					p.selected = slices.Delete(p.selected, i, i+1)
				} else {
					p.selected = append(p.selected, row)
				}
				return nil
			}})
		}
		if row.Lifecycle != nil && (!row.Archived || row.Lifecycle.State == "archived") {
			keys = append(keys, key{keys: []string{"ctrl+o"}, show: "ctrl-o", label: "conversation visibility", rank: 2, can: (*model).conversationScopeProblem, act: func(m *model) tea.Cmd {
				p.keepThread = row.Conversation.Thread
				p.lifecycle = &lifecycleMenu{undo: &m.triage, ctx: m.ctx, client: m.client, machine: p.scope.machine, thread: row.Conversation.Thread, current: row.Lifecycle, selection: &api.SavedConversationScope{Profile: p.scope.profile, Account: row.Conversation.Account, CWD: row.CWD}}
				return p.lifecycle.send(nil, true)
			}})
		}
		if row.Archived && row.DeleteArchived {
			keys = append(keys, key{keys: []string{"ctrl+d"}, show: "ctrl-d", label: "delete archive", rank: 2,
				can: func(m *model) string {
					if p.pendingAction != nil && p.pendingAction.running {
						return "updating saved conversation"
					}
					return m.conversationScopeProblem()
				}, act: func(*model) tea.Cmd { p.confirmDelete = &row; return nil }})
		}
		if !row.Archived && row.Lifecycle == nil {
			keys = append(keys, key{keys: []string{"ctrl+o"}, show: "ctrl-o", label: "archive conversation", can: (*model).conversationScopeProblem, act: func(m *model) tea.Cmd { return m.changeSavedConversation(row, "app.archive", false) }})
		}
		if row.PinOperation != "" {
			keys = append(keys, key{keys: []string{"ctrl+p"}, show: "ctrl-p", label: strings.TrimPrefix(strings.TrimPrefix(row.PinOperation, "thread."), "app."), rank: 2,
				can: func(m *model) string {
					if p.pendingAction != nil && p.pendingAction.running {
						return "updating pin"
					}
					return m.conversationScopeProblem()
				}, act: (*model).pinConversation})
		}
	}
	return keys
}

func (m *model) conversationLines(capacity, width int) []line {
	p := m.fold.conversations
	if menu := p.lifecycle; menu != nil {
		var lines []line
		for _, s := range menu.lines() {
			lines = append(lines, line{{text: s}})
		}
		return lines
	}
	if p.worktrees != nil {
		return m.worktreeLines(p, capacity, width)
	}
	if selected := p.confirmDelete; selected != nil {
		return []line{
			{{text: "permanently delete archived conversation?", bold: true}},
			{{text: trimField(retainedLabel(*selected), width, true), role: goldRole}},
			{{text: "removes its saved native history", role: quietRole}},
		}
	}
	directory := "all directories"
	if p.cwd != "" {
		directory = "selected directory"
	}
	lines := []line{
		{{text: p.shelfLabel() + " · profile " + m.form.launch.label() + " · " + directory, bold: true}},
		{{text: "search  ", role: quietRole}, {text: trimField(displaytext.SingleLine(p.query), width-8, true), bold: true}},
	}
	if p.offline {
		lines = append(lines, line{{text: "offline · last observed conversations"}})
	}
	if text := m.triage.caption(); text != "" {
		lines = append(lines, line{{text: "ctrl-z  " + text}})
	}
	if m.triage.status() != "" {
		lines = append(lines, line{{text: m.triage.status()}})
	}
	if len(p.selected) > 0 {
		lines = append(lines, line{{text: fmt.Sprintf("%d selected · ctrl-b actions", len(p.selected))}})
	}
	if p.bulk {
		if p.bulkCustom {
			return append(lines, line{{text: "wake at · local yyyy-mm-dd hh:mm"}}, line{{text: p.bulkWake}})
		}
		if p.bulkConfirm {
			return append(lines, line{{text: fmt.Sprintf("permanently delete %d selected app histories? enter to confirm", len(p.selected))}})
		}
		for _, k := range m.bulkConversationKeys(p) {
			lines = append(lines, line{{text: k.show + "  " + k.label}})
		}
		return lines
	}
	problem := m.conversationScopeProblem()
	switch {
	case problem != "":
	case p.search != nil:
		problem = "searching…"
	case p.problem != "":
		problem = p.problem
	case len(p.page.Conversations) == 0:
		problem = "no matching conversations"
	}
	if problem != "" {
		return append(lines, line{{text: problem, role: quietRole}})
	}
	if p.page.Truncated {
		lines[1] = append(lines[1], span{text: "  ·  more matches", role: quietRole})
	}
	room := capacity - len(lines)
	if room <= 0 {
		return lines
	}
	rows := p.page.Conversations
	start := max(0, p.cursor-room+1)
	for i := start; i < min(len(rows), start+room); i++ {
		label := retainedLabel(rows[i])
		if _, ok := p.pending[rows[i].Conversation.Thread]; ok {
			label += " · waiting to sync"
		}
		if p.selectionIndex(rows[i].Conversation.Thread) >= 0 {
			label = "[x] " + label
		}
		if i == p.cursor {
			lines = append(lines, line{{text: "› " + label, role: goldRole, bold: true}})
		} else {
			lines = append(lines, line{{text: "  " + label}})
		}
	}
	return lines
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
