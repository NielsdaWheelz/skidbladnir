package sessionui

import (
	"cmp"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
)

type savedHistoryView struct {
	machine, thread, title string
	selection              *api.SavedConversationScope
	page                   api.ThreadReferencePage
	previous               []string
	after                  string
	row, link, top         int
	loading                bool
	problem                string
	file                   *linkedFileView
}
type savedHistoryRead struct {
	view *savedHistoryView
	page api.ThreadReferencePage
	err  error
}

func (h *savedHistoryView) read(m *model, after string) tea.Cmd {
	h.after, h.loading, h.problem = after, true, ""
	h.page = api.ThreadReferencePage{}
	h.row, h.link, h.top = 0, 0, 0
	return func() tea.Msg {
		p, err := m.client.ReadAppHistory(m.ctx, h.machine, api.AppHistoryRequest{Thread: h.thread, After: after, Selection: h.selection})
		return savedHistoryRead{h, p, err}
	}
}
func (h *savedHistoryView) accept(r savedHistoryRead) {
	h.loading = false
	if r.err != nil {
		h.problem = "saved history unavailable · " + reviewError(r.err)
		return
	}
	h.page = r.page
}
func (h *savedHistoryView) lines(source retainedSelection, profile identity.Identity, room, width int) []line {
	if room <= 0 {
		return nil
	}
	header := "saved history · " + displaytext.SingleLine(h.title)
	var rows []string
	switch {
	case h.file != nil:
		header = "linked file · " + displaytext.SingleLine(h.file.name)
		rows = h.file.rows(width, max(1, room-1))
	case h.loading:
		rows = []string{"reading saved messages…"}
	case h.problem != "":
		// The browser reports the failed read above its footer.
	case len(h.page.Messages) == 0:
		rows = []string{"no saved messages"}
	default:
		msg := h.page.Messages[h.row]
		header += fmt.Sprintf(" · %s · %d/%d", displaytext.SingleLine(msg.Role), h.row+1, len(h.page.Messages))
		body := msg.Text
		if links := msg.LinkedFiles; len(links) > 0 {
			body = fmt.Sprintf("linked file %d · %s\n\n", links[h.link].Index+1, displaytext.SingleLine(links[h.link].Label)) + body
		}
		rows = wrapped(body, width)
	}
	if h.file == nil {
		if h.after == "" && h.row == 0 {
			identity := []string{
				"project " + cmp.Or(source.row.Project, source.project()) + " · " + source.row.CWD,
				"machine " + source.scope.machine + " · " + profile.Mark(),
				"account " + source.scope.account,
				"thread " + source.row.Conversation.Thread,
			}
			if at, err := time.Parse(time.RFC3339Nano, source.row.UpdatedAt); err == nil {
				identity = append(identity, "last active "+at.Local().Format("2006-01-02 15:04 MST"))
			}
			identity = append(identity, "")
			rows = append(wrappedParagraphs(identity, width), rows...)
		}
		h.top = min(h.top, max(0, len(rows)-max(1, room-1)))
		rows = rows[h.top:]
	}
	out := []line{{{text: header, bold: true}}}
	for _, row := range rows[:min(len(rows), room-1)] {
		out = append(out, line{{text: row}})
	}
	return out
}
func (m *model) savedHistoryKeys(p *conversationPicker) []key {
	h := p.history
	back := key{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(*model) tea.Cmd {
		if h.file != nil {
			h.file.cancel()
			h.file = nil
		} else {
			p.history = nil
			return m.closeSavedDetail(p)
		}
		return nil
	}}
	keys := []key{back}
	if m.savedScopeProblem(p.scope) != "" {
		return keys
	}
	scroll := func(by int) tea.Cmd {
		if f := h.file; f != nil {
			f.top = max(0, f.top+by)
		} else {
			h.top = max(0, h.top+by)
		}
		return nil
	}
	keys = append(keys, key{keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "read", act: func(*model) tea.Cmd { return scroll(-1) }}, key{keys: []string{"down"}, keepsResult: true, act: func(*model) tea.Cmd { return scroll(1) }})
	if f := h.file; f != nil {
		if f.pagedText() {
			keys = append(keys, key{keys: []string{"left"}, keepsResult: true, show: "←→", label: "page", rank: 2, act: func(*model) tea.Cmd { f.showText(-1); return nil }}, key{keys: []string{"right"}, keepsResult: true, act: func(*model) tea.Cmd { f.showText(1); return nil }})
		}
		if f.pin != nil {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "open file", rank: 1, act: func(*model) tea.Cmd { return f.open() }})
		}
		return keys
	}
	if h.loading {
		return keys
	}
	move := func(by int) tea.Cmd {
		next := h.row + by
		if next >= len(h.page.Messages) && h.page.Next != "" {
			h.previous = append(h.previous, h.after)
			return h.read(m, h.page.Next)
		}
		if next < 0 && len(h.previous) > 0 {
			last := len(h.previous) - 1
			cursor := h.previous[last]
			h.previous = h.previous[:last]
			return h.read(m, cursor)
		}
		if next >= 0 && next < len(h.page.Messages) {
			h.row, h.link, h.top = next, 0, 0
		}
		return nil
	}
	keys = append(keys, key{keys: []string{"left"}, keepsResult: true, show: "←→", label: "message", rank: 2, act: func(*model) tea.Cmd { return move(-1) }}, key{keys: []string{"right"}, keepsResult: true, act: func(*model) tea.Cmd { return move(1) }})
	if h.row >= len(h.page.Messages) {
		return keys
	}
	msg := h.page.Messages[h.row]
	if len(msg.LinkedFiles) > 0 {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "inspect file", rank: 1, act: func(*model) tea.Cmd {
			var cmd tea.Cmd
			h.file, cmd = newLinkedFile(m.ctx, m.client, fleetclient.LinkedFileSource{Machine: h.machine, Saved: api.AppHistoryRequest{Thread: h.thread, Item: msg.ID, Selection: h.selection}, Link: msg.LinkedFiles[h.link]})
			return cmd
		}})
		if len(msg.LinkedFiles) > 1 {
			keys = append(keys, key{keys: []string{"tab"}, keepsResult: true, show: "tab", label: "choose file", rank: 2, act: func(*model) tea.Cmd { h.link = (h.link + 1) % len(msg.LinkedFiles); h.top = 0; return nil }})
		}
	}
	return keys
}
