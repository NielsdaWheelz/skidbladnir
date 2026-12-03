package sessionui

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

func (p *passageView) canPickPull() bool {
	return p.canReferenceThreads() && !p.localUnavailable && p.local.Delivery == nil && !p.sending && p.child == nil && (p.note || !p.editorPending() && p.local.WaitRevision == 0) && slices.Contains(p.latest.Capabilities, api.ReviewPullRequestsCapability)
}

func pullTriggerStart(segments []api.ReviewSegment, at int) bool {
	if at == 0 {
		return true
	}
	left, _ := passageSplit(segments, at)
	if len(left) == 0 || left[len(left)-1].Text == nil {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(*left[len(left)-1].Text)
	return unicode.IsSpace(r) || unicode.Is(unicode.Ps, r)
}

func (p *passageView) openPullPicker(typed bool) tea.Cmd {
	_, caret := p.editorText()
	picker := &passageThreadPicker{target: *p.latest.Target, epoch: p.latest.Epoch, note: p.note, environment: p.latest.EnvironmentID, pulls: &api.ThreadPullRequests{}, typedPull: typed, pullStart: *caret}
	if typed {
		picker.pullStart--
	}
	if prior := p.recalledMainInput(p.note); prior != nil {
		picker.recalledFrom = prior.ActionID
	}
	p.threadPicker = picker
	p.sendAfterEdit = nil
	return p.searchThreadPicker()
}

func (p *passageView) queryPullPicker(picker *passageThreadPicker, op, address string) tea.Cmd {
	req := api.ReviewPullRequestQuery{Target: picker.target, Epoch: picker.epoch, Query: picker.query}
	if op != "" {
		req.Operation, req.Reference, req.ID = op, address, newUUID()
	}
	previous := *picker.pulls
	picker.loading = true
	return func() tea.Msg {
		out, err := p.client.ReviewPullRequests(p.ctx, req)
		if err == nil && op != "" {
			refreshed, readErr := p.client.ReviewPullRequests(p.ctx, api.ReviewPullRequestQuery{Target: req.Target, Epoch: req.Epoch, Query: req.Query})
			if readErr == nil {
				out = refreshed
			} else {
				out.Repository, out.Matches, out.Unavailable = previous.Repository, previous.Matches, true
			}
		}
		return passageThreadResponse{view: p, picker: picker, query: req.Query, pulls: &out, err: err}
	}
}

func (p *passageView) pullRange(picker *passageThreadPicker) (int, int, bool) {
	segments, caret := p.editorText()
	if !p.threadPickerCurrent() {
		return 0, 0, false
	}
	if !picker.typedPull {
		return *caret, *caret, true
	}
	start := picker.pullStart
	if start < 0 || start >= *caret {
		return 0, 0, false
	}
	_, right := passageSplit(*segments, start)
	typed, _ := passageSplit(right, *caret-start)
	if len(typed) != 1 || typed[0].Text == nil || *typed[0].Text != "#"+picker.query {
		return 0, 0, false
	}
	return start, *caret, true
}

func (p *passageView) editPullQuery(text string, back bool) tea.Cmd {
	picker := p.threadPicker
	start, end, ok := p.pullRange(picker)
	if !ok {
		p.threadPicker = nil
		return nil
	}
	query := picker.query
	if back {
		if query == "" {
			p.threadPicker = nil
			if picker.typedPull {
				return p.changeEditor(start, end, nil)
			}
			return nil
		}
		_, n := utf8.DecodeLastRuneInString(query)
		query = query[:len(query)-n]
	} else {
		query += text
	}
	var edit tea.Cmd
	if picker.typedPull {
		var applied bool
		edit, applied = p.replaceEditor(start, end, []api.ReviewSegment{{Text: new("#" + query)}})
		if !applied {
			p.threadPicker = nil
			return edit
		}
		if strings.ContainsFunc(query, func(r rune) bool { return !(unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' || r == '-') }) {
			p.threadPicker = nil
			return edit
		}
	}
	if utf8.RuneCountInString(query) > 200 {
		p.threadPicker = nil
		return edit
	}
	picker.query = query
	return tea.Batch(edit, p.searchThreadPicker())
}

func (p *passageView) pullPickerKey(key tea.KeyPressMsg) tea.Cmd {
	picker := p.threadPicker
	rows := picker.pulls.Matches
	switch key.String() {
	case "esc", "alt+#":
		p.threadPicker = nil
		return nil
	case "up":
		picker.row = max(0, picker.row-1)
		return nil
	case "down":
		picker.row = min(max(0, len(rows)-1), picker.row+1)
		return nil
	case "backspace":
		return p.editPullQuery("", true)
	case "enter", "ctrl+l":
		start, end, ok := p.pullRange(picker)
		if !ok {
			p.threadPicker = nil
			return nil
		}
		if picker.loading || picker.loaded != picker.query || len(rows) == 0 {
			return nil
		}
		pr := rows[picker.row]
		if key.String() == "ctrl+l" {
			op := "link"
			if slices.ContainsFunc(picker.pulls.Linked, func(row api.PullRequestContext) bool { return strings.EqualFold(row.URL, pr.URL) }) {
				op = "unlink"
			}
			return p.queryPullPicker(picker, op, pr.URL)
		}
		p.threadPicker = nil
		return p.changeEditor(start, end, []api.ReviewSegment{{PullRequest: &pr}, {Text: new(" ")}})
	}
	if text := key.Key().Text; text != "" {
		return p.editPullQuery(text, false)
	}
	return nil
}

func (p *passageView) paintPullPicker(stage func(int, string)) {
	picker := p.threadPicker
	heading := "pull requests"
	if picker.pulls.Repository != "" {
		heading += " · " + displaytext.SingleLine(picker.pulls.Repository)
	}
	stage(2, heading)
	stage(3, "search  "+displaytext.SingleLine(picker.query))
	count := max(1, p.height-7)
	rows := picker.pulls.Matches
	start := min(max(0, picker.row-count+1), len(rows))
	for i, pr := range rows[start:min(start+count, len(rows))] {
		focus := " "
		if start+i == picker.row {
			focus = ">"
		}
		linked := ""
		if slices.ContainsFunc(picker.pulls.Linked, func(row api.PullRequestContext) bool { return strings.EqualFold(row.URL, pr.URL) }) {
			linked = " · linked"
		}
		state := pr.State
		if pr.IsDraft && state == "open" {
			state = "draft"
		}
		if slices.Contains(picker.pulls.Saved, pr.URL) {
			state += " · saved"
		}
		stage(4+i, fmt.Sprintf("%s #%d · %s · %s%s", focus, pr.Number, displaytext.SingleLine(pr.Title), state, linked))
	}
	stage(p.height-2, "enter attaches · ctrl+l links or unlinks · esc closes")
	if picker.loading {
		stage(p.height-1, "reading pull requests…")
	} else {
		stage(p.height-1, p.notice)
	}
}
