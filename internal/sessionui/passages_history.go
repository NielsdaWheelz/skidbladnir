package sessionui

import (
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

type passageInputHistory struct {
	target  api.ReviewTarget
	epoch   string
	cwd     string
	initial []api.ReviewSegment
	query   field
	scope   string
	search  int
	list    api.ReviewInputHistory
	row     int
	loading bool
	saving  bool
}

// The footer only needs to know whether ↑ can recall text. Keep no prompt contents.
type passageHistoryHint struct {
	target api.ReviewTarget
	epoch  string
}

type passageHistoryRead struct {
	sealed []passageAttachment
	view   *passageView
	picker *passageInputHistory
	cycle  *passageHistoryCycle
	search int
	list   api.ReviewInputHistory
	err    error
}

type passageHistorySaved struct {
	view   *passageView
	picker *passageInputHistory
	result api.ReviewEditorResult
	err    error
}

func (p *passageView) openInputHistory() tea.Cmd {
	p.browser.status.begin()
	if p.note || p.child != nil || !p.workCurrent || p.latest.Target == nil || p.latest.Editor == nil ||
		!slices.Contains(p.latest.Capabilities, api.ReviewInputHistoryCapability) {
		return nil
	}

	p.inputHistory = &passageInputHistory{
		target: *p.latest.Target, epoch: p.latest.Epoch, cwd: p.cwd, initial: slices.Clone(p.local.Draft), query: readerQuery("", api.ReviewInputHistoryQueryLimit),
	}
	return p.readInputHistory()
}

func (p *passageView) readInputHistory() tea.Cmd {
	h := p.inputHistory
	h.search++
	if h.scope == "project" && h.cwd != p.cwd {
		h.loading = false
		h.list = api.ReviewInputHistory{}
		p.fail("active workspace changed · reopen input history")
		return nil
	}
	h.loading = true
	search := h.search

	in := api.ReviewInputHistoryQuery{Target: h.target, Epoch: h.epoch, Query: h.query.text(), Scope: h.scope}
	return p.queryInputHistory(in, passageHistoryRead{view: p, picker: h, search: search})
}

func (p *passageView) queryInputHistory(in api.ReviewInputHistoryQuery, result passageHistoryRead) tea.Cmd {
	ctx := p.ctx
	h := result.cycle
	shared := h != nil && hasSharedStashFiles(h.files)
	if shared {
		ctx, h.cancel = context.WithCancel(ctx)
	}
	return func() tea.Msg {
		result.list, result.err = p.client.ReviewInputHistory(ctx, in)
		if shared && result.err == nil && len(result.list.Entries) != 0 {
			// The cycle owns the temporary copies until adoption or cancellation.
			result.sealed, _, result.err = p.sealStashFiles(ctx, h.target, h.epoch, h.files)
		}
		return result
	}
}

func (p *passageView) rememberInputHistory(target api.ReviewTarget, epoch string, list api.ReviewInputHistory) {
	if !p.workScope(target, epoch) {
		return
	}
	p.historyHint = nil
	if slices.ContainsFunc(list.Entries, func(e api.ReviewInputHistoryEntry) bool {
		return e.Text != "" && e.Unavailable == ""
	}) {
		p.historyHint = &passageHistoryHint{target: target, epoch: epoch}
	}
}

func (p *passageView) acceptInputHistory(event passageHistoryRead) {
	if event.view != p {
		return
	}
	if cycle := event.cycle; cycle != nil {
		if p.historyCycle != cycle {
			return
		}
		if !cycle.current(p) || event.err != nil {
			p.endPromptHistory()
			if event.err != nil {
				p.fail(reviewError(event.err))
			}
			return
		}
		p.rememberInputHistory(cycle.target, cycle.epoch, event.list)
		cycle.list, cycle.sealed = event.list, event.sealed
		p.stepPromptHistory(1)
		return
	}
	if h := p.inputHistory; h != nil && h == event.picker && h.search == event.search {
		h.loading = false
		h.row, h.list = 0, event.list
		if event.err != nil {
			p.fail(reviewError(event.err))
		} else if h.scope == "" && h.query.text() == "" {
			p.rememberInputHistory(h.target, h.epoch, event.list)
		}
	}
}

func (p *passageView) inputHistoryKey(key tea.KeyPressMsg) tea.Cmd {
	h := p.inputHistory
	if h.saving {
		return nil
	}
	if input := h.query.key(tea.Key(key)); input.handled {
		cmd := p.browser.fieldEffect(&h.query, input)
		if input.changed {
			return tea.Batch(cmd, p.readInputHistory())
		}
		return cmd
	}
	switch key.String() {
	case "esc", "ctrl+c":
		p.inputHistory = nil
	case "ctrl+r", "down":
		h.row = max(0, min(len(h.list.Entries)-1, h.row+1))
	case "up":
		h.row = max(0, h.row-1)
	case "ctrl+s":
		if h.target.Foreground.Provider != "Claude" {
			h.row = max(0, h.row-1)
			break
		}
		switch h.scope {
		case "":
			h.scope = "session"
		case "session":
			h.scope = "project"
		default:
			h.scope = ""
		}
		return p.readInputHistory()
	case "enter":
		if !h.loading && len(h.list.Entries) != 0 {
			return p.restoreInputHistory(h)
		}
	}
	return nil
}

func (p *passageView) restoreInputHistory(h *passageInputHistory) tea.Cmd {
	entry := h.list.Entries[h.row]
	if entry.Unavailable != "" {
		p.fail(entry.Unavailable)
		return nil
	}
	editor := p.latest.Editor
	if !p.workCurrent || p.latest.Target == nil || *p.latest.Target != h.target || p.latest.Epoch != h.epoch ||
		h.scope == "project" && h.cwd != p.cwd ||
		editor == nil || editor.ID != p.local.ID || editor.Revision != p.local.Revision ||
		!slices.EqualFunc(p.local.Draft, h.initial, textedit.SameSegment) {
		p.fail("draft or conversation changed · reopen input history")
		return nil
	}
	if p.local.Dirty || p.local.Edit != nil || p.local.Delivery != nil || p.local.WaitRevision != 0 ||
		p.sendAfterEdit != nil || editor.Pending != "" || editor.UnknownAction != "" {
		p.fail("wait for the current draft edit or send to settle")
		return nil
	}
	parts := []api.ReviewSegment{{Text: &entry.Text}}
	in := api.ReviewEditorEdit{
		SessionProtocol: api.ManagedSessionProtocol, RequireIdle: true, Target: h.target, Epoch: h.epoch,
		Editor: editor.ID, ExpectedRevision: editor.Revision, End: textedit.SegmentsSize(editor.Segments),
		Caret: textedit.SegmentsSize(parts), Segments: parts,
	}
	id := newUUID()
	h.saving = true
	return func() tea.Msg {
		result, err := p.client.EditManaged(p.ctx, id, in)
		return passageHistorySaved{p, h, result, err}
	}
}

func (p *passageView) inputHistoryPage() (pageContent, string) {
	h := p.inputHistory
	page := pageContent{title: "find previous input"}
	keys := "↑↓ choose · enter restore · esc back"
	if h.target.Foreground.Provider == "Claude" {
		keys += " · ctrl+s scope"
		switch h.scope {
		case "session":
			page.title += " · this session"
		case "project":
			page.title += " · this project"
		default:
			page.title += " · everywhere"
		}
	}
	const prefix = "search  "
	page.lead = line{{text: prefix}}
	if rows := h.query.paint(p.textW-1-len(prefix), 1, !h.saving, nil); len(rows) != 0 {
		page.lead = append(page.lead, rows[0]...)
	}
	if h.loading {
		page.empty = "searching…"
	} else if len(h.list.Entries) == 0 && p.browser.status.result() == nil {
		page.empty = "no matching inputs"
	} else {
		for _, entry := range h.list.Entries {
			page.rows = append(page.rows, line{{text: displaytext.SingleLine(entry.Text)}})
		}
	}
	if h.list.More {
		keys += " · results limited"
	}
	return page, keys
}
