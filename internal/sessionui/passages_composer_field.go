package sessionui

import (
	"fmt"
	"image"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
	"github.com/charmbracelet/x/ansi"
)

// The journal owns the words and caret. A field remembers the immutable
// segment slice it parsed, and keeps edit history and selection in this view.
type composerField struct {
	segments []api.ReviewSegment
	doc      textedit.Doc
	memory   textedit.Memory
	at       textedit.Cursor
	scroll   int
}

func (f *composerField) document(segments []api.ReviewSegment) textedit.Doc {
	if len(f.segments) != len(segments) || len(segments) != 0 && &f.segments[0] != &segments[0] {
		next := textedit.FromSegments(segments)
		if !textedit.Same(f.doc, next) {
			f.at.Anchor, f.at.End = f.at.Caret, false
		}
		f.segments, f.doc = segments, next
	}
	return f.doc
}

type composerEditor struct {
	segments *[]api.ReviewSegment
	caret    *int
	field    *composerField
}

func (p *passageView) activeComposer() composerEditor {
	if p.child != nil {
		if p.childFieldOwner != p.child.passageChildDraft {
			p.childField, p.childFieldOwner = composerField{}, p.child.passageChildDraft
		}
		return composerEditor{&p.child.Segments, &p.child.Caret, &p.childField}
	}
	if p.note {
		return composerEditor{&p.local.Note, &p.local.NoteCaret, &p.noteComposer}
	}
	if editor := p.latest.Editor; editor != nil && editor.PendingClaimed ||
		p.local.Delivery != nil && p.local.Delivery.Scope == "main" || p.local.WaitRevision != 0 {
		return composerEditor{&p.local.FollowUp, &p.local.FollowCaret, &p.followUpField}
	}
	if h := p.historyCycle; h != nil && h.draft != nil {
		return composerEditor{&h.draft, &h.caret, &h.field}
	}
	return composerEditor{&p.local.Draft, &p.local.Caret, &p.mainField}
}

func (p *passageView) editorText() (*[]api.ReviewSegment, *int) {
	e := p.activeComposer()
	return e.segments, e.caret
}

func (e composerEditor) state() (textedit.Doc, textedit.Cursor) {
	doc := e.field.document(*e.segments)
	caret := max(0, min(*e.caret, len(doc)))
	if e.field.at.Caret != caret {
		e.field.at = textedit.Cursor{Caret: caret, Anchor: caret}
	}
	return doc, e.field.at
}

func (e composerEditor) remember(m textedit.Memory, at textedit.Cursor) {
	*e.caret, e.field.memory, e.field.at = at.Caret, m, at
}

func (p *passageView) composerClaims(key tea.KeyPressMsg) bool {
	child := p.child
	return p.focus == passageEditor && (child == nil || child.field == childQuestion && !child.preview &&
		!child.Confirmed && child.Trust == nil && !child.busy()) && textedit.Claims(textedit.Lines, tea.Key(key))
}

func (p *passageView) editorRange() (int, int) {
	_, at := p.activeComposer().state()
	return min(at.Anchor, at.Caret), max(at.Anchor, at.Caret)
}

func (p *passageView) collapseComposerSelection() bool {
	_, at := p.activeComposer().state()
	for _, field := range []*composerField{&p.mainField, &p.noteComposer, &p.followUpField, &p.childField} {
		field.at.Anchor = field.at.Caret
	}
	if h := p.historyCycle; h != nil {
		h.field.at.Anchor = h.field.at.Caret
	}
	return at.Anchor != at.Caret
}

func (p *passageView) clearComposer() tea.Cmd {
	e := p.activeComposer()
	doc, _ := e.state()
	m, result := e.field.memory.Clear(doc)
	return p.composerResult(e, doc, m, result)
}

