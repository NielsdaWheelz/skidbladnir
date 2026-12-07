package sessionui

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// A history entry is a private view over the parked main editor. Polling and
// journaling continue to use the parked draft, including its staged files.
type passageHistoryCycle struct {
	sealed     []passageAttachment
	cancel     context.CancelFunc
	target     api.ReviewTarget
	epoch      string
	stashID    string
	editor     string
	revision   int64
	generation uint64
	parked     []api.ReviewSegment
	parkedAt   int
	files      []passageAttachment
	refs       []api.ReviewThreadReference
	selection  *composerSelection

	list  api.ReviewInputHistory
	row   int
	draft []api.ReviewSegment
	caret int
}

func (p *passageView) canCycleHistory() bool {
	page, local := &p.latest, &p.local
	return p.visible() && p.focus == passageEditor && !p.note && p.child == nil && p.inputHistory == nil &&
		p.workCurrent && page.Target != nil && page.Epoch != "" && page.Editor != nil &&
		page.Activity != "offline" && (page.Lifecycle == nil || page.Lifecycle.State != "archived") &&
		slices.Contains(page.Capabilities, api.ReviewInputHistoryCapability) &&
		!p.localUnavailable && local.Switch == nil && local.SideChat == nil && !local.Conflict && local.Delivery == nil &&
		local.WaitRevision == 0 && p.sendAfterEdit == nil && page.Editor.Pending == "" &&
		!page.Editor.PendingClaimed && page.Editor.UnknownAction == "" && local.ID == page.Editor.ID
}

func (h *passageHistoryCycle) current(p *passageView) bool {
	if !p.canCycleHistory() || *p.latest.Target != h.target || p.latest.Epoch != h.epoch ||
		p.local.ID != h.editor || p.editGeneration != h.generation || p.local.Caret != h.parkedAt ||
		p.local.Revision != h.revision || !slices.EqualFunc(p.local.Draft, h.parked, passageSameSegment) ||
		!slices.Equal(p.local.MainAttachments, h.files) || !slices.Equal(p.local.MainThreads, h.refs) {
		return false
	}
	editor := p.latest.Editor
	if editor.Revision == h.revision {
		return true
	}
	// A poll can precede the receipt for our own already submitted edit.
	edit := p.local.Edit
	return edit != nil && edit.Request.ExpectedRevision == h.revision && editor.Revision == h.revision+1 &&
		slices.EqualFunc(editor.Segments, edit.Draft, passageSameSegment) && slices.Equal(editor.ThreadReferences, edit.Threads)
}

func (p *passageView) endPromptHistory() {
	h := p.historyCycle
	p.historyCycle = nil
	if h != nil && h.cancel != nil {
		h.cancel()
	}
	if h != nil && h.draft != nil {
		p.selection = h.selection
		p.editorRange() // An edit by another client can have expired the old selection.
	}
}

// Receipts advance the pin only for our own parked edit. Transcript polls,
// an interrupted turn, and unrelated journal writes do not accept the preview.
func (p *passageView) checkPromptHistory(msg tea.Msg) {
	h := p.historyCycle
	if h == nil {
		return
	}
	if e, ok := msg.(passageEditResponse); ok && e.view == p && e.err == nil && e.edit != nil &&
		(e.result.State == "applied" || e.result.State == "same") && e.edit.Request.Editor == h.editor &&
		e.edit.Request.ExpectedRevision == h.revision && e.result.Editor.Revision == h.revision+1 &&
		(e.result.AppliedRevision == 0 || e.result.AppliedRevision == e.result.Editor.Revision) &&
		slices.EqualFunc(e.result.Editor.Segments, e.edit.Draft, passageSameSegment) {
		h.revision = e.result.Editor.Revision
	}
	if !h.current(p) {
		p.endPromptHistory()
	}
}

// Leave a pending read on intervening input. After a read, navigation works on
// its private caret. An explicit edit or send adopts that entry as a main draft.
func (p *passageView) preparePromptHistory(msg tea.Msg) bool {
	h := p.historyCycle
	if h == nil {
		return true
	}
	switch key := msg.(type) {
	case tea.KeyPressMsg:
		k := key.String()
		switch k {
		case "up", "down":
			if k == "down" && h.draft == nil {
				p.endPromptHistory()
			}
			return true
		case "left", "right", "home", "end", "shift+left", "shift+right", "shift+home", "shift+end":
			if h.draft == nil {
				p.endPromptHistory()
			}
			return true
		}
		if h.draft != nil {
			switch k {
			case "enter", "tab":
				return p.adoptPromptHistory(h.draft, h.caret)
			case "delete", "backspace", "shift+enter":
				return true // replaceEditor adopts only a successful replacement.
			}
			if key.Text != "" && key.Mod & ^(tea.ModShift|tea.ModCapsLock|tea.ModNumLock) == 0 {
				return true
			}
		}
		p.endPromptHistory()
	case tea.PasteMsg:
		if h.draft != nil && key.Content != "" && !strings.ContainsRune(key.Content, 0) {
			// A large paste can stage a file without changing any text.
			return p.adoptPromptHistory(h.draft, h.caret)
		}
		p.endPromptHistory()
	case tea.MouseClickMsg, tea.BlurMsg:
		p.endPromptHistory()
	}
	return true
}

