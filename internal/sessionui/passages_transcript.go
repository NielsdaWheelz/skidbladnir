package sessionui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

const (
	transcriptSearchMatches = 100
	transcriptQueryBytes    = 1024
	transcriptSeekSteps     = 16
)

type transcriptScope struct {
	conversation api.ReviewConversation
	session      api.SessionRef
	work         string
	epoch        string
}

func (p *passageView) transcriptScope() (transcriptScope, bool) {
	page := p.window
	if page.WorkInspection != nil || page.Conversation == nil || page.Session != p.ref.SessionRef() ||
		page.Epoch == "" || page.Conversation.Provider == "" || page.Conversation.Account == "" ||
		page.Conversation.Thread == "" {
		return transcriptScope{}, false
	}
	return transcriptScope{*page.Conversation, page.Session, page.WorkID, page.Epoch}, true
}

func (p *passageView) feedbackAvailable(scope transcriptScope, logs bool) bool {
	page := p.latest
	return p.workCurrent && scope.work == "" && scope.conversation.Provider == "Codex" &&
		page.Conversation != nil && *page.Conversation == scope.conversation &&
		page.Session == scope.session && page.Epoch == scope.epoch &&
		slices.Contains(page.Capabilities, api.ReviewFeedbackCapability) &&
		(!logs || slices.Contains(page.Capabilities, api.ReviewFeedbackLogsCapability))
}

type passageTranscript struct {
	scope          transcriptScope
	mode           string
	query          string // last admitted search in this transcript scope
	path           field
	feedbackPath   field
	feedbackReport field
	feedbackLogs   bool
	matches        []api.ReviewAnchor
	index          int
	omission       string
	busy           bool
	cancel         context.CancelFunc
}

type passageTranscriptResult struct {
	statusOperation
	view       *passageView
	tool       *passageTranscript
	kind       string
	text       string
	path       string
	page       api.ReviewPage
	match      api.ReviewAnchor
	matches    []api.ReviewAnchor
	index      int
	partial    bool
	omission   string
	generation uint64
	err        error
}

func (p *passageView) openTranscript(mode string) tea.Cmd {
	scope, ok := p.transcriptScope()
	if !ok {
		return nil
	}
	if p.transcript == nil || p.transcript.scope != scope {
		if p.transcript != nil && p.transcript.cancel != nil {
			p.transcript.cancel()
		}
		p.transcript = &passageTranscript{scope: scope, index: -1, path: readerQuery("skid-transcript.txt", 4096)}
	}
	state := p.transcript
	if state.busy {
		return nil
	}
	if mode == "find" {
		p.askFind(state)
		return nil
	}
	p.cancelScroll()
	p.browser.status.begin()
	switch mode {
	case api.ReviewTranscriptLastResponse:
		return p.fetchTranscript(mode)
	case "feedback consent":
		if !p.feedbackAvailable(scope, false) {
			return nil
		}

		state.feedbackLogs = false
		state.feedbackReport, state.feedbackPath = readerQuery("", 4096), readerQuery("skid-feedback.zip", 4096)
	}
	state.mode = mode
	return nil
}

func (p *passageView) askFind(state *passageTranscript) {
	input := newBarField(state.query)
	input.accept = func(text string) bool { return len(text) <= transcriptQueryBytes && validReaderQuery(text) }
	generation := p.windowGeneration
	q := &question{verb: "find", slot: &slot{kind: textSlot, input: input, placeholder: "text"}}
	q.check = func(*model) barFacts {
		scope, ok := p.transcriptScope()
		switch {
		case !ok || scope != state.scope || p.transcript != state || p.windowGeneration != generation:
			return barFacts{ended: statusFailure{"transcript changed · open find again"}}
		case state.busy:
			return barFacts{why: "transcript transfer still pending"}
		case input.text() == "":
			return barFacts{why: "type text to find"}
		}
		return barFacts{grant: scope.epoch}
	}
	q.perform = func(m *model) tea.Cmd {
		state.query = input.text()
		p.cancelScroll()
		m.status.begin()
		return p.findTranscript()
	}
	p.askInBar(q)
}

