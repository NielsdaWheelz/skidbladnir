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
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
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
		slices.Contains(page.Capabilities, "review-feedback/1") &&
		(!logs || slices.Contains(page.Capabilities, "review-feedback-logs/1"))
}

type passageTranscript struct {
	scope          transcriptScope
	mode           string
	query          string
	path           string
	feedbackPath   string
	feedbackReport string
	feedbackLogs   bool
	matches        []api.ReviewAnchor
	index          int
	omission       string
	busy           bool
	cancel         context.CancelFunc
}

type passageTranscriptResult struct {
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

func (p *passageView) showTranscript() {
	scope, ok := p.transcriptScope()
	if !ok {
		return
	}
	if p.transcript == nil || p.transcript.scope != scope {
		if p.transcript != nil && p.transcript.cancel != nil {
			p.transcript.cancel()
		}
		p.transcript = &passageTranscript{scope: scope, path: "skid-transcript.txt", index: -1}
	}
	if p.transcript.busy {
		return
	}
	p.transcript.mode = "menu"
}

func (p *passageView) openFind() tea.Cmd {
	p.showTranscript()
	if p.transcript != nil && p.transcript.mode == "menu" {
		p.transcript.mode = "find"
	}
	return nil
}

func (p *passageView) paintTranscript(stage func(int, string)) {
	state := p.transcript
	stage(2, "transcript")
	switch state.mode {
	case "menu":
		stage(4, "l  copy last response")
		stage(5, "c  copy selected text")
		stage(6, "f  find in transcript")
		stage(7, "e  export transcript")
		if p.feedbackAvailable(state.scope, false) {
			stage(8, "s  save native Codex feedback")
		}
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
		stage(5, displaytext.SingleLine(state.feedbackReport)+"▏")
		stage(7, "enter continues")
	case "feedback path":
		stage(4, "save feedback zip to a file on this computer")
		stage(5, displaytext.SingleLine(state.feedbackPath)+"▏")
		stage(7, "enter saves")
	case "saving feedback":
		stage(4, "preparing local feedback…")
	case "find":
		stage(4, "find in transcript (exact text)")
		stage(5, displaytext.SingleLine(state.query)+"▏")
		stage(7, "enter searches")
	case "export":
		stage(4, "export transcript to a file on this computer")
		stage(5, displaytext.SingleLine(state.path)+"▏")
		stage(7, "enter saves")
	case "searching":
		stage(4, "searching retained text…")
	case "opening match":
		stage(4, "opening transcript match…")
	case "transferring":
		stage(4, "reading retained transcript…")
	}
	if state.cancel != nil {
		stage(p.height-2, "esc cancels transfer")
	} else {
		stage(p.height-2, "esc returns")
	}
	if p.notice != "" {
		stage(p.height-1, displaytext.SingleLine(p.notice))
	}
}

func (p *passageView) transcriptInsert(text string) {
	state := p.transcript
	if strings.ContainsAny(text, "\r\n\x00") {
		return
	}
	field, limit := state.transcriptField()
	if field != nil && len(*field)+len(text) <= limit {
		*field += text
	}
}

func (state *passageTranscript) transcriptField() (*string, int) {
	switch state.mode {
	case "find":
		return &state.query, transcriptQueryBytes
	case "export":
		return &state.path, 4096
	case "feedback report":
		return &state.feedbackReport, 4096
	case "feedback path":
		return &state.feedbackPath, 4096
	}
	return nil, 0
}

func (p *passageView) transcriptKey(key tea.KeyPressMsg) tea.Cmd {
	state := p.transcript
	if key.String() == "esc" {
		if state.cancel != nil {
			state.cancel()
			p.notice = "transcript transfer canceled"
		}
		state.mode = ""
		return nil
	}
	switch state.mode {
	case "menu":
		switch key.String() {
		case "l":
			state.mode = ""
			return p.fetchTranscript(api.ReviewTranscriptLastResponse)
		case "c":
			state.mode = ""
			text := p.book.selectedText()
			if text == "" {
				p.notice = "select transcript text first"
				return nil
			}
			return p.copyTranscript(text)
		case "f":
			state.mode = "find"
		case "e":
			state.mode = "export"
		case "s":
			if p.feedbackAvailable(state.scope, false) {
				p.notice = ""
				state.feedbackLogs = false
				state.feedbackReport = ""
				state.feedbackPath = "skid-feedback.zip"
				state.mode = "feedback consent"
			}
		}
	case "feedback consent":
		switch key.String() {
		case "i":
			if p.feedbackAvailable(state.scope, true) {
				state.feedbackLogs = !state.feedbackLogs
			}
		case "enter":
			state.mode = "feedback report"
		}
	case "find", "export", "feedback report", "feedback path":
		field, _ := state.transcriptField()
		switch key.String() {
		case "backspace":
			*field = (*field)[:prevByte(*field, len(*field))]
		case "ctrl+u":
			*field = ""
		case "enter":
			if state.mode == "feedback report" {
				state.mode = "feedback path"
				break
			}
			if *field == "" || state.busy {
				break
			}
			if state.mode == "find" {
				return p.findTranscript()
			}
			if state.mode == "feedback path" {
				return p.saveNativeFeedback()
			}
			state.mode = ""
			return p.fetchTranscript("")
		default:
			p.transcriptInsert(key.Text)
		}
	}
	return nil
}

func (p *passageView) copyTranscript(text string) tea.Cmd {
	if command := viewerCopy(p.ctx, text); command != nil {
		p.notice = "copied transcript text"
		return command
	}
	p.notice = "clipboard unavailable in this terminal"
	return nil
}

func (p *passageView) transcriptRequest(scope transcriptScope) api.ReviewPageRequest {
	return api.ReviewPageRequest{
		Kind: "conversation", Conversation: &scope.conversation, WorkID: scope.work, Epoch: scope.epoch,
		Target: api.Target{TmuxID: p.ref.TmuxID, IdentityToken: p.ref.IdentityToken, PaneID: p.ref.PaneID},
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
	p.notice = ""
	request := p.transcriptRequest(state.scope)
	client, scope, query := p.client, state.scope, state.query
	generation := p.windowGeneration
	return func() tea.Msg {
		defer cancel()
		result := passageTranscriptResult{view: p, tool: state, kind: "find", generation: generation}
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
	if !block.Sealed || block.Source.Kind != "item" || block.Source.Cutoff == "" {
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
	if formattedReply(block.Source) {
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
		row.expandControls()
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
	return func() tea.Msg {
		defer cancel()
		result := passageTranscriptResult{view: p, tool: state, kind: "match", index: index, match: match, generation: generation}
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
		state.mode = ""
		return nil
	}
	if result.err != nil {
		state.mode = ""
		if errors.Is(result.err, context.Canceled) {
			p.notice = "transcript transfer canceled"
			return nil
		}
		p.notice = reviewError(result.err)
		if result.kind == "match" {
			state.index = result.index
			p.notice = "transcript match unavailable · option+, earlier · option+. later"
		}
		return nil
	}
	switch result.kind {
	case "find":
		state.matches, state.omission = result.matches, result.omission
		if len(state.matches) == 0 {
			p.notice = "no matches in retained text"
			if state.omission != "" {
				p.notice += " · " + state.omission
			}
			return nil
		}
		return p.openTranscriptMatch(len(state.matches) - 1)
	case "match":
		state.index = result.index
		before := passageReturn{p.book, p.window, p.focus, p.follow}
		p.showPage(result.page, false)
		if !p.highlight([]api.ReviewAnchor{result.match}) {
			p.book, p.window = before.book, before.window
			p.notice = "transcript match unavailable · option+, earlier · option+. later"
			return nil
		}
		if p.reveal == nil {
			p.reveal = &before
		}
		p.follow = false
		p.notice = fmt.Sprintf("match %d of %d", state.index+1, len(state.matches))
		if state.omission != "" {
			p.notice += " · " + state.omission
		}
		p.notice += " · option+, earlier · option+. later"
	case api.ReviewTranscriptLastResponse:
		if result.text == "" {
			p.notice = "no retained response"
			return nil
		}
		command := p.copyTranscript(result.text)
		if command != nil && result.partial {
			p.notice += " · some text unavailable"
		}
		return command
	case "export":
		p.notice = "transcript saved"
		if result.partial {
			p.notice += " · some text unavailable"
		}
		p.notice += " · " + result.path
	case "feedback":
		p.notice = "feedback saved · " + result.path
		if result.partial {
			p.notice += " · some text unavailable"
		}
	}
	return nil
}

func (p *passageView) saveNativeFeedback() tea.Cmd {
	state := p.transcript
	scope, ok := p.transcriptScope()
	if !ok || scope != state.scope {
		state.mode = ""
		p.notice = "feedback conversation changed"
		return nil
	}
	if !p.feedbackAvailable(scope, state.feedbackLogs) {
		state.mode = ""
		p.notice = "native feedback unavailable for this session"
		return nil
	}
	ctx, cancel := context.WithCancel(p.ctx)
	state.busy, state.mode, state.cancel = true, "saving feedback", cancel
	request := fleetclient.Request{Ref: p.ref, Conversation: &scope.conversation, Epoch: scope.epoch, Text: state.feedbackReport}
	client, path, include := p.client, state.feedbackPath, state.feedbackLogs
	state.feedbackReport = ""
	generation := p.windowGeneration
	return func() tea.Msg {
		defer cancel()
		result := passageTranscriptResult{view: p, tool: state, kind: "feedback", path: path, generation: generation}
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
	p.notice = "reading retained transcript…"
	client, ref, scope, path := p.client, p.ref, state.scope, state.path
	generation := p.windowGeneration
	return func() tea.Msg {
		defer cancel()
		result := passageTranscriptResult{view: p, tool: state, kind: mode, generation: generation}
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
