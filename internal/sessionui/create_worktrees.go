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
					chrome := m.chrome()
					if len(p.worktreeConfirmationLines(*choice, chrome.rowWidth-rowNameStart)) > m.fold.capacity(chrome.body) {
						return "enlarge the window to review the full removal confirmation"
					}
					return ""
				}, act: func(m *model) tea.Cmd {
					p.confirmRemoval, p.worktreeOffer = nil, nil
					attempt := &worktreeRemoval{id: newUUID(), scope: p.scope, input: *choice, browseCWD: p.cwd}
					m.worktreeRemoval = attempt
					p.worktreeNotice = ""
					return m.runWorktreeRemoval(attempt, false)
				}},
			{keys: []string{"esc"}, show: "esc", label: "cancel", keep: true, act: func(*model) tea.Cmd {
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
		{keys: []string{"up"}, show: "↑↓", label: "move", act: func(*model) tea.Cmd { return move(-1) }},
		{keys: []string{"down"}, act: func(*model) tea.Cmd { return move(1) }},
		{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd { return m.closeConversations(m.field) }},
		{keys: []string{"backspace"}, act: (*model).backspace},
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
		if len(confirmation) > capacity {
			return []line{{{text: "enlarge the window to review the full removal confirmation", role: quietRole}}}
		}
		return confirmation
	}
	lines := []line{
		{{text: "worktrees · " + displaytext.SingleLine(p.cwd), bold: true}},
		{{text: "search  ", role: quietRole}, {text: trimField(displaytext.SingleLine(p.query), width-8, true)}},
	}
	notice := p.worktreeNotice
	if attempt := m.worktreeRemoval; attempt != nil {
		notice = "removing worktree · " + attempt.input.Root
		if attempt.running && attempt.observing {
			notice = "checking removal · " + attempt.input.Root
		} else if !attempt.running {
			notice = "removal outcome unknown · " + attempt.input.Root
		}
	}
	if notice != "" {
		for _, text := range wrapped(notice, width) {
			lines = append(lines, line{{text: text, role: goldRole}})
			if len(lines) >= capacity {
				return lines
			}
		}
	}
	rows := p.visibleWorktrees()
	problem := m.conversationScopeProblem()
	switch {
	case problem != "":
	case p.search != nil:
		problem = "reading worktrees…"
	case p.problem != "":
		problem = p.problem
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
	title := "remove worktree?"
	details := []string{input.Root, "owner · " + owner, "permanently deletes this checkout and its files."}
	if offer := p.worktreeOffer; offer != nil && input.ConfirmHoldersOf == offer.id {
		title = "remove worktree while these sessions are live?"
		for _, holder := range offer.holders {
			details = append(details, fmt.Sprintf("session %s · pane %s", holder.TmuxID, holder.PaneID))
		}
		details = append(details, "removal may disrupt these sessions. their saved history is kept.")
	}
	lines := []line{{{text: title, bold: true}}}
	for _, text := range wrappedParagraphs(details, width) {
		lines = append(lines, line{{text: text}})
	}
	return lines
}

type worktreeRemoval struct {
	id                 string
	scope              retainedScope
	input              api.AgentWorktreeRemoval
	browseCWD          string
	running, observing bool
	holders            []api.Target
}

type worktreeRemovalMsg struct {
	attempt *worktreeRemoval
	result  fleetclient.Result
}

func (m *model) runWorktreeRemoval(attempt *worktreeRemoval, observe bool) tea.Cmd {
	attempt.running, attempt.observing = true, observe
	return func() tea.Msg {
		if observe {
			return worktreeRemovalMsg{attempt, m.client.WorktreeRemoval(m.ctx, attempt.scope.machine, attempt.id)}
		}
		return worktreeRemovalMsg{attempt, m.client.RemoveWorktree(m.ctx, attempt.scope.machine, attempt.id, attempt.input)}
	}
}

func (m *model) settleWorktreeRemoval(message worktreeRemovalMsg) tea.Cmd {
	attempt := message.attempt
	if m.worktreeRemoval != attempt {
		return nil
	}
	attempt.running = false
	receipt, ok := message.result.Value.(api.AgentWorktreeRemovalReceipt)
	if !message.result.OK || !ok || receipt.ActionID != attempt.id || receipt.State == "unknown" {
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
	if p := m.fold.conversations; p != nil && p.worktrees != nil && p.scope == attempt.scope &&
		(p.worktrees.CWD == attempt.input.CWD || p.cwd == attempt.browseCWD) {
		p.worktreeNotice = notice
		if len(receipt.Holders) != 0 {
			attempt.holders = receipt.Holders
			p.worktreeOffer = attempt
		}
		p.worktrees = &api.AgentWorktreePage{}
		return m.searchConversations(p.query)
	}
	m.inform(notice)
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