func (p *passageView) paintTranscript(stage func(int, string)) {
	state := p.transcript
	stage(2, "transcript")
	switch state.mode {
	case "feedback consent":
		stage(4, "save native Codex feedback")
		stage(5, "the zip contains the Codex report and manifest")
		if p.feedbackAvailable(state.scope, true) {
			choice := "no"
			if state.feedbackLogs {
				choice = "yes"
			}
			stage(7, "i  include provider logs · "+choice)
			stage(8, "logs may include prompts, tool output and related context")
		} else {
			stage(7, "provider logs unavailable for this session")
		}
		stage(10, "enter continues")
	case "feedback report":
		stage(4, "report (optional)")
		p.paintReaderField(stage, 5, "", &state.feedbackReport, 1, true)
		stage(7, "enter continues")
	case "feedback path":
		stage(4, "save feedback zip to a file on this computer")
		p.paintReaderField(stage, 5, "", &state.feedbackPath, 1, true)
		stage(7, "enter saves")
	case "saving feedback":
		stage(4, "preparing local feedback…")
	case "export":
		stage(4, "export transcript to a file on this computer")
		p.paintReaderField(stage, 5, "", &state.path, 1, true)
		stage(7, "enter saves")
	case "searching":
		stage(4, "searching retained text…")
	case "opening match":
		stage(4, "opening transcript match…")
	case "transferring":
		stage(4, "reading retained transcript…")
	}
	if state.cancel != nil {
		p.keysPaint.words = "esc cancels transfer"
	} else {
		p.keysPaint.words = "esc back"
	}
}

func (state *passageTranscript) activeField() *field {
	switch state.mode {
	case "export":
		return &state.path
	case "feedback report":
		return &state.feedbackReport
	case "feedback path":
		return &state.feedbackPath
	}
	return nil
}

func (p *passageView) transcriptKey(key tea.KeyPressMsg) tea.Cmd {
	state := p.transcript
	input := state.activeField()
	if input != nil {
		if result := input.key(tea.Key(key)); result.handled {
			return p.browser.fieldEffect(input, result)
		}
	}
	switch key.String() {
	case "ctrl+c":
		if state.mode == "saving feedback" {
			return nil
		}
		if input != nil && input.clear() {
			p.browser.selectField(nil)
			p.receipt("cleared · cmd+z restores")
			return nil
		}
		if state.mode == "feedback path" && len(state.feedbackReport.doc) != 0 {
			p.receipt("esc closes")
			return nil
		}
		fallthrough
	case "esc":
		if state.cancel != nil {
			state.cancel()
		}
		state.mode = ""
	case "i":
		if state.mode == "feedback consent" && p.feedbackAvailable(state.scope, true) {
			state.feedbackLogs = !state.feedbackLogs
		}
	case "enter":
		switch state.mode {
		case "feedback consent":
			state.mode = "feedback report"
		case "feedback report":
			state.mode = "feedback path"
		case "export", "feedback path":
			if input.text() == "" || state.busy {
				return nil
			}
			switch state.mode {
			case "feedback path":
				return p.saveNativeFeedback()
			default:
				state.mode = ""
				return p.fetchTranscript("")
			}
		}
	}
	return nil
}

func (p *passageView) copyTranscript(text string) tea.Cmd {
	return p.browser.status.copy(p.ctx, text, "transcript")
}

func (p *passageView) transcriptRequest(scope transcriptScope) api.ReviewPageRequest {
	return api.ReviewPageRequest{
		Kind: "conversation", Conversation: &scope.conversation, WorkID: scope.work, Epoch: scope.epoch,
		Target: p.ref.Target(),
	}
}

func transcriptRead(ctx context.Context, client *fleetclient.Client, scope transcriptScope, request api.ReviewPageRequest) (api.ReviewPage, error) {
	var page api.ReviewPage
	err := client.Review(ctx, scope.session.Machine, http.MethodPost, "/v1/review-pages", request, &page)
	if err != nil {
		return page, err
	}
	if page.Conversation == nil || *page.Conversation != scope.conversation || page.Session != scope.session ||
		page.WorkID != scope.work || page.Epoch != scope.epoch || page.Unchanged || page.BaseRevision != "" || page.RetainBlocks != nil {
		return api.ReviewPage{}, errors.New("transcript scope changed")
	}
	for _, block := range page.Blocks {
		if scope.work != "" && block.WorkID != scope.work {
			return api.ReviewPage{}, errors.New("transcript work scope changed")
		}
	}
	return page, nil
}

