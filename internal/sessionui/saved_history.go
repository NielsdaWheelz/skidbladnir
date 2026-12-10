package sessionui

import (
	"cmp"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type savedHistoryView struct {
	source    retainedSelection
	anchor    browserRowKey
	host      savedHost
	profile   string
	size      func() (int, int)
	page      api.ThreadReferencePage
	previous  []string
	after     string
	row, link int
	loading   bool
	problem   string
	file      *linkedFileView
}

type savedHistoryRead struct {
	view *savedHistoryView
	page api.ThreadReferencePage
	err  error
}

func (m *model) openSavedPreview(row browserRow) tea.Cmd {
	source := *row.saved
	host, why := m.currentSavedHost(source.scope.machine)
	if why != "" {
		m.fail(why)
		return nil
	}
	h := &savedHistoryView{source: source, anchor: row.key, host: host,
		profile: m.profileIdentity(source.scope.machine, source.scope.provider, source.scope.profile).Mark(),
		size: func() (int, int) {
			_, _, width, height := m.stage()
			return width, height
		},
	}
	p := &page{place: h}
	retired := m.openPage(p)
	if m.page() != p {
		return retired
	}
	return tea.Batch(retired, h.read(m, ""))
}

func (h *savedHistoryView) request() api.AppHistoryRequest {
	r := h.source
	return api.AppHistoryRequest{Thread: r.row.Conversation.Thread,
		Selection: &api.SavedConversationScope{Profile: r.scope.profile, Account: r.scope.account, CWD: r.row.CWD}}
}

func (h *savedHistoryView) read(m *model, after string) tea.Cmd {
	h.after, h.loading, h.problem = after, true, ""
	h.page = api.ThreadReferencePage{}
	h.row, h.link = 0, 0
	req := h.request()
	req.After = after
	ctx, client, host := m.ctx, m.client, h.host
	return func() tea.Msg {
		p, err := client.ReadSavedHistoryAt(ctx, host.authority, host.route, req)
		return savedHistoryRead{h, p, err}
	}
}

func (m *model) acceptSavedHistory(r savedHistoryRead) {
	p := m.page()
	if p == nil || p.place != r.view {
		return
	}
	h := r.view
	h.loading = false
	switch {
	case h.host.refusal(m) != "":
		h.problem = h.host.refusal(m)
	case m.savedScopeProblem(h.source.scope) != "":
		h.problem = m.savedScopeProblem(h.source.scope)
	case r.err != nil:
		h.problem = "saved history unavailable · " + reviewError(r.err)
	default:
		h.page = r.page
	}
	p.cursor, p.top = 0, 0
}

func (h *savedHistoryView) content() pageContent {
	s := h.source
	width, height := h.size()
	width = max(1, width-2)
	c := pageContent{title: "saved preview · " + displaytext.SingleLine(s.title())}
	if h.file != nil {
		c.title = "linked file · " + displaytext.SingleLine(h.file.name)
		for _, row := range h.file.rows(width, max(1, height-pageBody)) {
			c.rows = append(c.rows, line{{text: row}})
		}
		return c
	}
	switch {
	case h.loading:
		c.empty = "reading saved messages…"
	case h.problem != "":
		c.empty = h.problem
	case len(h.page.Messages) == 0:
		c.empty = "no saved messages"
	default:
		msg := h.page.Messages[h.row]
		c.title += fmt.Sprintf(" · %s · %d/%d", displaytext.SingleLine(msg.Role), h.row+1, len(h.page.Messages))
		body := msg.Text
		if len(msg.LinkedFiles) > 0 {
			link := msg.LinkedFiles[h.link]
			body = fmt.Sprintf("linked file %d · %s\n\n", link.Index+1, displaytext.SingleLine(link.Label)) + body
		}
		var details []string
		if h.after == "" && h.row == 0 {
			details = []string{
				"project " + cmp.Or(s.row.Project, s.project()) + " · " + s.row.CWD,
				"machine " + s.scope.machine + " · " + h.profile,
				"account " + s.scope.account,
				"thread " + s.row.Conversation.Thread,
			}
			if at, err := time.Parse(time.RFC3339Nano, s.row.UpdatedAt); err == nil {
				details = append(details, "last active "+at.Local().Format("2006-01-02 15:04 MST"))
			}
			details = append(details, "")
		}
		for _, row := range append(wrappedParagraphs(details, width), wrapped(body, width)...) {
			c.rows = append(c.rows, line{{text: row}})
		}
	}
	return c
}

func (h *savedHistoryView) keys(m *model, p *page) []key {
	back := key{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd {
		if h.file != nil {
			h.file.cancel()
			h.file = nil
			p.cursor, p.top = 0, 0
			return nil
		}
		if i := m.browserKeyIndex(h.anchor); i >= 0 {
			m.navigateRow(i)
		}
		return m.leavePage(p, true)
	}}
	keys := []key{back}
	if h.host.refusal(m) != "" || m.savedScopeProblem(h.source.scope) != "" || h.loading {
		return keys
	}
	if f := h.file; f != nil {
		scroll := func(by int) func(*model) tea.Cmd {
			return func(*model) tea.Cmd { f.top = max(0, f.top+by); return nil }
		}
		keys = append(keys, key{keys: []string{"up"}, show: "↑↓", label: "read", keepsResult: true, act: scroll(-1)},
			key{keys: []string{"down"}, keepsResult: true, act: scroll(1)})
		if f.pagedText() {
			keys = append(keys, key{keys: []string{"left"}, show: "←→", label: "page", keepsResult: true, act: func(*model) tea.Cmd { f.showText(-1); return nil }},
				key{keys: []string{"right"}, keepsResult: true, act: func(*model) tea.Cmd { f.showText(1); return nil }})
		}
		if f.pin != nil {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "open file", rank: 1, act: func(*model) tea.Cmd { return f.open() }})
		}
		return keys
	}
	move := func(by int) func(*model) tea.Cmd {
		return func(m *model) tea.Cmd {
			next := h.row + by
			p.cursor, p.top = 0, 0
			if next >= len(h.page.Messages) && h.page.Next != "" {
				h.previous = append(h.previous, h.after)
				return h.read(m, h.page.Next)
			}
			if next < 0 && len(h.previous) > 0 {
				i := len(h.previous) - 1
				cursor := h.previous[i]
				h.previous = h.previous[:i]
				return h.read(m, cursor)
			}
			if next >= 0 && next < len(h.page.Messages) {
				h.row, h.link = next, 0
			}
			return nil
		}
	}
	if len(h.page.Messages) == 0 {
		return keys
	}
	keys = append(keys, key{keys: []string{"left"}, keepsResult: true, show: "←→", label: "message", rank: 2, act: move(-1)},
		key{keys: []string{"right"}, keepsResult: true, act: move(1)})
	msg := h.page.Messages[h.row]
	if len(msg.LinkedFiles) != 0 {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "inspect file", rank: 1, act: func(m *model) tea.Cmd {
			req := h.request()
			req.Item = msg.ID
			var cmd tea.Cmd
			h.file, cmd = newLinkedFile(m.ctx, m.client, fleetclient.LinkedFileSource{Machine: h.host.authority.Host, Saved: req, Link: msg.LinkedFiles[h.link]})
			p.cursor, p.top = 0, 0
			return cmd
		}})
		if len(msg.LinkedFiles) > 1 {
			keys = append(keys, key{keys: []string{"tab"}, keepsResult: true, show: "tab", label: "choose file", rank: 2, act: func(*model) tea.Cmd { h.link = (h.link + 1) % len(msg.LinkedFiles); return nil }})
		}
	}
	return keys
}
