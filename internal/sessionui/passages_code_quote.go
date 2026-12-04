package sessionui

import (
	"cmp"
	"errors"
	"reflect"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// codeQuoteProblem explains why the open reader cannot add lines. A raw checkout
// names no conversation, so only this view's bound managed composer may receive
// them; the reader never chooses a target on its own.
func (p *passageView) codeQuoteProblem() string {
	switch {
	case p.child != nil:
		return "close the side question to add lines"
	case p.latest.Target == nil || !p.workCurrent || !p.candidatePage() || !api.ValidUUID(p.latest.Epoch) ||
		p.localUnavailable || !p.note && p.latest.Editor == nil:
		return "no message draft is open for these lines"
	}
	return ""
}

// codeComposer names the composer that typing would reach now. It is called
// only where codeQuoteProblem found one.
func (p *passageView) codeComposer() codeComposer {
	draft, caret := p.editorText()
	c := codeComposer{target: *p.latest.Target, epoch: p.latest.Epoch, caret: *caret, note: p.note, followUp: draft == &p.local.FollowUp}
	if !p.note {
		c.editor, c.revision = p.latest.Editor.ID, p.latest.Editor.Revision
	}
	return c
}

// paintCodeQuotes tells the reader what the host can do with its lines and
// marks the chips whose source it shows: the one whose current lines it was
// opened for, then the unsent ones in this conversation's composers.
func (p *passageView) paintCodeQuotes() {
	m := p.diff
	m.quoteOffer = ""
	if p.codeQuoteProblem() == "" {
		m.quoteOffer = p.codeComposer().name()
	}
	if m.saved != nil {
		return
	}
	m.marks = nil
	if m.parent != nil && m.parent.saved != nil {
		m.mark(m.parent.saved, "unchanged since saved")
	}
	for _, segment := range slices.Concat(p.local.Draft, p.local.FollowUp, p.local.Note) {
		if segment.ReviewComment != nil {
			m.mark(segment.ReviewComment, "added")
		}
	}
}

func (p *passageView) startCodeQuote() {
	m := p.diff
	if problem := p.codeQuoteProblem(); problem != "" {
		m.notice = problem
		return
	}
	m.startQuote(p.codeComposer(), p.keptCodeNote)
	if m.quote != nil {
		draft, _ := p.editorText()
		m.quote.draft = slices.Clone(*draft)
		p.keptCodeNote = ""
	}
}

// staleSource reports a refusal that means the source moved on from what was read.
func staleSource(err error) bool {
	var failure *fleetclient.Failure
	return errors.As(err, &failure) && (failure.Code == "ReviewStale" || failure.Code == "ReviewWindowExpired" || failure.Code == "CheckoutRowChanged")
}

// acceptCodeQuote inserts the verified chip through the ordinary draft edit.
// A stale selection or a changed draft keeps the lines' note in the reader.
func (p *passageView) acceptCodeQuote(r codeQuoteResult) tea.Cmd {
	m := p.diff
	if m == nil || r.view != m {
		return nil
	}
	if m.saved != nil {
		p.showCurrentLines(r)
		return nil
	}
	if m.quote == nil || m.quote.sent != r.request.CodeQuote {
		return nil
	}
	q, sent, chip := m.quote, r.request.CodeQuote, r.page.ReviewComment
	q.sent = nil
	const kept = " · note kept"
	switch {
	case staleSource(r.err),
		r.err == nil && (chip != nil && chip.Revision != sent.Revision || r.page.CodeRevision != "" && r.page.CodeRevision != sent.Revision):
		q.noting = false
		return m.fetch(m.cursor)
	case r.err != nil:
		m.notice = reviewError(r.err) + kept
		return nil
	case chip == nil || !m.verifiedQuote(*chip, r.request):
		m.notice = "the source did not verify these lines" + kept
		return nil
	}
	if problem := p.codeQuoteProblem(); problem != "" {
		m.notice = problem + kept
		return nil
	}
	draft, caret := p.editorText()
	if p.codeComposer() != q.composer || !slices.EqualFunc(*draft, q.draft, passageSameSegment) {
		// Another draft is open now. Only a new, explicit start may choose it.
		p.keptCodeNote, m.quote = q.text, nil
		m.notice = "the message draft changed · a adds lines to the open " + p.codeComposer().name() + kept
		return nil
	}
	edit, inserted := p.replaceEditor(*caret, *caret, []api.ReviewSegment{{ReviewComment: chip}})
	if !inserted {
		m.notice = cmp.Or(p.notice, "the draft refused these lines") + kept
		return nil
	}
	m.quote = nil
	m.notice = "added to " + q.composer.name() + " · " + displaytext.SingleLine(chip.Label())
	return edit
}

// quoteNearCaret returns the quote chip before the composer caret, else the first one.
func (p *passageView) quoteNearCaret() *api.ReviewComment {
	segments, caret := p.editorText()
	var found *api.ReviewComment
	at := 0
	for _, segment := range *segments {
		if chip := segment.ReviewComment; chip != nil && (found == nil || at < *caret) {
			found = chip
		}
		at += passageSegmentSize(segment)
	}
	return found
}

// openCodeQuote reopens a chip's saved copy. It reads no source: the chip holds
// its lines, so a changed, renamed or deleted file shows the same excerpt.
func (p *passageView) openCodeQuote(chip api.ReviewComment) {
	last, _ := codeLine(chip.Excerpt, len(chip.Excerpt))
	p.diff = &checkoutDiff{ground: p.ground, ctx: p.ctx, client: p.client, ref: p.ref, request: api.ReviewPageRequest{Kind: "code-quote"},
		book:  capturedPage(api.ReviewPage{Blocks: []api.ReviewBlock{{ID: chip.ID, Source: chip.Source, VisibleText: chip.Excerpt}}}),
		width: p.width, height: p.height, saved: &chip,
		marks: []codeMark{{id: chip.ID, end: bookPos{0, last}, label: "note", note: chip.Comment}}}
}

// openCurrentLines asks the read a chip names for its lines as they are now.
// The chip carries that read, so this device keeps nothing about it and a chip
// captured on another one opens the same way. Only the pane, and for a
// conversation's own readers its epoch, come from the viewer.
func (p *passageView) openCurrentLines() tea.Cmd {
	m := p.diff
	chip, origin := m.saved, m.saved.Source.Code
	if origin == nil || m.loading {
		return nil
	}
	capability := map[string]string{"workspace-file": api.ReviewWorkspaceFileCapability, "workspace-diff": "workspace-diff", "edits": "edits"}[origin.Reader]
	if capability != "" && (!p.canReadDiff(capability) || origin.WorkspaceCWD != "" && origin.WorkspaceCWD != p.latest.WorkspaceCWD) {
		m.notice = "its source is not open in this conversation · this is the saved copy"
		return nil
	}
	request := origin.Request(pageRequest(p.ref, "", nil, "").Target, p.latest.Epoch, p.latest.Conversation)
	request.CodeQuote = &api.ReviewCodeQuote{ID: chip.ID, Revision: chip.Revision, Start: origin.Start, End: origin.End, Comment: chip.Comment, Open: true}
	m.loading, m.notice = true, "reading current lines…"
	return m.ask(request)
}

// showCurrentLines opens the rows the source returned only when it verified the
// very chip that was saved and those rows hold its lines. Anything else leaves
// the saved copy on screen and says why.
func (p *passageView) showCurrentLines(r codeQuoteResult) {
	saved := r.view
	request := r.request
	request.CodeQuote = nil
	live := &checkoutDiff{ground: p.ground, ctx: p.ctx, client: p.client, ref: p.ref, request: request, cursor: request.Cursor,
		book: capturedPage(r.page), width: p.width, height: p.height, parent: saved}
	if r.err == nil && reflect.DeepEqual(r.page.ReviewComment, saved.saved) {
		live.mark(saved.saved, "")
	}
	saved.loading = false
	switch {
	case staleSource(r.err):
		saved.notice = "the source changed after these lines were saved"
	case r.err != nil:
		saved.notice = reviewError(r.err)
	case len(live.marks) == 0:
		saved.notice = "the source did not verify the saved lines"
	default:
		if request.Epoch != "" {
			live.workspace, live.editor = p.latest.WorkspaceCWD, slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceEditorCapability)
		}
		p.diff, saved.notice = live, ""
		return
	}
	saved.notice += " · this is the saved copy"
}