// An exponentially spaced checkpoint detects cursor cycles in constant space.
type transcriptCursorCycle struct {
	checkpoint   string
	span, stride uint64
}

func (c *transcriptCursorCycle) repeated(current, next string) bool {
	if next == current || next == c.checkpoint {
		return true
	}
	if c.span == c.stride {
		c.checkpoint, c.span, c.stride = next, 0, max(1, c.stride*2)
	}
	c.span++
	return false
}

func (p *passageView) findTranscript() tea.Cmd {
	state := p.transcript
	ctx, cancel := context.WithCancel(p.ctx)
	state.mode, state.busy, state.cancel = "searching", true, cancel
	state.matches, state.index = nil, -1

	request := p.transcriptRequest(state.scope)
	client, scope, query := p.client, state.scope, state.query
	generation := p.windowGeneration
	operation := p.browser.status.operation
	return func() tea.Msg {
		defer cancel()
		result := passageTranscriptResult{statusOperation: operation, view: p, tool: state, kind: "find", generation: generation}
		search := transcriptSearch{query: query}
		request.Latest = true
		var cycle transcriptCursorCycle
		for {
			page, err := transcriptRead(ctx, client, scope, request)
			if ctx.Err() != nil {
				result.err = ctx.Err()
				return result
			}
			if err != nil {
				var failure *fleetclient.Failure
				if !request.Latest && errors.As(err, &failure) &&
					(failure.Code == "ReviewWindowExpired" || failure.Code == "ReviewPositionUnavailable") {
					result.omission = "older history unavailable"
					break
				}
				result.err = err
				return result
			}
			for i := len(page.Blocks) - 1; i >= 0; i-- {
				if ctx.Err() != nil {
					result.err = ctx.Err()
					return result
				}
				search.add(page.Blocks[i])
			}
			search.partial = search.partial || page.OmittedBefore || len(page.Gaps) != 0
			if page.OmittedBefore {
				search.breakInterval()
			}
			cursor := page.OlderCursor
			if cursor == "" {
				break
			}
			if !scrollWitness(page) {
				result.omission = scrollUpgrade
				break
			}
			if cycle.repeated(request.Cursor, cursor) {
				result.omission = "older cursor repeated"
				break
			}
			request.Latest, request.Cursor = false, cursor
		}
		search.breakInterval()
		if result.omission == "" && search.partial {
			result.omission = "some text unavailable"
		}
		if search.truncated {
			if result.omission != "" {
				result.omission += " · "
			}
			result.omission += fmt.Sprintf("showing newest %d matches", transcriptSearchMatches)
		}
		slices.Reverse(search.matches)
		result.matches = search.matches
		return result
	}
}

type transcriptSearch struct {
	query     string
	later     api.ReviewBlock
	prefix    string
	fragments []string           // consecutive slices of one formatted reply, newest first
	matches   []api.ReviewAnchor // newest first
	partial   bool
	truncated bool
}

func (s *transcriptSearch) breakInterval() {
	if len(s.fragments) != 0 {
		slices.Reverse(s.fragments)
		block := s.later
		block.VisibleText = strings.Join(s.fragments, "")
		s.searchReply(block)
		s.fragments = nil
	}
	s.partial = s.partial || s.later.StartByte != 0
	s.later, s.prefix = api.ReviewBlock{}, ""
}

