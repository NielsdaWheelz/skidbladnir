package sessionui

import (
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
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
	field      composerField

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
		p.local.Revision != h.revision || !slices.EqualFunc(p.local.Draft, h.parked, textedit.SameSegment) ||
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
		slices.EqualFunc(editor.Segments, edit.Draft, textedit.SameSegment) && slices.Equal(editor.ThreadReferences, edit.Threads)
}

func (p *passageView) endPromptHistory() {
	h := p.historyCycle
	p.historyCycle = nil
	if h != nil && h.cancel != nil {
		h.cancel()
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
		slices.EqualFunc(e.result.Editor.Segments, e.edit.Draft, textedit.SameSegment) {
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
		if textedit.Claims(textedit.Lines, tea.Key(key)) {
			if h.draft != nil || k == "up" {
				return true
			}
		}
		if h.draft != nil && (k == "enter" || k == "tab") {
			return true // Dispatch adopts only a key with an effect.
		}
		p.endPromptHistory()
	case tea.PasteMsg:
		if h.draft != nil {
			return true // A refused paste leaves the parked draft alone.
		}
		p.endPromptHistory()
	case tea.MouseClickMsg, tea.BlurMsg:
		p.endPromptHistory()
	}
	return true
}

func (p *passageView) adoptPromptHistory(draft []api.ReviewSegment, caret int, attachments []passageAttachment) bool {
	h := p.historyCycle
	if !h.current(p) || p.latest.Editor.Revision != p.local.Revision {
		p.endPromptHistory()
		p.fail("draft changed · review the current draft")
		return false
	}
	if h.sealed != nil && p.local.Edit != nil {
		p.fail("finish the current file edit before replacing this draft")
		return false
	}
	if h.sealed != nil && len(attachments) != 0 {
		p.fail("finish replacing the parked draft's files before adding a pasted file")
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
	p.local.MainAttachments, p.local.MainThreads = attachments, nil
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
	p.mainField = composerField{}
	p.editGeneration++
	return true
}

func (p *passageView) cyclePromptEdge(down bool) tea.Cmd {
	if h := p.historyCycle; h != nil {
		if !h.current(p) {
			p.endPromptHistory()
		} else if h.draft != nil {
			step := 1
			if down {
				step = -1
			}
			p.stepPromptHistory(step)
		}
		return nil
	}
	if down || !p.canCycleHistory() || p.latest.Editor.Revision != p.local.Revision {
		return nil
	}
	h := &passageHistoryCycle{
		target: *p.latest.Target, epoch: p.latest.Epoch, editor: p.local.ID, revision: p.local.Revision,
		generation: p.editGeneration, parked: slices.Clone(p.local.Draft), parkedAt: p.local.Caret,
		files: slices.Clone(p.local.MainAttachments), refs: slices.Clone(p.local.MainThreads), row: -1,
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
		h.caret = textedit.SegmentsSize(h.draft)
		h.field = composerField{}
		return
	}
	if step < 0 {
		p.endPromptHistory()
		return
	}
	if h.row < 0 {
		p.endPromptHistory()
		p.receipt("no earlier inputs")
		if len(h.list.Entries) != 0 {
			p.fail(h.list.Entries[0].Unavailable)
		}
	}
	if h.list.More {
		p.receipt("earlier inputs limited · ctrl+r to search")
	}
}
