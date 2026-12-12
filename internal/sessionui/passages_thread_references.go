package sessionui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type passageThreadPicker struct {
	pulls        *api.ThreadPullRequests
	pullStart    int
	history      *pullCommentHistory
	typedPull    bool
	queue        *passageWorkConfirmation
	target       api.ReviewTarget
	note         bool
	recalledFrom string
	epoch        string
	query        field
	loaded       string
	loading      bool
	threads      []api.ReviewThreadRef
	environment  string
	row          int
}

type passageThreadResponse struct {
	history   *pullCommentHistory
	selection *api.PullWatchSelection
	pulls     *api.ThreadPullRequests
	view      *passageView
	picker    *passageThreadPicker
	query     string
	threads   fleetclient.ThreadReferences
	err       error

	pullAddress string
}

func (p *passageView) editorPending() bool {
	editor := p.latest.Editor
	return editor == nil || editor.PendingClaimed || editor.Pending != ""
}

func (p *passageView) canReferenceThreads() bool {
	return p.workCurrent && p.latest.Target != nil && api.ValidUUID(p.latest.Epoch) && api.ValidConversationID(p.latest.EnvironmentID) &&
		slices.Contains(p.latest.Capabilities, api.ManagedSessionProtocol) &&
		slices.Contains(p.latest.Capabilities, api.ReviewThreadReferencesCapability)
}

func matchingThreadReferences(segments []api.ReviewSegment, refs []api.ReviewThreadReference) []api.ReviewThreadReference {
	var matched []api.ReviewThreadReference
	for _, ref := range refs {
		if slices.ContainsFunc(matched, func(record api.ReviewThreadReference) bool { return record.ContextID == ref.ContextID }) {
			continue
		}
		token := "](skid-context://v1/thread/" + ref.ContextID + ")"
		if slices.ContainsFunc(segments, func(segment api.ReviewSegment) bool {
			return segment.Text != nil && strings.Contains(*segment.Text, token)
		}) {
			matched = append(matched, ref)
		}
	}
	return matched
}

func (p *passageView) threadReferences(note bool) *[]api.ReviewThreadReference {
	if note {
		return &p.local.NoteThreads
	}
	return &p.local.MainThreads
}

func (p *passageView) recalledMainInput(note bool) *api.ReviewRecalledInput {
	if note || p.latest.Editor == nil {
		return nil
	}
	return p.latest.Editor.RecalledInput
}

func (p *passageView) openThreadPicker() tea.Cmd {
	p.browser.status.begin()
	if !p.canReferenceThreads() {
		return nil
	}
	if p.localUnavailable || p.local.Delivery != nil || p.sending || !p.note && (p.editorPending() || p.local.WaitRevision != 0) {
		p.fail("thread references unavailable for this draft")
		return nil
	}
	p.sendAfterEdit = nil
	p.threadPicker = &passageThreadPicker{target: *p.latest.Target, epoch: p.latest.Epoch, note: p.note, environment: p.latest.EnvironmentID, query: readerQuery("", 256)}
	if source := p.recalledMainInput(p.note); source != nil {
		p.threadPicker.recalledFrom = source.ActionID
	}
	return p.searchThreadPicker()
}

func (p *passageView) searchThreadPicker() tea.Cmd {
	picker := p.threadPicker
	query := picker.query.text()
	picker.loading = true

	if picker.pulls != nil {
		return p.queryPullPicker(picker, api.ReviewPullRequestQuery{})
	}
	return func() tea.Msg {
		page, err := p.client.ReviewThreadReferences(p.ctx, picker.target, picker.epoch, query)
		return passageThreadResponse{view: p, picker: picker, query: query, threads: page, err: err}
	}
}

func (p *passageView) threadPickerCurrent() bool {
	picker := p.threadPicker
	if picker != nil && picker.queue != nil {
		return p.queueFormCurrent(picker.queue) && p.canReferenceThreads()
	}
	sourceID := ""
	if source := p.recalledMainInput(p.note); source != nil {
		sourceID = source.ActionID
	}
	return picker != nil && picker.note == p.note && picker.recalledFrom == sourceID &&
		(p.note || !p.editorPending() && p.local.WaitRevision == 0) && p.canReferenceThreads() && *p.latest.Target == picker.target &&
		p.latest.Epoch == picker.epoch && p.child == nil &&
		p.local.Delivery == nil && !p.sending && picker.environment == p.latest.EnvironmentID
}

