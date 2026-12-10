package sessionui

import (
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

type issuesPlace struct{ m *model }

func (w issuesPlace) content() pageContent { return w.project(w.m.screen.status) }

func (w issuesPlace) project(shown statusPresentation) pageContent {
	_, _, width, _ := w.m.stage()
	content := pageContent{title: "current issues", empty: "no current issues", more: make(map[int][]line)}
	for _, entry := range shown.entries {
		id := len(content.rows)
		text := issueText(entry.summary, entry.catalog)
		summary := wrapped(displaytext.SingleLine(text), max(1, width-2))
		content.rows = append(content.rows, line{{text: summary[0], role: emberRole}})
		for _, part := range summary[1:] {
			content.more[id] = append(content.more[id], line{{text: part, role: emberRole}})
		}
		if entry.detail != "" {
			for _, part := range wrapped(displaytext.SingleLine(entry.detail), max(1, width-2)) {
				content.more[id] = append(content.more[id], line{{text: part, role: quietRole}})
			}
		}
	}
	if shown.failure != "" {
		content.rows = append(content.rows, statusLine("error · "+shown.failure, emberRole, width-2))
	}
	return content
}

func (w issuesPlace) grant(p *page, shown statusPresentation) statusInspectionKey {
	if p.cursor >= len(shown.entries) || !(shown.entries[p.cursor].action != nil || shown.entries[p.cursor].id.operation != 0) {
		return statusInspectionKey{}
	}
	content := w.project(shown)
	_, _, width, height := w.m.stage()
	room := height - pageBody
	_, top := p.position(content, height)
	// An issue is actionable only while its whole named evidence is shown.
	if width < 12 || content.lineAt(p.cursor) < top || content.lineAt(p.cursor+1) > top+room {
		return statusInspectionKey{}
	}
	entry := shown.entries[p.cursor]
	grant := statusInspectionKey{id: entry.id}
	if entry.action != nil {
		grant.action, grant.use = *entry.action, true
	}
	return grant
}

func (w issuesPlace) keys(m *model, p *page) []key {
	grant := w.grant(p, m.screen.status)
	var keys []key
	allow := func(m *model) string {
		if !m.outerFocused() || m.rail.moving || m.page() != p || !m.statusPainted() ||
			m.status.painted != grant || w.grant(p, m.statusPresentation()) != grant {
			return "wait for the selected issue to paint"
		}
		return ""
	}
	if grant.use {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "show saved chats", rank: 1, keepsResult: true,
			can: allow, act: func(m *model) tea.Cmd {
				m.clearPage(p)
				return m.applySavedStatusAction(grant.action)
			}})
	}
	if grant.id.operation != 0 {
		keys = append(keys, key{keys: []string{"d"}, show: "d", label: "dismiss", rank: 2, keepsResult: true,
			can: allow, act: func(m *model) tea.Cmd {
				m.status.late = slices.DeleteFunc(m.status.late, func(issue statusLateNotice) bool { return issue.operation == grant.id.operation })
				return nil
			}})
	}
	return keys
}

func (m *model) openIssues() tea.Cmd {
	if v := m.pageSpend(); v != nil {
		if _, ownsWrite := v.price.(priceWriting); ownsWrite {
			return nil
		}
	}
	if p := m.page(); p != nil {
		if _, issues := p.place.(issuesPlace); issues {
			return m.leavePage(p, true)
		}
	}
	m.leaveStatusQuestion()
	return m.openPage(&page{place: issuesPlace{m}})
}
