package sessionui

import (
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

type passageInputHistory struct {
	target  api.ReviewTarget
	epoch   string
	cwd     string
	initial []api.ReviewSegment
	query   string
	scope   string
	search  int
	list    api.ReviewInputHistory
	row     int
	loading bool
	saving  bool
}

// The footer only needs to know whether ↑ can recall text. Keep no prompt contents.
type passageHistoryHint struct {
	target    api.ReviewTarget
	epoch     string
	available bool
}

type passageHistoryRead struct {
	hint   *passageHistoryHint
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
	if p.note || p.child != nil || !p.workCurrent || p.latest.Target == nil || p.latest.Editor == nil ||
		!slices.Contains(p.latest.Capabilities, api.ReviewInputHistoryCapability) {
		return nil
	}
	p.notice = ""
	p.inputHistory = &passageInputHistory{
		target: *p.latest.Target, epoch: p.latest.Epoch, cwd: p.cwd, initial: slices.Clone(p.local.Draft),
	}
	return p.readInputHistory()
}

func (p *passageView) readInputHistory() tea.Cmd {
	h := p.inputHistory
	h.search++
	if h.scope == "project" && h.cwd != p.cwd {
		h.loading = false
		h.list = api.ReviewInputHistory{}
		p.notice = "active workspace changed · reopen input history"
		return nil
	}
	h.loading = true
	search := h.search
	p.notice = ""
	in := api.ReviewInputHistoryQuery{Target: h.target, Epoch: h.epoch, Query: h.query, Scope: h.scope}
	return p.queryInputHistory(in, passageHistoryRead{view: p, picker: h, search: search})
}

func (p *passageView) queryInputHistory(in api.ReviewInputHistoryQuery, result passageHistoryRead) tea.Cmd {
	if in.Query == "" && in.Scope == "" && p.latest.Target != nil && *p.latest.Target == in.Target && p.latest.Epoch == in.Epoch {
		h := &passageHistoryHint{target: in.Target, epoch: in.Epoch}
		if previous := p.historyHint; previous != nil && previous.target == in.Target && previous.epoch == in.Epoch {
			h.available = previous.available
		}
		p.historyHint, result.hint = h, h
	}
	return func() tea.Msg { result.list, result.err = p.client.ReviewInputHistory(p.ctx, in); return result }
}

// Check once on arrival, then after a turn finishes if history was empty.
func (p *passageView) refreshHistoryHint(finished bool) tea.Cmd {
	target := p.latest.Target
	h := p.historyHint
	if h != nil && (target == nil || h.target != *target || h.epoch != p.latest.Epoch || finished && !h.available) {
		p.historyHint = nil
	}
	if p.historyHint != nil || !p.canCycleHistory() || !p.composerEmpty() || p.latest.CurrentRoot != "" || p.local.Revision != p.latest.Editor.Revision {
		return nil
	}
	return p.queryInputHistory(api.ReviewInputHistoryQuery{Target: *target, Epoch: p.latest.Epoch}, passageHistoryRead{view: p})
}

func (p *passageView) acceptInputHistory(event passageHistoryRead) {
	if event.view != p {
		return
	}
	if h := event.hint; h != nil {
		if h == p.historyHint && event.err == nil {
			h.available = slices.ContainsFunc(event.list.Entries, func(e api.ReviewInputHistoryEntry) bool {
				return e.Text != "" && e.Unavailable == ""
			})
		}
	}
	if cycle := event.cycle; cycle != nil {
		if p.historyCycle != cycle {
			return
		}
		if !cycle.current(p) || event.err != nil {
			p.endPromptHistory()
			if event.err != nil {
				p.notice = reviewError(event.err)
			}
			return
		}
		cycle.list = event.list
		p.stepPromptHistory(1)
		return
	}
	if h := p.inputHistory; h != nil && h == event.picker && h.search == event.search {
		h.loading = false
		h.row, h.list = 0, event.list
		if event.err != nil {
			p.notice = reviewError(event.err)
		}
	}
}

func (p *passageView) typeInputHistory(text string) tea.Cmd {
	h := p.inputHistory
	if h.saving || text == "" || strings.ContainsFunc(text, displaytext.IsControl) || len(h.query)+len(text) > api.ReviewInputHistoryQueryLimit {
		return nil
	}
	h.query += text
	return p.readInputHistory()
}

func (p *passageView) inputHistoryKey(key tea.KeyPressMsg) tea.Cmd {
	h := p.inputHistory
	if h.saving {
		return nil
	}
	switch key.String() {
	case "esc":
		p.inputHistory, p.notice = nil, ""
	case "backspace":
		_, n := utf8.DecodeLastRuneInString(h.query)
		h.query = h.query[:len(h.query)-n]
		return p.readInputHistory()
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
	default:
		return p.typeInputHistory(key.Text)
	}
	return nil
}

func (p *passageView) restoreInputHistory(h *passageInputHistory) tea.Cmd {
	entry := h.list.Entries[h.row]
	if entry.Unavailable != "" {
		p.notice = entry.Unavailable
		return nil
	}
	editor := p.latest.Editor
	if !p.workCurrent || p.latest.Target == nil || *p.latest.Target != h.target || p.latest.Epoch != h.epoch ||
		h.scope == "project" && h.cwd != p.cwd ||
		editor == nil || editor.ID != p.local.ID || editor.Revision != p.local.Revision ||
		!slices.EqualFunc(p.local.Draft, h.initial, passageSameSegment) {
		p.notice = "draft or conversation changed · reopen input history"
		return nil
	}
	if p.local.Dirty || p.local.Edit != nil || p.local.Delivery != nil || p.local.WaitRevision != 0 ||
		p.sendAfterEdit != nil || editor.Pending != "" || editor.UnknownAction != "" {
		p.notice = "wait for the current draft edit or send to settle"
		return nil
	}
	parts := []api.ReviewSegment{{Text: &entry.Text}}
	in := api.ReviewEditorEdit{
		SessionProtocol: api.ManagedSessionProtocol, RequireIdle: true, Target: h.target, Epoch: h.epoch,
		Editor: editor.ID, ExpectedRevision: editor.Revision, End: passageDraftSize(editor.Segments),
		Caret: passageDraftSize(parts), Segments: parts,
	}
	id := newUUID()
	h.saving = true
	return func() tea.Msg {
		result, err := p.client.EditManaged(p.ctx, id, in)
		return passageHistorySaved{p, h, result, err}
	}
}

func (p *passageView) paintInputHistory(line func(int, string)) {
	h := p.inputHistory
	title := "Find previous input"
	if h.target.Foreground.Provider == "Claude" {
		switch h.scope {
		case "session":
			title += " · this session"
		case "project":
			title += " · this project"
		default:
			title += " · everywhere"
		}
	}
	line(0, title)
	line(1, "search  "+displaytext.SingleLine(h.query))
	if h.loading {
		line(3, "Searching…")
	} else if len(h.list.Entries) == 0 && p.notice == "" {
		line(3, "No matching inputs")
	} else {
		count := max(1, p.height-5)
		first := max(0, h.row-count+1)
		for i, entry := range h.list.Entries[first:min(len(h.list.Entries), first+count)] {
			cursor := "  "
			if first+i == h.row {
				cursor = "> "
			}
			line(3+i, cursor+displaytext.SingleLine(entry.Text))
		}
	}
	hint := "↑/↓ choose · enter restore to draft · esc cancel"
	if h.target.Foreground.Provider == "Claude" {
		hint += " · ctrl+s scope"
	}
	if h.list.More {
		hint += " · results limited"
	}
	line(p.height-2, hint)
	if h.saving {
		line(p.height-1, "Restoring draft…")
	} else if p.notice != "" {
		line(p.height-1, displaytext.SingleLine(p.notice))
	} else if len(h.list.Entries) != 0 {
		line(p.height-1, h.list.Entries[h.row].Unavailable)
	}
}
