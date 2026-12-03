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

func (p *passageView) queryPullPicker(picker *passageThreadPicker, op, address, until string) tea.Cmd {
	req := api.ReviewPullRequestQuery{Target: picker.target, Epoch: picker.epoch, Query: picker.query, Until: until}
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
	if utf8.RuneCountInString(query) > 2048 {
		p.threadPicker = nil
		return edit
	}
	picker.query = query
	return tea.Batch(edit, p.searchThreadPicker())
}

// Missing metadata leaves an address that can still be unlinked or watched.
func pullChoices(page *api.ThreadPullRequests, query string) []api.ThreadPullRequestLink {
	rows := make([]api.ThreadPullRequestLink, 0, len(page.Matches)+len(page.Linked))
	for _, match := range page.Matches {
		rows = append(rows, api.ThreadPullRequestLink{URL: match.URL, Number: match.Number, Snapshot: &match})
	}
	for _, linked := range page.Linked {
		i := slices.IndexFunc(rows, func(row api.ThreadPullRequestLink) bool { return strings.EqualFold(row.URL, linked.URL) })
		if i >= 0 {
			rows[i].WatchUntil, rows[i].LastEvent, rows[i].ChecksPending = linked.WatchUntil, linked.LastEvent, linked.ChecksPending
			continue
		}
		if linked.Snapshot == nil && strings.Contains(strings.ToLower(linked.URL), strings.ToLower(strings.TrimPrefix(query, "#"))) {
			rows = append(rows, linked)
		}
	}
	return rows
}

func (p *passageView) pullPickerKey(key tea.KeyPressMsg) tea.Cmd {
	picker := p.threadPicker
	if selected := picker.remarkPull; selected != nil {
		if !p.threadPickerCurrent() || selected.LastEvent == nil {
			p.threadPicker = nil
			return nil
		}
		remarks := selected.LastEvent.Remarks
		switch key.String() {
		case "esc":
			picker.remarkPull = nil
		case "up":
			picker.remarkIndex = max(0, picker.remarkIndex-1)
		case "down":
			picker.remarkIndex = min(len(remarks)-1, picker.remarkIndex+1)
		case "enter":
			start, end, ok := p.pullRange(picker)
			if !ok || selected.Snapshot == nil || picker.remarkIndex < 0 || picker.remarkIndex >= len(remarks) {
				return nil
			}
			pr := *selected.Snapshot
			pr.Remark = &remarks[picker.remarkIndex]
			if !pr.Valid() {
				p.notice = "this review excerpt has no verified source"
				return nil
			}
			p.threadPicker = nil
			return p.changeEditor(start, end, []api.ReviewSegment{{PullRequest: &pr}, {Text: new(" ")}})
		}
		return nil
	}
	if address := picker.watchPull; address != "" {
		if !p.threadPickerCurrent() {
			p.threadPicker = nil
			return nil
		}
		switch key.String() {
		case "1", "2", "3":
			picker.watchPull = ""
			if key.String() == "3" {
				return p.queryPullPicker(picker, "unwatch", address, "")
			}
			until := "checks"
			if key.String() == "2" {
				until = "merged"
			}
			return p.queryPullPicker(picker, "watch", address, until)
		case "esc":
			picker.watchPull = ""
		}
		return nil
	}
	rows := pullChoices(picker.pulls, picker.query)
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
	case "enter", "ctrl+l", "ctrl+w", "ctrl+r":
		start, end, ok := p.pullRange(picker)
		if !ok {
			p.threadPicker = nil
			return nil
		}
		if picker.loading || picker.loaded != picker.query {
			return nil
		}
		if len(rows) == 0 {
			if _, n := api.GitHubPullRequest(picker.query); n != 0 && key.String() == "ctrl+l" {
				return p.queryPullPicker(picker, "link", picker.query, "")
			}
			return nil
		}
		choice := rows[picker.row]
		switch key.String() {
		case "ctrl+r":
			if choice.LastEvent != nil && len(choice.LastEvent.Remarks) > 0 {
				picker.remarkPull = &choice
				picker.remarkIndex = 0
			} else {
				p.notice = "no review excerpts for this pull request"
			}
			return nil
		case "ctrl+w":
			picker.watchPull = choice.URL
			return nil
		case "ctrl+l":
			op := "link"
			if slices.ContainsFunc(picker.pulls.Linked, func(link api.ThreadPullRequestLink) bool { return strings.EqualFold(link.URL, choice.URL) }) {
				op = "unlink"
			}
			return p.queryPullPicker(picker, op, choice.URL, "")
		}
		if choice.Snapshot == nil {
			p.notice = "details unavailable · the link is saved"
			return nil
		}
		p.threadPicker = nil
		return p.changeEditor(start, end, []api.ReviewSegment{{PullRequest: choice.Snapshot}, {Text: new(" ")}})
	}
	if text := key.Key().Text; text != "" {
		return p.editPullQuery(text, false)
	}
	return nil
}

