package sessionui

import (
	"fmt"
	"path"
	"strconv"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// Read and mutate separately. The selection sent to the host always comes
// from its immutable inspection result, including the original shell text.
type layoutCommandPicker struct {
	layout   api.WorktreeLayout
	selected int
	scroll   int
	busy     bool
	problem  string
}

func (menu *layoutCommandPicker) count() int {
	return len(menu.layout.Commands) + len(menu.layout.StaleGrants)
}

func (menu *layoutCommandPicker) selection() (api.WorktreeLayoutSelection, string, bool) {
	if menu.selected < len(menu.layout.Commands) {
		row := menu.layout.Commands[menu.selected]
		// Quoting exposes whitespace, terminal controls and Unicode exactly.
		return api.WorktreeLayoutSelection{Project: menu.layout.Project, Kind: row.Kind, Command: row.Command}, strconv.QuoteToASCII(row.Command), row.Approved
	}
	grant := menu.layout.StaleGrants[menu.selected-len(menu.layout.Commands)]
	return api.WorktreeLayoutSelection{Project: grant.Project, Kind: grant.Kind, SHA256: grant.SHA256}, "sha256 " + grant.SHA256, true
}

func (p *conversationPicker) layoutProject() string {
	if p.worktrees.CWD != "" {
		return p.worktrees.CWD
	}
	if path.IsAbs(p.cwd) {
		return p.cwd
	}
	return ""
}

type layoutCommandMsg struct {
	picker *layoutCommandPicker
	result fleetclient.Result
}

func (m *model) requestLayoutCommand(p *conversationPicker, verb string) tea.Cmd {
	menu := p.layoutCommands
	menu.busy, menu.problem = true, ""
	cwd := p.layoutProject()
	selection := api.WorktreeLayoutSelection{Project: cwd}
	if verb != "inspect" {
		selection, _, _ = menu.selection()
	}
	host := p.scope.machine
	return func() tea.Msg {
		result := m.client.WorktreeLayout(m.ctx, host, verb, selection)
		if result.OK && verb != "inspect" && selection.Project != cwd {
			result = m.client.WorktreeLayout(m.ctx, host, "inspect", api.WorktreeLayoutSelection{Project: cwd})
		}
		return layoutCommandMsg{menu, result}
	}
}

func (m *model) settleLayoutCommand(msg layoutCommandMsg) {
	p := m.fold.conversations
	if p == nil || p.layoutCommands != msg.picker {
		return
	}
	menu := msg.picker
	menu.busy = false
	if !msg.result.OK {
		menu.layout = api.WorktreeLayout{}
		menu.problem = msg.result.Error.Code + " · refresh to inspect the current commands"
		return
	}
	menu.layout = msg.result.Value.(api.WorktreeLayout)
	menu.selected = min(menu.selected, max(0, menu.count()-1))
	menu.scroll = 0
}

func (m *model) layoutCommandKeys(p *conversationPicker) []key {
	menu := p.layoutCommands
	keys := []key{{keys: []string{"esc"}, show: "esc", label: "back", keep: true,
		act: func(*model) tea.Cmd { p.layoutCommands = nil; return nil }}}
	if menu.busy || m.conversationScopeProblem() != "" {
		return keys
	}
	keys = append(keys, key{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh",
		act: func(m *model) tea.Cmd { return m.requestLayoutCommand(p, "inspect") }})
	if menu.count() == 0 {
		return keys
	}
	if menu.count() > 1 {
		keys = append(keys, key{keys: []string{"tab"}, show: "tab", label: "next command", act: func(*model) tea.Cmd {
			menu.selected = (menu.selected + 1) % menu.count()
			menu.scroll = 0
			return nil
		}})
	}
	keys = append(keys,
		key{keys: []string{"up"}, show: "↑↓", label: "scroll", act: func(*model) tea.Cmd { menu.scroll = max(0, menu.scroll-1); return nil }},
		key{keys: []string{"down"}, act: func(m *model) tea.Cmd {
			chrome := m.chrome()
			width := max(1, chrome.rowWidth-rowNameStart)
			capacity := m.fold.capacity(chrome.body)
			menu.scroll = min(menu.scroll+1, menu.lastOffset(capacity, width))
			return nil
		}})
	selection, _, approved := menu.selection()
	verb, binding, show := "approve", "ctrl+a", "ctrl-a"
	if approved {
		verb, binding, show = "revoke", "ctrl+x", "ctrl-x"
	}
	return append(keys, key{keys: []string{binding}, show: show,
		label: verb + " " + selection.Kind, rank: 1, can: func(m *model) string {
			if m.fold.capacity(m.chrome().body) <= 3 {
				return "enlarge the window to review the command"
			}
			return ""
		}, act: func(m *model) tea.Cmd { return m.requestLayoutCommand(p, verb) }})
}

func (menu *layoutCommandPicker) lastOffset(capacity, width int) int {
	_, quoted, _ := menu.selection()
	return max(0, (len(quoted)+width-1)/width-max(1, capacity-3))
}

func (menu *layoutCommandPicker) lines(capacity, width int) []line {
	lines := []line{{{text: "project layout commands", bold: true}}}
	project := menu.layout.Project
	if menu.count() > 0 {
		selected, _, _ := menu.selection()
		project = selected.Project
	}
	if project != "" {
		lines = append(lines, line{{text: strconv.QuoteToASCII(project), role: quietRole}})
	}
	switch {
	case menu.busy:
		return append(lines, line{{text: "waiting for host", role: quietRole}})
	case menu.problem != "":
		return append(lines, line{{text: menu.problem, role: goldRole}})
	case menu.count() == 0 && menu.layout.Problem != "":
		return append(lines, line{{text: menu.layout.Problem, role: goldRole}})
	case menu.count() == 0:
		return append(lines, line{{text: "no project-defined worktree commands", role: quietRole}})
	}
	selected, quoted, approved := menu.selection()
	status := "unapproved"
	if selected.SHA256 != "" {
		status = "stale approval"
		if menu.layout.Problem != "" {
			status += " · " + menu.layout.Problem
		}
	} else if approved {
		status = "approved"
	}
	width = max(1, width)
	room := max(0, capacity-3)
	offset := min(menu.scroll, menu.lastOffset(capacity, width))
	count := (len(quoted) + width - 1) / width
	title := selected.Kind + " · " + status
	if count > room && room > 0 {
		title += fmt.Sprintf(" · lines %d–%d of %d", offset+1, min(count, offset+room), count)
	}
	lines = append(lines, line{{text: title, bold: true}})
	for i := offset; i < min(offset+room, count); i++ {
		lines = append(lines, line{{text: quoted[i*width : min((i+1)*width, len(quoted))]}})
	}
	return lines
}