func (p *passageView) editKey(key tea.KeyPressMsg) tea.Cmd {
	e := p.activeComposer()
	doc, at := e.state()
	switch key.String() {
	case "enter":
		return p.submit(composerEnter)
	case "tab":
		return p.submit(composerTab)
	case "ctrl+r":
		return p.openInputHistory()
	}
	if strings.ContainsRune(key.Text, 0) {
		return nil
	}
	if key.Text == "/" && !p.note && p.child == nil && len(doc) == 0 && len(p.local.MainThreads) == 0 {
		return p.openCommands()
	}
	if key.Text == "#" && p.canPickPull() && at.Anchor == at.Caret && pullTriggerStart(*e.segments, at.Caret) {
		cmd, saved := p.tryInsertText("#")
		if saved {
			return tea.Batch(cmd, p.openPullPicker(true, ""))
		}
		return cmd
	}
	m, result := e.field.memory.Key(textedit.Lines, doc, at, p.composerMotionLayout, tea.Key(key))
	return p.composerResult(e, doc, m, result)
}

func (p *passageView) composerResult(e composerEditor, doc textedit.Doc, m textedit.Memory, result textedit.Result) tea.Cmd {
	switch result := result.(type) {
	case textedit.Moved:
		p.rememberComposerSelection(e, m, result.To)
	case textedit.Edited:
		cmd, _ := p.applyComposer(e, doc, m, result)
		return cmd
	case textedit.Copied:
		e.field.memory = m
		return p.copyComposer(doc, result.Text)
	case textedit.Cut:
		cmd, saved := p.applyComposer(e, doc, m, result.Edited)
		if saved {
			return tea.Batch(cmd, p.copyComposer(doc, result.Text))
		}
		return cmd
	case textedit.Edge:
		e.field.memory = m
		if p.child == nil && !p.note && e.segments != &p.local.FollowUp {
			return p.cyclePromptEdge(result.Down)
		}
	}
	return nil
}

func (p *passageView) rememberComposerSelection(e composerEditor, m textedit.Memory, at textedit.Cursor) {
	if at.Anchor != at.Caret {
		p.collapseComposerSelection()
		if p.browser != nil {
			p.browser.selectField(nil)
		}
		p.clearSelection()
	}
	e.remember(m, at)
}

func (p *passageView) copyComposer(doc, selected textedit.Doc) tea.Cmd {
	// The selection is a view of doc. Count the citations before it so the
	// clipboard has exactly the visible numbers, also mid-draft.
	number := 0
	for i := range doc {
		if &doc[i] == &selected[0] {
			break
		}
		if segment, _ := doc[i].Segment(); segment.Citation != nil {
			number++
		}
	}
	return p.browser.status.copy(p.ctx, selected.String(func(s api.ReviewSegment) string {
		return composerChipLabel(s, p.textW-2, &number)
	}), "draft selection")
}

func composerChipLabel(s api.ReviewSegment, width int, number *int) string {
	switch {
	case s.PullRequest != nil:
		return ansi.Truncate(fmt.Sprintf("[#%d]", s.PullRequest.Number), width, "…")
	case s.Citation != nil:
		*number++
		return fmt.Sprintf("[%d]", *number)
	case s.ReviewComment != nil:
		return ansi.Truncate("["+displaytext.SingleLine(s.ReviewComment.Label())+"]", width, "…")
	}
	return ""
}

func (p *passageView) replaceEditor(start, end int, insert []api.ReviewSegment) (tea.Cmd, bool) {
	e := p.activeComposer()
	doc, at := e.state()
	// As before, a stale owner range cannot reach past the end of the draft.
	start, end = max(0, min(start, len(doc))), max(0, min(end, len(doc)))
	m, edit := e.field.memory.Replace(doc, at, start, max(start, end), textedit.FromSegments(insert))
	return p.applyComposer(e, doc, m, edit)
}

func (p *passageView) insertText(text string) tea.Cmd {
	cmd, _ := p.tryInsertText(text)
	return cmd
}

func (p *passageView) tryInsertText(text string) (tea.Cmd, bool) {
	if text == "" || strings.ContainsRune(text, 0) {
		return nil, false
	}
	e := p.activeComposer()
	doc, at := e.state()
	m, result := e.field.memory.Insert(textedit.Lines, doc, at, textedit.Plain(text))
	if edit, ok := result.(textedit.Edited); ok {
		return p.applyComposer(e, doc, m, edit)
	}
	return nil, false
}