// Scan newest to oldest. Only a query-sized prefix of the later interval is
// needed for matches crossing the seam. Retain whole graphemes for sealing.
func (s *transcriptSearch) add(block api.ReviewBlock) {
	if !block.Sealed || block.Source.DisplayOnly || block.Source.ExportOnly || block.Source.Kind != "item" || block.Source.Cutoff == "" {
		s.breakInterval()
		s.partial = s.partial || block.VisibleText != ""
		return
	}
	if block.VisibleText == "" {
		return
	}
	continues := block.Source == s.later.Source && block.WorkID == s.later.WorkID && s.later.Continues(block)
	if !continues {
		s.breakInterval()
		s.partial = s.partial || block.MoreInItem
	}
	if reply(block) {
		if s.truncated {
			s.later = api.ReviewBlock{Source: block.Source, StartByte: block.StartByte, WorkID: block.WorkID}
			return
		}
		s.fragments = append(s.fragments, block.VisibleText)
		block.VisibleText = ""
		s.later = block
		return
	}
	words := block.VisibleText + s.prefix
	first, afterStart, after := 0, 0, 0
	var anchors [transcriptSearchMatches]api.ReviewAnchor
	count := 0
	limit := transcriptSearchMatches - len(s.matches)
	previousLeft, previousRight := -1, -1
	for at := 0; at < len(block.VisibleText); {
		offset := strings.Index(words[at:], s.query)
		if offset < 0 || at+offset >= len(block.VisibleText) {
			break
		}
		from := at + offset
		at = from + 1
		for afterStart <= from {
			first, afterStart = afterStart, nextByte(words, afterStart)
		}
		left := first
		after = max(after, afterStart)
		for after < from+len(s.query) {
			after = nextByte(words, after)
		}
		right := after
		if left == previousLeft && right == previousRight {
			continue
		}
		previousLeft, previousRight = left, right
		if right-left > api.ReviewTextLimit {
			s.partial = true
			continue
		}
		if count >= limit {
			s.truncated = true
			if limit == 0 {
				break
			}
		}
		anchors[count%limit] = api.ReviewAnchor{
			Source: block.Source, StartByte: block.StartByte + left, EndByte: block.StartByte + right,
			Text: words[left:right],
		}
		count++
	}
	for i := 0; i < min(count, limit); i++ {
		anchor := anchors[(count-1-i)%limit]
		anchor.Text = strings.Clone(anchor.Text)
		s.matches = append(s.matches, anchor)
	}
	block.VisibleText = ""
	s.later, s.prefix = block, ""
	if block.StartByte > 0 {
		end := 0
		for end < min(len(s.query)-1, len(words)) {
			next := nextByte(words, end)
			if next > api.ReviewTextLimit {
				s.partial = true
				break
			}
			end = next
		}
		s.prefix = strings.Clone(words[:end])
	}
}

// Search the same logical lines the reader paints. Only the sealed source
// interval goes to the host. Markdown can span both styles and page seams.
func (s *transcriptSearch) searchReply(block api.ReviewBlock) {
	content := lines(block)
	var cells cellIndex
	for _, l := range slices.Backward(content) {
		row := setRow{runs: l.runs}
		row.expandControls(0)
		var visible strings.Builder
		ends := make([]int, 0, len(row.runs))
		for _, r := range row.runs {
			visible.WriteString(r.text)
			ends = append(ends, visible.Len())
		}
		words := visible.String()
		for end := len(words); end >= len(s.query) && s.query != ""; {
			start := strings.LastIndex(words[:end], s.query)
			if start < 0 {
				break
			}
			last := start + len(s.query) - 1
			end = last
			left, right := sort.SearchInts(ends, start+1), sort.SearchInts(ends, last+1)
			a, z := row.runs[left], row.runs[right]
			if a.start < 0 || z.start < 0 {
				continue
			}
			lo, hi := a.start, z.end
			if !a.substitute {
				lo = a.end - (ends[left] - start)
			}
			if !z.substitute {
				hi = z.end - (ends[right] - last - 1)
			}
			if cells == nil {
				cells = appendCells(nil, block.VisibleText)
			}
			if cells[lo] == 0 {
				lo = cells.previous(lo)
			}
			if hi < len(cells) && cells[hi] == 0 {
				hi = cells.next(hi)
			}
			lo, hi = expandSelection([]setLine{l}, lo, hi)
			if hi-lo > api.ReviewTextLimit {
				s.partial = true
				continue
			}
			if n := len(s.matches); n > 0 {
				prior := s.matches[n-1]
				if prior.Source == block.Source && prior.StartByte == block.StartByte+lo && prior.EndByte == block.StartByte+hi {
					continue
				}
			}
			if len(s.matches) == transcriptSearchMatches {
				s.truncated = true
				return
			}
			s.matches = append(s.matches, api.ReviewAnchor{Source: block.Source, StartByte: block.StartByte + lo, EndByte: block.StartByte + hi, Text: strings.Clone(block.VisibleText[lo:hi])})
		}
	}
}

