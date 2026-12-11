package sessionui

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
	"github.com/charmbracelet/x/ansi"
	"github.com/clipperhouse/uax29/v2/graphemes"
)

func (p *passageView) canPickPull() bool {
	return p.canReferenceThreads() && !p.localUnavailable && p.local.Delivery == nil && !p.sending && p.child == nil && (p.note || !p.editorPending() && p.local.WaitRevision == 0) && slices.Contains(p.latest.Capabilities, api.ReviewPullRequestsCapability)
}

func pullTriggerStart(segments []api.ReviewSegment, at int) bool {
	if at == 0 {
		return true
	}
	left, _ := textedit.SplitSegments(segments, at)
	if len(left) == 0 || left[len(left)-1].Text == nil {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(*left[len(left)-1].Text)
	return unicode.IsSpace(r) || unicode.Is(unicode.Ps, r)
}

func (p *passageView) openPullPicker(typed bool, query string) tea.Cmd {
	_, caret := p.editorText()
	picker := &passageThreadPicker{target: *p.latest.Target, epoch: p.latest.Epoch, note: p.note, environment: p.latest.EnvironmentID, pulls: &api.ThreadPullRequests{}, typedPull: typed, pullStart: *caret,
		query: newField(query, textedit.Line, func(value string) bool {
			return utf8.RuneCountInString(value) <= 2048 && validReaderQuery(value)
		})}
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

func (p *passageView) queryPullPicker(picker *passageThreadPicker, req api.ReviewPullRequestQuery) tea.Cmd {
	req.Target, req.Epoch, req.Query = picker.target, picker.epoch, picker.query.text()
	previous := *picker.pulls
	picker.loading = true
	return func() tea.Msg {
		out, err := p.client.ReviewPullRequests(p.ctx, req)
		if err == nil && req.Operation != "" {
			refreshed, readErr := p.client.ReviewPullRequests(p.ctx, api.ReviewPullRequestQuery{Target: req.Target, Epoch: req.Epoch, Query: req.Query})
			if readErr == nil {
				out = refreshed
			} else {
				out.Repository, out.Matches, out.Unavailable = previous.Repository, previous.Matches, true
			}
		}
		return passageThreadResponse{view: p, picker: picker, query: req.Query, pullAddress: req.Reference, pulls: &out, err: err}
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
	_, right := textedit.SplitSegments(*segments, start)
	typed, _ := textedit.SplitSegments(right, *caret-start)
	if len(typed) != 1 || typed[0].Text == nil || *typed[0].Text != "#"+picker.query.text() {
		return 0, 0, false
	}
	return start, *caret, true
}

func (p *passageView) applyPullQuery(next field, input fieldInput) tea.Cmd {
	picker := p.threadPicker
	if !input.changed {
		picker.query = next
		return p.browser.fieldEffect(&picker.query, input)
	}
	start, end, ok := p.pullRange(picker)
	if !ok {
		p.threadPicker = nil
		return nil
	}
	query := next.text()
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
	picker.query = next
	return tea.Batch(p.browser.fieldEffect(&picker.query, input), edit, p.searchThreadPicker())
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
	if picker.history != nil {
		return p.pullHistoryKey(key)
	}
	if picker.typedPull && picker.query.text() == "" && key.String() == "backspace" {
		start, end, ok := p.pullRange(picker)
		p.threadPicker = nil
		if ok {
			return p.changeEditor(start, end, nil)
		}
		return nil
	}
	next := picker.query
	if input := next.key(tea.Key(key)); input.handled {
		return p.applyPullQuery(next, input)
	}
	rows := pullChoices(picker.pulls, picker.query.text())
	switch key.String() {
	case "esc", "ctrl+c", "alt+#":
		p.threadPicker = nil
		return nil
	case "up":
		picker.row = max(0, picker.row-1)
		return nil
	case "down":
		picker.row = min(max(0, len(rows)-1), picker.row+1)
		return nil
	case "ctrl+r":
		if !p.threadPickerCurrent() {
			return nil
		}
		draft, caret := p.editorText()
		picker.history = &pullCommentHistory{draft: slices.Clone(*draft), caret: *caret}
		return p.readPullHistory(nil)
	case "enter", "ctrl+l", compactChord:
		start, end, ok := p.pullRange(picker)
		if !ok {
			p.threadPicker = nil
			return nil
		}
		if picker.loading || picker.loaded != picker.query.text() {
			return nil
		}
		if len(rows) == 0 {
			if _, n := api.GitHubPullRequest(picker.query.text()); n != 0 && key.String() == "ctrl+l" {
				p.askPull(picker, "link", picker.query.text())
			}
			return nil
		}
		if picker.row >= len(rows) {
			return nil
		}
		choice := rows[picker.row]
		switch key.String() {
		case compactChord:
			p.askPull(picker, "watch", choice.URL)
			return nil
		case "ctrl+l":
			op := "link"
			if pullLink(picker.pulls, choice.URL) != nil {
				op = "unlink"
			}
			p.askPull(picker, op, choice.URL)
			return nil
		}
		if choice.Snapshot == nil {
			p.fail("details unavailable · the link is saved")
			return nil
		}
		p.threadPicker = nil
		return p.changeEditor(start, end, []api.ReviewSegment{{PullRequest: choice.Snapshot}, {Text: new(" ")}})
	}
	return nil
}

func pullLink(page *api.ThreadPullRequests, address string) *api.ThreadPullRequestLink {
	if i := slices.IndexFunc(page.Linked, func(link api.ThreadPullRequestLink) bool {
		return strings.EqualFold(link.URL, address)
	}); i >= 0 {
		return &page.Linked[i]
	}
	return nil
}

func (p *passageView) askPull(picker *passageThreadPicker, operation, address string) {
	if _, n := api.GitHubPullRequest(address); n == 0 || !p.canPickPull() {
		p.fail("pull request unavailable · choose it again")
		return
	}
	page, index, query := picker.pulls, picker.row, picker.loaded
	link := pullLink(page, address)
	revision, watching := "", ""
	if link != nil {
		revision, watching = link.Revision, link.WatchUntil
		if !api.ValidSHA256(revision) {
			p.fail("pull request link unavailable · refresh first")
			return
		}
	}
	verb := operation + " pull request"
	subject := ""
	var options []barOption
	var pick *slot
	switch {
	case operation == "watch":
		verb = "set pull-request watch"
		options = []barOption{{key: "checks", label: "until checks finish"}, {key: "merged", label: "until merged or closed"}}
		pick = &slot{kind: pickSlot, stepped: true, selected: options[0]}
		if watching != "" {
			options = append(options, barOption{key: "stop", label: "stop watching"})
			if watching == "merged" {
				pick.selected = options[1]
			}
		}
		if link == nil {
			subject = "and link"
		}
	case operation == "unlink" && watching != "":
		subject = "and stop watch"
	}
	composer := p.activeComposer()
	content, caret := slices.Clone(*composer.segments), *composer.caret
	editor, editRevision := "", int64(0)
	if !p.note {
		editor, editRevision = p.latest.Editor.ID, p.latest.Editor.Revision
	}
	id := newUUID()
	p.askInBar(&question{verb: verb, slot: pick, destructive: operation == "unlink", check: func(*model) barFacts {
		if p.threadPicker != picker || picker.pulls != page || picker.row != index || picker.loading ||
			picker.history != nil || picker.loaded != query || picker.query.text() != query || !p.threadPickerCurrent() ||
			!p.canPickPull() || !p.note && (p.latest.Editor.ID != editor || p.latest.Editor.Revision != editRevision) {
			return barFacts{ended: statusFailure{"pull request or reader changed · choose it again"}}
		}
		current := p.activeComposer()
		if current.segments != composer.segments || *current.caret != caret ||
			!slices.EqualFunc(*current.segments, content, textedit.SameSegment) {
			return barFacts{ended: statusFailure{"message draft changed · choose the pull request again"}}
		}
		facts := barFacts{subject: subject, options: options, grant: id, evidence: []string{address}}
		if pick != nil {
			facts.grant += "\x00" + pick.selected.key
		}
		return facts
	}, perform: func(*model) tea.Cmd {
		req := api.ReviewPullRequestQuery{Operation: operation, Reference: address, ID: id, ExpectedRevision: &revision}
		if pick != nil {
			req.Until = pick.selected.key
			if req.Until == "stop" {
				req.Operation, req.Until = "unwatch", ""
			}
		}
		return p.queryPullPicker(picker, req)
	}})
}

func (p *passageView) pullPage() (pageContent, string) {
	picker := p.threadPicker
	page := pageContent{title: "pull requests", empty: "no matching pull requests",
		lead: readerPageField("search  ", &picker.query, p.textW, true)}
	if picker.pulls.Repository != "" {
		page.title += " · " + displaytext.SingleLine(picker.pulls.Repository)
	}
	for _, choice := range pullChoices(picker.pulls, picker.query.text()) {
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
		} else if pullLink(picker.pulls, choice.URL) != nil {
			state += " · linked"
		}
		page.rows = append(page.rows, line{{text: fmt.Sprintf("#%d · %s · %s", choice.Number, displaytext.SingleLine(title), state)}})
	}
	return page, "esc back · enter attach · " + compactChord + " watch · ctrl+l link · ctrl+r comments"
}

type pullCommentRow struct {
	key    api.PullWatchSelection
	remark api.PullWatchRemark
}

type pullCommentHistory struct {
	rows           []pullCommentRow
	next           string
	ready, loading bool
	index, scroll  int
	detail         *api.PullRequestContext
	chosen         []api.PullRequestContext
	draft          []api.ReviewSegment
	caret          int
	notice         string
}

func (p *passageView) readPullHistory(key *api.PullWatchSelection) tea.Cmd {
	picker := p.threadPicker
	h := picker.history
	req := api.ReviewPullRequestQuery{Target: picker.target, Epoch: picker.epoch, Selection: key}
	if key == nil {
		req.History, req.Cursor = true, h.next
	}
	h.loading, h.notice = true, ""
	query := picker.query.text()
	return func() tea.Msg {
		page, err := p.client.ReviewPullRequests(p.ctx, req)
		return passageThreadResponse{view: p, picker: picker, query: query, history: h, selection: key, pulls: &page, err: err}
	}
}

func (p *passageView) receivePullHistory(event passageThreadResponse) {
	h := event.history
	h.loading = false
	if err := event.err; err != nil {
		var f *fleetclient.Failure
		h.notice = reviewError(err)
		if errors.As(err, &f) {
			switch f.Code {
			case "ReviewStale":
				h.notice = "history changed · reopen comments"
			case "PullRemarkChanged":
				h.notice = "comment changed · reopen history"
			case "PullRemarkUnavailable":
				h.notice = "comment unavailable · choose another"
			case "RequestTooLarge", "output_limit":
				h.notice = "full comment is too large to read"
			}
		}
		return
	}
	page := event.pulls
	if event.selection != nil {
		h.detail, h.scroll = page.Selected, 0
		return
	}
	first := len(h.rows)
	for _, src := range page.Sources {
		for _, r := range src.Event.Remarks {
			h.rows = append(h.rows, pullCommentRow{
				key: api.PullWatchSelection{Event: src.Event.ID, URL: src.URL, Kind: r.Kind, ID: r.ID, Version: r.Version}, remark: r,
			})
		}
	}
	if first < len(h.rows) {
		h.index = first
	}
	h.next, h.ready = page.NextCursor, true
}

func (h *pullCommentHistory) chosenIndex(key api.PullWatchSelection) int {
	return slices.IndexFunc(h.chosen, func(pr api.PullRequestContext) bool {
		r := pr.Remark
		return pr.URL == key.URL && r.Kind == key.Kind && r.ID == key.ID && r.Version == key.Version
	})
}

func (p *passageView) pullHistoryKey(key tea.KeyPressMsg) tea.Cmd {
	picker := p.threadPicker
	h := picker.history
	if !p.threadPickerCurrent() {
		p.threadPicker = nil
		p.fail("conversation changed · reopen comments")
		return nil
	}
	if key.String() == "esc" {
		if h.detail != nil {
			h.detail = nil
			h.notice = ""
		} else {
			picker.history = nil
		}
		return nil
	}
	if h.loading {
		return nil
	}
	if pr := h.detail; pr != nil {
		if step := pageReadStep(key.String(), p.height-pageBody); step != 0 {
			last := max(0, len(pullCommentLines(pr, p.textW))-1)
			h.scroll = min(max(0, min(h.scroll, last)+step), last)
			return nil
		}
		switch key.String() {
		case "y":
			return terminalClipboard(pr.Remark.Body, p.browser.status.beginEffect(), "comment")
		case "enter":
			if i := h.chosenIndex(h.rows[h.index].key); i >= 0 {
				h.chosen = slices.Delete(h.chosen, i, i+1)
			} else {
				h.chosen = append(h.chosen, *pr)
			}
			h.detail = nil
		}
		return nil
	}
	switch key.String() {
	case "up":
		h.index = max(0, h.index-1)
	case "down":
		h.index = min(max(0, len(h.rows)-1), h.index+1)
	case "n":
		if h.next != "" || !h.ready {
			return p.readPullHistory(nil)
		}
	case "enter":
		if len(h.rows) == 0 {
			return nil
		}
		row := h.rows[h.index]
		if i := h.chosenIndex(row.key); i >= 0 {
			h.detail = &h.chosen[i]
			h.scroll = 0
			h.notice = ""
			return nil
		}
		if row.key.Version == "" {
			h.notice = "version unavailable · wait for a new observation"
			return nil
		}
		return p.readPullHistory(&row.key)
	case "a":
		if len(h.chosen) == 0 {
			return nil
		}
		start, end, ok := p.pullRange(picker)
		draft, caret := p.editorText()
		if !ok || *caret != h.caret || !slices.EqualFunc(h.draft, *draft, textedit.SameSegment) {
			h.notice = "draft changed · reopen comments"
			return nil
		}
		var parts []api.ReviewSegment
		for _, pr := range h.chosen {
			parts = append(parts, api.ReviewSegment{PullRequest: &pr}, api.ReviewSegment{Text: new(" ")})
		}
		cmd, ok := p.replaceEditor(start, end, parts)
		if !ok {
			h.notice, _ = p.resultText()
			return cmd
		}
		p.threadPicker = nil
		return cmd
	}
	return nil
}

// Unicode defines these three subdivision flag emoji using otherwise invisible tag letters.
var pullCommentFlags = func() map[string]bool {
	flags := make(map[string]bool, 3)
	for _, region := range []string{"gbeng", "gbsct", "gbwls"} {
		flags["🏴"+strings.Map(func(r rune) rune { return r + 0xe0000 }, region)+"\U000e007f"] = true
	}
	return flags
}()

// Review the original comment without letting its controls alter the frame.
// A joiner inside a grapheme and the three RGI subdivision flags are visible emoji.
func pullCommentDisplay(text string) string {
	var out strings.Builder
	for g := graphemes.FromString(text); g.Next(); {
		cluster := g.Value()
		switch cluster {
		case "\n", "\r\n", "\u2028", "\u2029":
			out.WriteByte('\n')
			continue
		case "\t":
			out.WriteString("    ")
			continue
		}
		if pullCommentFlags[cluster] {
			out.WriteString(cluster)
			continue
		}
		for i, r := range cluster {
			if r == '\u200d' && i > 0 && i+utf8.RuneLen(r) < len(cluster) || !displaytext.ReplacedOnDisplay(r) {
				out.WriteRune(r)
			} else {
				fmt.Fprintf(&out, "⟨U+%04X⟩", r)
			}
		}
	}
	return out.String()
}

func pullCommentLines(pr *api.PullRequestContext, width int) []string {
	r := pr.Remark
	detail := pullCommentDisplay(r.At + "\n" + r.URL + "\nversion " + r.Version + "\n\n" + r.Body)
	return strings.Split(ansi.Hardwrap(detail, max(1, width-2), true), "\n")
}

func (p *passageView) pullHistoryPage() (pageContent, string) {
	h := p.threadPicker.history
	if pr := h.detail; pr != nil {
		action := "enter select"
		if h.chosenIndex(h.rows[h.index].key) >= 0 {
			action = "enter deselect"
		}
		return pageContent{title: "comment · " + pullCommentDisplay(pr.Remark.Author),
			rows: pageTextRows(pullCommentLines(pr, p.textW))}, "↑↓ read · " + action + " · y copy · esc back"
	}
	hints := []string{"↑↓ choose", "enter read", "esc back"}
	if h.next != "" {
		hints = append(hints, "n more")
	} else if !h.ready && !h.loading {
		hints = append(hints, "n retry")
	}
	if len(h.chosen) > 0 {
		hints = append(hints, fmt.Sprintf("a add %d to draft", len(h.chosen)))
	}
	page := pageContent{title: fmt.Sprintf("review comments · %d selected", len(h.chosen)),
		more: make(map[int][]line, len(h.rows))}
	if h.ready {
		page.empty = "no recorded comments"
	} else if h.loading {
		page.empty = "reading comments…"
	}
	for i, row := range h.rows {
		repo, number := api.GitHubPullRequest(row.key.URL)
		r := row.remark
		mark := ""
		if j := h.chosenIndex(row.key); j >= 0 {
			mark = fmt.Sprintf("[%d] ", j+1)
		}
		page.rows = append(page.rows, line{{text: fmt.Sprintf("%s%s · %s#%d", mark, displaytext.SingleLine(r.Author), repo, number)}})
		excerpt := r.Excerpt
		if r.Clipped {
			excerpt += "…"
		}
		page.more[i] = []line{{{text: displaytext.SingleLine(r.At)}}, {{text: displaytext.SingleLine(excerpt)}}}
	}
	return page, strings.Join(hints, " · ")
}