func (p *passageView) paintPullPicker(stage func(int, string)) {
	picker := p.threadPicker
	if selected := picker.remarkPull; selected != nil && selected.LastEvent != nil {
		stage(2, "review activity")
		stage(3, displaytext.SingleLine(selected.URL))
		if i := picker.remarkIndex; i >= 0 && i < len(selected.LastEvent.Remarks) {
			r := selected.LastEvent.Remarks[i]
			stage(5, fmt.Sprintf("%d/%d · %s · %s", i+1, len(selected.LastEvent.Remarks), displaytext.SingleLine(r.Author), r.At))
			stage(6, displaytext.SingleLine(r.Excerpt))
			stage(7, displaytext.SingleLine(r.URL))
		}
		stage(p.height-2, "up/down choose · enter attaches excerpt · esc returns")
		return
	}
	if picker.watchPull != "" {
		stage(2, "watch pull request")
		stage(3, displaytext.SingleLine(picker.watchPull))
		stage(5, "1  until checks finish")
		stage(6, "2  until merged or closed")
		stage(7, "3  stop watching")
		stage(p.height-2, "esc returns")
		return
	}
	heading := "pull requests"
	if picker.pulls.Repository != "" {
		heading += " · " + displaytext.SingleLine(picker.pulls.Repository)
	}
	stage(2, heading)
	stage(3, "search  "+displaytext.SingleLine(picker.query))
	rows := pullChoices(picker.pulls, picker.query)
	count := max(1, p.height-7)
	start := min(max(0, picker.row-count+1), len(rows))
	for i, choice := range rows[start:min(start+count, len(rows))] {
		focus := " "
		if start+i == picker.row {
			focus = ">"
		}
		title, state := choice.URL, "details unavailable"
		if pr := choice.Snapshot; pr != nil {
			title, state = pr.Title, pr.State
			if pr.IsDraft && pr.State == "open" {
				state = "draft"
			}
		}
		if slices.Contains(picker.pulls.Saved, choice.URL) {
			state += " · saved"
		}
		if choice.WatchUntil != "" {
			state += " · watching " + choice.WatchUntil
		} else if slices.ContainsFunc(picker.pulls.Linked, func(link api.ThreadPullRequestLink) bool { return strings.EqualFold(link.URL, choice.URL) }) {
			state += " · linked"
		}
		stage(4+i, fmt.Sprintf("%s #%d · %s · %s", focus, choice.Number, displaytext.SingleLine(title), state))
	}
	controls := "enter attaches · ctrl+l link · ctrl+w watch · esc closes"
	if picker.row < len(rows) && rows[picker.row].LastEvent != nil && len(rows[picker.row].LastEvent.Remarks) > 0 {
		controls = "enter attaches · ctrl+r review activity · ctrl+w watch · ctrl+l link"
	}
	stage(p.height-2, controls)
	if picker.loading {
		stage(p.height-1, "reading pull requests…")
	} else {
		stage(p.height-1, p.notice)
	}
}
