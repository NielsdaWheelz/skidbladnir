package sessionui

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

// codeQuoteProblem explains why the open reader cannot add lines. A raw checkout
// names no conversation, so only this view's bound managed composer may receive
// them; the reader never chooses a target on its own.
func (p *passageView) codeQuoteProblem() string {
	switch {
	case p.child != nil:
		return "close the side question to add lines"
	case p.latest.Target == nil || !p.workScope(*p.latest.Target, p.latest.Epoch) || !p.candidatePage() || !api.ValidUUID(p.latest.Epoch) ||
		p.localUnavailable || !p.note && p.latest.Editor == nil:
		return "no message draft is open for these lines"
	case p.diff == nil || p.latest.WorkspaceCWD != p.diff.workspace:
		return "the checkout changed · reopen these lines"
	}
	return ""
}

// codeComposer names the composer that typing would reach now. It is called
// only where codeQuoteProblem found one.
func (p *passageView) codeComposer() codeComposer {
	draft, caret := p.editorText()
	c := codeComposer{target: *p.latest.Target, epoch: p.latest.Epoch, caret: *caret, note: p.note, draft: draft}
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
		m.windowStatus().fail(problem)
		return
	}
	m.startQuote(p.codeComposer(), p.keptCodeNote)
	if m.quote != nil {
		draft, _ := p.editorText()
		m.quote.draft = slices.Clone(*draft)
		p.keptCodeNote = ""
	}
}

func (p *passageView) askCodeQuote() {
	m := p.diff
	q := m.quote
	selection, lines, problem := m.quoteSelection()
	if problem != "" {
		p.fail(problem)
		return
	}
	stamp := m.readStamp()
	// Normalize the exact source before editing the note. The real note is only
	// supplied by the text slot at admission.
	selection.Comment = "quote"
	expected, err := review.CaptureCode(m.book.page, stamp.request, selection)
	if err != nil {
		p.fail(reviewError(err))
		return
	}
	lo, hi := q.lines()
	word := "lines"
	if lines == 1 {
		word = "line"
	}
	path := expected.Path
	if expected.Start.Side == "old" && expected.OldPath != "" {
		path = expected.OldPath
	}
	subject := fmt.Sprintf("%d %s of %s", lines, word, path)
	p.askInBar(&question{verb: "quote", slot: &slot{kind: textSlot, input: q.note, placeholder: "note"},
		check: func(*model) barFacts {
			if a, b := q.lines(); !m.displays(stamp) || m.loading || m.quote != q || q.sent != nil || a != lo || b != hi {
				return barFacts{ended: statusFailure{"the source changed · select the lines again"}}
			}
			if !p.codeQuoteComposerCurrent(q) {
				return barFacts{ended: statusFailure{"the message draft changed · select the lines again"}}
			}
			facts := barFacts{subject: subject, grant: selection.ID,
				evidence: []string{expected.Label() + " · " + q.composer.name()}}
			if strings.TrimSpace(q.note.text()) == "" {
				facts.why = "write a note for these lines"
			}
			return facts
		},
		perform: func(*model) tea.Cmd {
			expected.Comment, selection.Comment = q.note.text(), q.note.text()
			q.sent = &codeQuoteAdmission{&selection, expected, stamp}
			request := stamp.request
			request.CodeQuote = &selection
			return m.ask(request)
		}})
}

func (p *passageView) codeQuoteComposerCurrent(q *codeQuote) bool {
	if p.codeQuoteProblem() != "" || p.codeComposer() != q.composer {
		return false
	}
	draft, _ := p.editorText()
	return slices.EqualFunc(*draft, q.draft, textedit.SameSegment)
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
	if m.quote == nil || m.quote.sent == nil || m.quote.sent.request != r.request.CodeQuote {
		return nil
	}
	q, admission, chip := m.quote, m.quote.sent, r.page.ReviewComment
	q.sent = nil
	sent := admission.request
	const kept = " · note kept"
	switch {
	case !m.displays(admission.source):
		p.fail("the source changed · select the lines again" + kept)
		return nil
	case staleSource(r.err),
		r.err == nil && (chip != nil && chip.Revision != sent.Revision || r.page.CodeRevision != "" && r.page.CodeRevision != sent.Revision):
		return m.fetch(m.cursor)
	case r.err != nil:
		p.fail(reviewError(r.err) + kept)
		return nil
	case !reflect.DeepEqual(chip, &admission.expected):
		p.fail("the source did not verify these lines" + kept)
		return nil
	}
	if !p.codeQuoteComposerCurrent(q) {
		// Another draft is open now. Only a new, explicit start may choose it.
		p.keptCodeNote, m.quote = q.note.text(), nil
		p.fail("the message draft changed · select the lines again" + kept)
		return nil
	}
	_, caret := p.editorText()
	edit, inserted := p.replaceEditor(*caret, *caret, []api.ReviewSegment{{ReviewComment: chip}})
	if !inserted {
		refusal, _ := p.resultText()
		p.fail(cmp.Or(refusal, "the draft refused these lines") + kept)
		return nil
	}
	m.quote = nil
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
		at += textedit.SegmentSize(segment)
	}
	return found
}

// openCodeQuote reopens a chip's saved copy. It reads no source: the chip holds
// its lines, so a changed, renamed or deleted file shows the same excerpt.
func (p *passageView) openCodeQuote(chip api.ReviewComment) {
	last, _ := codeLine(chip.Excerpt, len(chip.Excerpt))
	p.diff = &checkoutDiff{owner: p, ground: p.ground, ctx: p.ctx, client: p.client, ref: p.ref, request: api.ReviewPageRequest{Kind: "code-quote"},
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
		m.windowStatus().fail("its source is not open in this conversation · this is the saved copy")
		return nil
	}
	request := origin.Request(pageRequest(p.ref, "", nil, "").Target, p.latest.Epoch, p.latest.Conversation)
	request.CodeQuote = &api.ReviewCodeQuote{ID: chip.ID, Revision: chip.Revision, Start: origin.Start, End: origin.End, Comment: chip.Comment, Open: true}
	m.loading = true
	m.windowStatus().begin()
	return m.ask(request)
}

// showCurrentLines opens the rows the source returned only when it verified the
// very chip that was saved and those rows hold its lines. Anything else leaves
// the saved copy on screen and says why.
func (p *passageView) showCurrentLines(r codeQuoteResult) {
	saved := r.view
	request := r.request
	request.CodeQuote = nil
	live := &checkoutDiff{owner: p, ground: p.ground, ctx: p.ctx, client: p.client, ref: p.ref, request: request, cursor: request.Cursor,
		book: capturedPage(r.page), width: p.width, height: p.height, parent: saved}
	if r.err == nil && reflect.DeepEqual(r.page.ReviewComment, saved.saved) {
		live.mark(saved.saved, "")
	}
	saved.loading = false
	switch {
	case staleSource(r.err):
		p.fail("the source changed after these lines were saved" + " · this is the saved copy")
	case r.err != nil:
		p.fail(reviewError(r.err) + " · this is the saved copy")
	case len(live.marks) == 0:
		p.fail("the source did not verify the saved lines" + " · this is the saved copy")
	default:
		if request.Epoch != "" {
			live.workspace = p.latest.WorkspaceCWD
		}
		p.diff = live
		return
	}

}
