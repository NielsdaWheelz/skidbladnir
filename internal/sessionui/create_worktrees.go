package sessionui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func worktreeTitle(row api.AgentWorktree) string {
	if row.Owner != nil {
		return retainedLabel(*row.Owner) + " · " + row.Root
	}
	if row.State == "unowned" {
		return "no attached conversation · " + row.Root
	}
	return "owner could not be verified · " + row.Root
}

func (p *conversationPicker) visibleWorktrees() []api.AgentWorktree {
	if p.query == "" {
		return p.worktrees.Worktrees
	}
	query := strings.ToLower(p.query)
	var rows []api.AgentWorktree
	for _, row := range p.worktrees.Worktrees {
		if strings.Contains(strings.ToLower(worktreeTitle(row)), query) {
			rows = append(rows, row)
		}
	}
	return rows
}

func (m *model) worktreeKeys(p *conversationPicker) []key {
	if p.layoutCommands != nil {
		return m.layoutCommandKeys(p)
	}
	if choice := p.confirmRemoval; choice != nil {
		label := "remove permanently"
		if choice.ConfirmHoldersOf != "" {
			label = "remove despite live session"
		}
		return []key{
			{keys: []string{"enter"}, show: "enter", label: label, rank: 1,
				can: func(m *model) string {
					if problem := m.conversationScopeProblem(); problem != "" {
						return problem
					}
					if p.selectedWorktreeRemoval() != *choice || m.worktreeRemoval != nil {
						return "selection changed · reopen removal confirmation"
					}
					if !presentStatus(m.actionStatus(), nil, nil, m.statusWidth()).questionFits {
						return "enlarge to confirm"
					}
					return ""
				}, act: func(m *model) tea.Cmd {
					p.confirmRemoval, p.worktreeOffer = nil, nil
					attempt := &worktreeRemoval{id: newUUID(), scope: p.scope, input: *choice, browseCWD: p.cwd}
					m.worktreeRemoval = attempt
					return m.runWorktreeRemoval(attempt, false)
				}},
			{keys: []string{"n", "esc"}, show: "n", label: "cancel", keep: true, act: func(*model) tea.Cmd {
				p.confirmRemoval = nil
				return nil
			}},
		}
	}
	rows := p.visibleWorktrees()
	move := func(by int) tea.Cmd {
		p.cursor = min(max(0, p.cursor+by), max(0, len(rows)-1))
		return nil
	}
	keys := []key{
		{keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "move", act: func(*model) tea.Cmd { return move(-1) }},
		{keys: []string{"down"}, keepsResult: true, act: func(*model) tea.Cmd { return move(1) }},
		{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd { return m.closeConversations(m.field) }},
		{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace},
		{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear search", act: func(m *model) tea.Cmd { return m.searchConversations("") }},
		{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh", act: func(m *model) tea.Cmd {
			p.worktrees = &api.AgentWorktreePage{}
			return m.searchConversations(p.query)
		}},
	}
	if p.layoutProject() != "" && m.conversationScopeProblem() == "" {
		keys = append(keys, key{keys: []string{"ctrl+l"}, show: "ctrl-l", label: "layout commands", rank: 2, act: func(m *model) tea.Cmd {
			p.layoutCommands = &layoutCommandPicker{}
			return m.requestLayoutCommand(p, "inspect")
		}})
	}
	if attempt := m.worktreeRemoval; attempt != nil && !attempt.running {
		keys = append(keys, key{keys: []string{"ctrl+o"}, show: "ctrl-o", label: "check removal", rank: 2,
			act: func(m *model) tea.Cmd { return m.runWorktreeRemoval(attempt, true) }})
	}
	if p.search != nil || p.problem != "" || p.cursor >= len(rows) || m.conversationScopeProblem() != "" {
		return keys
	}
	row := rows[p.cursor]
	keys = append(keys, key{keys: []string{"ctrl+y"}, show: "ctrl-y", label: "copy path", act: func(*model) tea.Cmd { return tea.SetClipboard(row.Root) }})
	if attempt := m.worktreeRemoval; attempt != nil && attempt.scope == p.scope && attempt.input.Root == row.Root {
		return keys
	}
	if row.State == "unavailable" {
		return keys
	}
	if choice := p.selectedWorktreeRemoval(); choice.Confirm && m.worktreeRemoval == nil {
		label := "remove worktree"
		if choice.ConfirmHoldersOf != "" {
			label = "remove despite live session"
		}
		keys = append(keys, key{keys: []string{"ctrl+x"}, show: "ctrl-x", label: label, rank: 2,
			act: func(*model) tea.Cmd { p.confirmRemoval = &choice; return nil }})
	}
	use := func(owner bool) tea.Cmd {
		m.form.retained, m.form.newWorktree, m.form.scratch, m.form.directory = nil, false, false, row.Root
		if owner {
			m.form.launch.profile = p.scope.profile
			m.form.retained = &retainedSelection{scope: p.scope, row: *row.Owner}
			m.form.directory = row.Owner.CWD
		}
		m.defaultDirectories()
		return m.closeConversations(formCreate)
	}
	resumable := row.State == "resumable" && row.Owner != nil
	label := "use this folder"
	if resumable {
		label = "resume owner"
		keys = append(keys, key{keys: []string{"ctrl+d"}, show: "ctrl-d", label: "use folder", act: func(*model) tea.Cmd { return use(false) }})
	}
	return append(keys, key{keys: []string{"enter"}, show: "enter", label: label, rank: 1, act: func(*model) tea.Cmd { return use(resumable) }})
}

