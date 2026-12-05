package sessionui

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type passageThreadPicker struct {
	pulls        *api.ThreadPullRequests
	pullStart    int
	watchPull    string
	history      *pullCommentHistory
	typedPull    bool
	queue        *passageWorkConfirmation
	target       api.ReviewTarget
	note         bool
	recalledFrom string
	epoch        string
	query        string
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
	if !p.canReferenceThreads() {
		return nil
	}
	if p.localUnavailable || p.local.Delivery != nil || p.sending || !p.note && (p.editorPending() || p.local.WaitRevision != 0) {
		p.notice = "thread references unavailable for this draft"
		return nil
	}
	p.sendAfterEdit = nil
	p.threadPicker = &passageThreadPicker{target: *p.latest.Target, epoch: p.latest.Epoch, note: p.note, environment: p.latest.EnvironmentID}
	if source := p.recalledMainInput(p.note); source != nil {
		p.threadPicker.recalledFrom = source.ActionID
	}
	return p.searchThreadPicker()
}

func (p *passageView) searchThreadPicker() tea.Cmd {
	picker := p.threadPicker
	query := picker.query
	picker.loading = true
	p.notice = ""
	if picker.pulls != nil {
		return p.queryPullPicker(picker, "", "", "")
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
	if picker.pulls != nil && event.query != picker.query {
		return
	}
	if !p.threadPickerCurrent() {
		p.threadPicker = nil
		p.notice = "conversation changed · reopen thread references"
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
		p.notice = reviewError(event.err)
		return
	}
	if event.pulls != nil {
		picker.pulls, picker.row, picker.loaded = event.pulls, 0, event.query
		p.notice = ""
		if event.pulls.Unavailable {
			p.notice = "some pull requests could not be refreshed"
		}
		return
	}
	picker.threads, picker.row, picker.loaded = event.threads.Threads, 0, event.query
	if n := len(event.threads.UnavailableEnvironmentIDs); n != 0 {
		p.notice = fmt.Sprintf("%d linked environments unavailable", n)
	}
}

func (p *passageView) threadPickerText(text string) {
	picker := p.threadPicker
	if len(picker.query)+len(text) <= 256 && utf8.ValidString(text) && !strings.ContainsFunc(text, displaytext.IsControl) {
		picker.query += text
	}
}

func (p *passageView) threadPickerKey(key tea.KeyPressMsg) tea.Cmd {
	picker := p.threadPicker
	if picker.pulls != nil {
		return p.pullPickerKey(key)
	}
	switch key.String() {
	case "esc", "ctrl+c":
		p.threadPicker = nil
		p.notice = ""
	case "up":
		picker.row = max(0, picker.row-1)
	case "down":
		picker.row = max(0, min(picker.row+1, len(picker.threads)-1))
	case "backspace":
		_, n := utf8.DecodeLastRuneInString(picker.query)
		picker.query = picker.query[:len(picker.query)-n]
	case "enter":
		if !p.threadPickerCurrent() {
			p.threadPicker = nil
			p.notice = "conversation changed · reopen thread references"
			return nil
		}
		if picker.loading {
			return nil
		}
		if picker.query != picker.loaded {
			return p.searchThreadPicker()
		}
		if len(picker.threads) == 0 {
			return nil
		}
		row := picker.threads[picker.row]
		reference := row.WithContext(newUUID())
		if confirm := picker.queue; confirm != nil {
			text := confirm.form.values["text"]
			used := matchingThreadReferences([]api.ReviewSegment{{Text: &text}}, confirm.queue.refs)
			if len(used) >= 64 || row.EnvironmentID == picker.environment && row.ThreadID == picker.target.Thread ||
				slices.ContainsFunc(used, func(ref api.ReviewThreadReference) bool {
					return ref.EnvironmentID == row.EnvironmentID && ref.ThreadID == row.ThreadID
				}) {
				p.notice = "thread reference unavailable or limit reached"
				return nil
			}
			confirm.form.field = 0
			confirm.form.caret = len(text)
			confirm.form.insert(confirm.inputOffer(), " "+fleetclient.ThreadReferenceLink(reference)+" ")
			if confirm.form.problem == "" {
				confirm.queue.refs = append(used, reference)
			}
			p.threadPicker = nil
			return nil
		}
		segments, caret := p.editorText()
		slot := p.threadReferences(picker.note)
		current := matchingThreadReferences(*segments, *slot)
		if len(current) >= 64 || row.EnvironmentID == picker.environment && row.ThreadID == picker.target.Thread {
			p.notice = "thread reference unavailable or limit reached"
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
		p.notice = ""
		return cmd
	default:
		p.threadPickerText(key.Key().Text)
	}
	return nil
}

func (p *passageView) paintThreadPicker(stage func(int, string)) {
	picker := p.threadPicker
	if picker.pulls != nil {
		p.paintPullPicker(stage)
		return
	}
	stage(2, "conversation reference")
	stage(3, "search conversations  "+displaytext.SingleLine(picker.query))
	count := max(1, p.height-7)
	start := min(max(0, picker.row-count+1), len(picker.threads))
	for i, row := range picker.threads[start:min(start+count, len(picker.threads))] {
		focus := " "
		if start+i == picker.row {
			focus = ">"
		}
		stage(4+i, fmt.Sprintf("%s %s · %s · %s", focus, displaytext.SingleLine(row.Title),
			displaytext.SingleLine(row.EnvironmentID), displaytext.SingleLine(row.ThreadID)))
	}
	stage(p.height-2, "enter searches or selects · esc closes")
	if picker.loading {
		stage(p.height-1, "reading threads…")
	} else {
		stage(p.height-1, p.notice)
	}
}