func (p *passageView) openTranscriptMatch(index int) tea.Cmd {
	state := p.transcript
	scope, ok := p.transcriptScope()
	if !ok || state == nil || state.scope != scope || state.busy || index < 0 || index >= len(state.matches) {
		return nil
	}
	match := state.matches[index]
	ctx, cancel := context.WithTimeout(p.ctx, 15*time.Second)
	state.busy, state.mode, state.cancel = true, "opening match", cancel
	client := p.client
	request := p.transcriptRequest(scope)
	generation := p.windowGeneration
	operation := p.browser.status.begin()
	return func() tea.Msg {
		defer cancel()
		result := passageTranscriptResult{statusOperation: operation, view: p, tool: state, kind: "match", index: index, match: match, generation: generation}
		page, err := seekTranscript(ctx, client, scope, request, api.ReviewSeek{Seal: true, Parts: []api.ReviewAnchor{match}})
		if err != nil {
			result.err = err
			return result
		}
		citation := page.Citation
		if citation == nil || citation.Route != scope.session || citation.WorkID != scope.work || citation.Text != match.Text ||
			len(citation.Parts) != 1 {
			result.err = errors.New("transcript match unavailable")
			return result
		}
		part := citation.Parts[0]
		if part.Source != match.Source || part.StartByte != match.StartByte ||
			part.EndByte != match.EndByte || !api.ValidSHA256(part.PrefixDigest) {
			result.err = errors.New("transcript match unavailable")
			return result
		}
		result.page, result.err = seekTranscript(ctx, client, scope, request, api.ReviewSeek{Parts: citation.Parts})
		return result
	}
}

func seekTranscript(ctx context.Context, client *fleetclient.Client, scope transcriptScope, request api.ReviewPageRequest, seek api.ReviewSeek) (api.ReviewPage, error) {
	defer func() {
		if seek.Continuation != "" {
			cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 500*time.Millisecond)
			defer cancel()
			request.Seek = &api.ReviewSeek{Cancel: true, Continuation: seek.Continuation}
			_, _ = transcriptRead(cancelCtx, client, scope, request)
		}
	}()
	for range transcriptSeekSteps {
		request.Seek = &seek
		page, err := transcriptRead(ctx, client, scope, request)
		if err != nil {
			return page, err
		}
		if page.SeekState == "found" {
			seek.Continuation = ""
			return page, nil
		}
		if page.SeekState != "finding" || page.Continuation == "" {
			seek.Continuation = ""
			break
		}
		seek.Continuation = page.Continuation
	}
	return api.ReviewPage{}, errors.New("transcript match unavailable")
}