func (p *passageView) applyComposer(e composerEditor, doc textedit.Doc, m textedit.Memory, edit textedit.Edited) (tea.Cmd, bool) {
	if p.child != nil && p.child.busy() {
		return nil, false
	}
	if edit.Start == edit.End && len(edit.Insert) == 0 {
		p.rememberComposerSelection(e, m, edit.To)
		return nil, true
	}
	next := doc.Replace(edit.Start, edit.End, edit.Insert)
	segments := next.Segments()
	if p.child == nil && len(edit.Insert) != 0 {
		if problem := composerProblem(segments); problem != "" {
			p.fail(problem)
			return nil, false
		}
	}
	if h := p.historyCycle; h != nil && e.segments == &h.draft {
		if !p.adoptPromptHistory(segments, edit.To.Caret, nil) {
			return nil, false
		}
		p.mainField = composerField{segments: segments, doc: next, memory: m, at: edit.To}
		return p.flushEditor(), true
	}
	saved, oldCaret, oldDirty := *e.segments, *e.caret, p.local.Dirty
	*e.segments, *e.caret = segments, edit.To.Caret
	main := e.segments == &p.local.Draft
	p.local.Dirty = oldDirty || main
	var manifest *api.ReviewContextManifest
	if p.child != nil {
		manifest, p.child.Manifest = p.child.Manifest, nil
	}
	if !p.persist() {
		*e.segments, *e.caret, p.local.Dirty = saved, oldCaret, oldDirty
		if p.child != nil {
			p.child.Manifest = manifest
		}
		return nil, false
	}
	e.field.segments, e.field.doc = segments, next
	p.rememberComposerSelection(e, m, edit.To)
	if !main {
		return nil, true
	}
	if p.sendAfterEdit != nil {
		p.sendAfterEdit = nil
		p.fail("draft changed before sending · send again")
	}
	p.editGeneration++
	generation := p.editGeneration
	return tea.Tick(140*time.Millisecond, func(time.Time) tea.Msg { return passageFlush{p, generation} }), true
}

type composerHit struct {
	area  image.Rectangle
	top   int
	owner *[]api.ReviewSegment
}

func (p *passageView) composerPointer(msg tea.MouseMsg, painted composerHit) bool {
	mouse := msg.Mouse()
	extend := false
	switch event := msg.(type) {
	case tea.MouseClickMsg:
		p.composerDrag = false
		if event.Button != tea.MouseLeft || mouse.Mod != 0 || !image.Pt(mouse.X, mouse.Y).In(painted.area) {
			return false
		}
		if p.composerHit != painted || painted.owner != p.activeComposer().segments {
			return true
		}
		p.composerDrag = true
		p.collapseComposerSelection()
		p.browser.selectField(nil)
		p.clearSelection()
		p.focus = passageEditor
		if p.child != nil {
			p.child.field = childQuestion
		}
	case tea.MouseMotionMsg, tea.MouseReleaseMsg:
		if !p.composerDrag || mouse.Button != tea.MouseLeft {
			return false
		}
		if _, released := msg.(tea.MouseReleaseMsg); released {
			p.composerDrag = false
		}
		if p.composerHit.owner != painted.owner || painted.owner != p.activeComposer().segments || p.composerHit.area.Empty() || mouse.Mod != 0 {
			p.composerDrag = false
			return true
		}
		painted, extend = p.composerHit, true
	default:
		return false
	}
	e := p.activeComposer()
	doc, at := e.state()
	layout := p.composerMotionLayout()
	row := max(0, min(mouse.Y-painted.area.Min.Y, painted.area.Dy()-1)) + painted.top
	column := max(0, min(mouse.X-painted.area.Min.X, painted.area.Dx()))
	m, result := e.field.memory.Press(doc, at, layout, textedit.Cell{Row: row, Col: column}, extend)
	p.composerResult(e, doc, m, result)
	return true
}