func (m *model) worktreeLines(p *conversationPicker, capacity, width int) []line {
	if p.layoutCommands != nil {
		return p.layoutCommands.lines(capacity, width)
	}
	if choice := p.confirmRemoval; choice != nil {
		confirmation := p.worktreeConfirmationLines(*choice, width)
		return confirmation[:min(len(confirmation), capacity)]
	}
	lines := []line{
		{{text: "worktrees · " + displaytext.SingleLine(p.cwd), bold: true}},
		{{text: "search  ", role: quietRole}, {text: trimField(displaytext.SingleLine(p.query), width-8, true)}},
	}
	rows := p.visibleWorktrees()
	var problem string
	switch {
	case m.conversationScopeProblem() != "" || p.problem != "":
		return lines
	case p.search != nil:
		problem = "reading worktrees…"
	case len(rows) == 0:
		problem = "no matching worktrees"
	}
	if problem != "" {
		return append(lines, line{{text: problem, role: quietRole}})
	}
	room := max(0, capacity-len(lines))
	start := max(0, p.cursor-room+1)
	for i := start; i < min(len(rows), start+room); i++ {
		name := displaytext.SingleLine(worktreeTitle(rows[i]))
		if i == p.cursor {
			lines = append(lines, line{{text: "› " + name, role: goldRole, bold: true}})
		} else {
			lines = append(lines, line{{text: "  " + name}})
		}
	}
	return lines
}

// The page's physical source directory and registration are part of the
// offer. A typed or filtered path alone cannot authorize removal.
func (p *conversationPicker) selectedWorktreeRemoval() api.AgentWorktreeRemoval {
	rows := p.visibleWorktrees()
	if p.search != nil || p.problem != "" || p.cursor >= len(rows) || p.worktrees.CWD == "" {
		return api.AgentWorktreeRemoval{}
	}
	row := rows[p.cursor]
	if row.Registration == "" || row.State == "unavailable" {
		return api.AgentWorktreeRemoval{}
	}
	input := api.AgentWorktreeRemoval{
		Profile: p.scope.profile, Account: p.scope.account, CWD: p.worktrees.CWD,
		Root: row.Root, Head: row.Head, Registration: row.Registration, Confirm: true,
	}
	if row.Owner != nil {
		input.OwnerThread = row.Owner.Conversation.Thread
	}
	if offer := p.worktreeOffer; offer != nil {
		original := offer.input
		original.ConfirmHoldersOf = ""
		if input == original {
			input.ConfirmHoldersOf = offer.id
		}
	}
	return input
}