func (p *passageView) acceptTranscript(result passageTranscriptResult) tea.Cmd {
	if result.view != p || result.tool != p.transcript {
		return nil
	}
	state := result.tool
	canceled := state.cancel != nil && state.mode == ""
	state.busy, state.cancel, state.mode = false, nil, ""
	if canceled {
		return nil
	}
	scope, ok := p.transcriptScope()
	if !ok || scope != state.scope || result.generation != p.windowGeneration {
		return nil
	}
	reportMatch := func(text string, failed bool) {
		if state.index > 0 {
			text += " · ctrl+g earlier"
		}
		if state.index+1 < len(state.matches) {
			text += " · ctrl+g later"
		}
		p.result(text, failed)
	}
	if result.err != nil {
		if errors.Is(result.err, context.Canceled) {
			return nil
		}
		if result.kind == "feedback" {
			state.mode = "feedback path"
		}
		p.fail(reviewError(result.err))
		if result.kind == "match" {
			state.index = result.index
			reportMatch("transcript match unavailable", true)
		} else {
			p.fail(reviewError(result.err))
		}
		return nil
	}
	switch result.kind {
	case "find":
		state.matches, state.omission = result.matches, result.omission
		if len(state.matches) == 0 {
			p.fail("no matches in retained text")
			if state.omission != "" {
				p.appendResult(" · " + state.omission)
			}
			return nil
		}
		return p.openTranscriptMatch(len(state.matches) - 1)
	case "match":
		state.index = result.index
		before := p.readerReturn()
		p.readAt(result.page, false)
		if !p.highlight([]api.ReviewAnchor{result.match}) {
			p.restoreReader(before)
			reportMatch("transcript match unavailable", true)
			return nil
		}
		if p.reveal == nil {
			p.reveal = before
		}
		text := fmt.Sprintf("match %d of %d", state.index+1, len(state.matches))
		if state.omission != "" {
			text += " · " + state.omission
		}
		reportMatch(text, false)
	case api.ReviewTranscriptLastResponse:
		if result.text == "" {
			p.fail("no retained response")
			return nil
		}
		command := p.copyTranscript(result.text)
		if command != nil && result.partial {
			p.appendResult(" · some text unavailable")
		}
		return command
	case "export":
		p.receipt("transcript saved")
		if result.partial {
			p.appendResult(" · some text unavailable")
		}
		p.appendResult(" · " + result.path)
	case "feedback":
		state.feedbackReport = readerQuery("", 4096)
		p.receipt("feedback saved · " + result.path)
		if result.partial {
			p.appendResult(" · some text unavailable")
		}
	}
	return nil
}

func (p *passageView) saveNativeFeedback() tea.Cmd {
	state := p.transcript
	scope, ok := p.transcriptScope()
	if !ok || scope != state.scope {
		state.mode = ""
		p.fail("feedback conversation changed")
		return nil
	}
	if !p.feedbackAvailable(scope, state.feedbackLogs) {
		p.fail("native feedback unavailable for this session")
		return nil
	}
	ctx, cancel := context.WithCancel(p.ctx)
	state.busy, state.mode, state.cancel = true, "saving feedback", cancel
	request := fleetclient.Request{Ref: p.ref, Conversation: &scope.conversation, Epoch: scope.epoch, Text: state.feedbackReport.text()}
	client, path, include := p.client, state.feedbackPath.text(), state.feedbackLogs
	generation := p.windowGeneration
	operation := p.browser.status.operation
	return func() tea.Msg {
		defer cancel()
		result := passageTranscriptResult{statusOperation: operation, view: p, tool: state, kind: "feedback", path: path, generation: generation}
		failure := client.SaveNativeFeedback(ctx, request, path, include)
		if failure != nil {
			result.err = failure
			if ctx.Err() != nil {
				result.err = ctx.Err()
			}
		}
		return result
	}
}

func (p *passageView) fetchTranscript(mode string) tea.Cmd {
	state := p.transcript
	if state.busy {
		return nil
	}
	ctx, cancel := context.WithCancel(p.ctx)
	state.busy, state.mode, state.cancel = true, "transferring", cancel
	client, ref, scope, path := p.client, p.ref, state.scope, state.path.text()
	generation := p.windowGeneration
	operation := p.browser.status.operation
	return func() tea.Msg {
		defer cancel()
		result := passageTranscriptResult{statusOperation: operation, view: p, tool: state, kind: mode, generation: generation}
		write := func(dst io.Writer) error {
			partial, failure := client.ExportTranscriptAtEpoch(ctx, ref, &scope.conversation, scope.work, scope.epoch,
				mode == api.ReviewTranscriptLastResponse, dst)
			result.partial = partial
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if failure != nil {
				return failure
			}
			return nil
		}
		if mode == api.ReviewTranscriptLastResponse {
			var message strings.Builder
			result.err = write(&message)
			result.text = message.String()
		} else {
			result.kind = "export"
			result.path, result.err = saveTranscript(path, write)
		}
		return result
	}
}

func saveTranscript(path string, write func(io.Writer) error) (string, error) {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~/"))
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return "", errors.New("destination file exists")
	}
	if err != nil {
		return "", err
	}
	writeErr := write(file)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}