func (p *passageView) receiveThreadPicker(event passageThreadResponse) {
	picker := p.threadPicker
	if picker != event.picker {
		return
	}
	if picker.pulls != nil && event.query != picker.query.text() {
		return
	}
	if !p.threadPickerCurrent() {
		p.threadPicker = nil
		p.fail("conversation changed · reopen thread references")
		return
	}
	if event.history != nil {
		if picker.history == event.history {
			p.receivePullHistory(event)
		}
		return
	}
	picker.loading = false
	if event.err != nil {
		p.fail(reviewError(event.err))
		return
	}
	if event.pulls != nil {
		picker.pulls, picker.row, picker.loaded = event.pulls, 0, event.query
		if event.pullAddress != "" {
			for i, row := range pullChoices(picker.pulls, picker.loaded) {
				if strings.EqualFold(row.URL, event.pullAddress) {
					picker.row = i
					break
				}
			}
		}
		if event.pulls.Unavailable {
			p.fail("some pull requests could not be refreshed")
		}
		return
	}
	picker.threads, picker.row, picker.loaded = event.threads.Threads, 0, event.query
	if n := len(event.threads.UnavailableEnvironmentIDs); n != 0 {
		p.fail(fmt.Sprintf("%d linked environments unavailable", n))
	}
}

func (p *passageView) threadPickerKey(key tea.KeyPressMsg) tea.Cmd {
	picker := p.threadPicker
	if picker.pulls != nil {
		return p.pullPickerKey(key)
	}
	if input := picker.query.key(tea.Key(key)); input.handled {
		return p.browser.fieldEffect(&picker.query, input)
	}
	switch key.String() {
	case "esc", "ctrl+c":
		p.threadPicker = nil

	case "up":
		picker.row = max(0, picker.row-1)
	case "down":
		picker.row = max(0, min(picker.row+1, len(picker.threads)-1))
	case "enter":
		if !p.threadPickerCurrent() {
			p.threadPicker = nil
			p.fail("conversation changed · reopen thread references")
			return nil
		}
		if picker.loading {
			return nil
		}
		if picker.query.text() != picker.loaded {
			return p.searchThreadPicker()
		}
		if len(picker.threads) == 0 {
			return nil
		}
		row := picker.threads[picker.row]
		reference := row.WithContext(newUUID())
		if confirm := picker.queue; confirm != nil {
			text := confirm.form.text("text")
			used := matchingThreadReferences([]api.ReviewSegment{{Text: &text}}, confirm.queue.refs)
			if len(used) >= 64 || row.EnvironmentID == picker.environment && row.ThreadID == picker.target.Thread ||
				slices.ContainsFunc(used, func(ref api.ReviewThreadReference) bool {
					return ref.EnvironmentID == row.EnvironmentID && ref.ThreadID == row.ThreadID
				}) {
				p.fail("thread reference unavailable or limit reached")
				return nil
			}
			confirm.form.field = 0
			offer := confirm.inputOffer()
			editor := &confirm.form.currentTextSlot(offer).input
			editor.at.Caret, editor.at.Anchor, editor.at.End = len(editor.doc), len(editor.doc), false
			if confirm.form.insert(offer, " "+fleetclient.ThreadReferenceLink(reference)+" ") {
				confirm.queue.refs = append(used, reference)
			}
			p.threadPicker = nil
			return nil
		}
		segments, caret := p.editorText()
		slot := p.threadReferences(picker.note)
		current := matchingThreadReferences(*segments, *slot)
		if len(current) >= 64 || row.EnvironmentID == picker.environment && row.ThreadID == picker.target.Thread {
			p.fail("thread reference unavailable or limit reached")
			return nil
		}
		previous := *slot
		*slot = append(current, reference)
		link := fleetclient.ThreadReferenceLink(reference) + " "
		if *caret > 0 {
			link = " " + link
		}
		cmd := p.insertText(link)
		if len(matchingThreadReferences(*segments, []api.ReviewThreadReference{reference})) == 0 {
			*slot = previous
			return nil
		}
		p.threadPicker = nil

		return cmd
	}
	return nil
}

func (p *passageView) threadReferencePage() pageContent {
	picker := p.threadPicker
	page := pageContent{
		title: "conversation reference",
		lead:  readerPageField("search conversations  ", &picker.query, p.textW, true),
	}
	if picker.loading {
		page.empty = "reading conversations…"
	} else {
		page.empty = "no matching conversations"
	}
	for _, row := range picker.threads {
		page.rows = append(page.rows, line{{text: fmt.Sprintf("%s · %s · %s", displaytext.SingleLine(row.Title),
			displaytext.SingleLine(row.EnvironmentID), displaytext.SingleLine(row.ThreadID))}})
	}
	return page
}