func (p *conversationPicker) worktreeConfirmationLines(input api.AgentWorktreeRemoval, width int) []line {
	owner := "no attached conversation"
	if input.OwnerThread != "" {
		owner = input.Profile + " · " + input.OwnerThread
	}
	details := []string{input.Root, "owner · " + owner, "permanently deletes this checkout and its files."}
	if offer := p.worktreeOffer; offer != nil && input.ConfirmHoldersOf == offer.id {
		for _, holder := range offer.holders {
			details = append(details, fmt.Sprintf("session %s · pane %s", holder.TmuxID, holder.PaneID))
		}
		details = append(details, "removal may disrupt these sessions. their saved history is kept.")
	}
	var lines []line
	for _, text := range wrappedParagraphs(details, width) {
		lines = append(lines, line{{text: text}})
	}
	return lines
}

type worktreeRemoval struct {
	operation          statusOperation
	id                 string
	scope              retainedScope
	input              api.AgentWorktreeRemoval
	browseCWD          string
	running, observing bool
	holders            []api.Target
}

type worktreeRemovalMsg struct {
	operation statusOperation
	attempt   *worktreeRemoval
	result    fleetclient.Result
}

func (m *model) runWorktreeRemoval(attempt *worktreeRemoval, observe bool) tea.Cmd {
	op := m.status.begin()
	attempt.operation, attempt.running, attempt.observing = op, true, observe
	return func() tea.Msg {
		if observe {
			return worktreeRemovalMsg{op, attempt, m.client.WorktreeRemoval(m.ctx, attempt.scope.machine, attempt.id)}
		}
		return worktreeRemovalMsg{op, attempt, m.client.RemoveWorktree(m.ctx, attempt.scope.machine, attempt.id, attempt.input)}
	}
}

func (m *model) settleWorktreeRemoval(message worktreeRemovalMsg) tea.Cmd {
	attempt := message.attempt
	if m.worktreeRemoval != attempt || !attempt.running || message.operation != attempt.operation {
		return nil
	}
	attempt.running = false
	receipt, ok := message.result.Value.(api.AgentWorktreeRemovalReceipt)
	if !message.result.OK || !ok || receipt.ActionID != attempt.id || receipt.State == "unknown" {
		m.status.finish(attempt.operation, statusFailure{"worktree removal unconfirmed · " + attempt.input.Root})
		return nil
	}
	m.worktreeRemoval = nil
	notice := "worktree removal " + receipt.State
	if receipt.State == "applied" {
		notice = "worktree removed"
	}
	if receipt.Reason != "" {
		notice += " · " + worktreeRemovalReason(receipt.Reason)
	}
	for _, holder := range receipt.Holders {
		notice += fmt.Sprintf(" · holder %s %s", displaytext.SingleLine(holder.TmuxID), displaytext.SingleLine(holder.PaneID))
	}
	notice += " · " + displaytext.SingleLine(attempt.input.Root)
	if receipt.State == "applied" {
		m.status.finish(attempt.operation, statusSuccess{notice})
	} else {
		m.status.finish(attempt.operation, statusFailure{notice})
	}
	if p := m.fold.conversations; p != nil && p.worktrees != nil && p.scope == attempt.scope &&
		(p.worktrees.CWD == attempt.input.CWD || p.cwd == attempt.browseCWD) {
		if len(receipt.Holders) != 0 {
			attempt.holders = receipt.Holders
			p.worktreeOffer = attempt
		}
		p.worktrees = &api.AgentWorktreePage{}
		return m.searchConversations(p.query)
	}
	return nil
}

func worktreeRemovalReason(reason string) string {
	switch reason {
	case "selection_changed":
		return "checkout changed"
	case "checkout_retained":
		return "checkout could not be removed cleanly"
	case "checkout_in_use":
		return "checkout has a live holder"
	case "holders_changed":
		return "live holders changed"
	case "holder_confirmation_invalid":
		return "live holder confirmation unavailable"
	case "writer_unconfirmed":
		return "could not verify that the checkout is idle"
	case "owner_unavailable":
		return "could not verify the owner"
	case "inventory_unavailable":
		return "could not refresh the checkout list"
	case "removal_unavailable", "manager_unavailable":
		return "removal unavailable for this profile or host"
	default:
		return displaytext.SingleLine(strings.ReplaceAll(reason, "_", " "))
	}
}