func (p *passageView) adoptPromptHistory(draft []api.ReviewSegment, caret int) bool {
	h := p.historyCycle
	if !h.current(p) || p.latest.Editor.Revision != p.local.Revision {
		p.endPromptHistory()
		p.notice = "draft changed · review the current draft"
		return false
	}
	if h.sealed != nil && p.local.Edit != nil {
		p.notice = "finish the current file edit before replacing this draft"
		return false
	}
	if len(h.parked)+len(h.files)+len(h.refs) != 0 {
		if h.stashID == "" {
			h.stashID = newUUID()
		}
		files := h.files
		if h.sealed != nil {
			files = h.sealed
		}
		if !p.keepDraft(h.stashID, h.parked, h.refs, files) {
			return false
		}
	}
	prior := p.local
	p.local.Draft, p.local.Caret, p.local.Dirty = draft, caret, true
	p.local.MainAttachments, p.local.MainThreads = nil, nil
	if h.sealed != nil {
		p.local.Edit = p.newLocalEdit(true)
		p.local.Edit.Request.ClearAttachments = true
	}
	if !p.persist() {
		p.local = prior
		return false
	}
	p.historyCycle = nil
	if h.cancel != nil {
		h.cancel()
	}
	for _, file := range h.files {
		p.releaseAttachment(file)
	}
	if s := p.selection; s != nil && s.owner == &h.draft {
		s.owner = &p.local.Draft
	}
	p.editorRange()
	p.editGeneration++
	return true
}

func (p *passageView) movePrompt(vertical int) tea.Cmd {
	_, caret := p.editorText()
	type position struct{ row, column int }
	var stops []position
	_, width := p.composerFrame()
	p.layoutComposer(width, 0, func(row, column int) {
		stops = append(stops, position{row, column})
	})
	if *caret < 0 || *caret >= len(stops) {
		return nil
	}
	at := stops[*caret]
	targetRow := at.row + vertical
	if targetRow >= 0 && targetRow <= stops[len(stops)-1].row {
		// Land on the closest grapheme or chip boundary in the adjacent row.
		best := -1
		for i, pos := range stops {
			if pos.row == targetRow && (best < 0 || max(pos.column-at.column, at.column-pos.column) <
				max(stops[best].column-at.column, at.column-stops[best].column)) {
				best = i
			}
		}
		*caret, p.selection = best, nil
		return nil
	}
	if h := p.historyCycle; h != nil {
		if !h.current(p) {
			p.endPromptHistory()
		} else if h.draft != nil {
			p.stepPromptHistory(-vertical)
		}
		return nil
	}
	if vertical > 0 || !p.canCycleHistory() || p.latest.Editor.Revision != p.local.Revision {
		return nil
	}
	h := &passageHistoryCycle{
		target: *p.latest.Target, epoch: p.latest.Epoch, editor: p.local.ID, revision: p.local.Revision,
		generation: p.editGeneration, parked: slices.Clone(p.local.Draft), parkedAt: p.local.Caret,
		selection: p.selection, files: slices.Clone(p.local.MainAttachments), refs: slices.Clone(p.local.MainThreads), row: -1,
	}
	p.historyCycle = h
	return p.queryInputHistory(api.ReviewInputHistoryQuery{Target: h.target, Epoch: h.epoch}, passageHistoryRead{view: p, cycle: h})
}

func (p *passageView) stepPromptHistory(step int) {
	h := p.historyCycle
	for i := h.row + step; i >= 0 && i < len(h.list.Entries); i += step {
		entry := &h.list.Entries[i]
		if entry.Unavailable != "" || entry.Text == "" {
			continue
		}
		h.row = i
		h.draft = []api.ReviewSegment{{Text: &entry.Text}}
		h.caret = passageDraftSize(h.draft)
		p.selection, p.notice = nil, ""
		if len(h.parked)+len(h.files)+len(h.refs) != 0 {
			p.notice = "from history · editing or sending stashes the parked draft"
		}
		return
	}
	if step < 0 {
		p.endPromptHistory()
		return
	}
	if h.row < 0 {
		p.endPromptHistory()
		p.notice = "no earlier inputs"
		if len(h.list.Entries) != 0 {
			p.notice = h.list.Entries[0].Unavailable
		}
	}
	if h.list.More {
		p.notice = "earlier inputs limited · ctrl+r to search"
	}
}
