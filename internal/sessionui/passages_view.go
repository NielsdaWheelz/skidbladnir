package sessionui

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	uv "github.com/charmbracelet/ultraviolet"
)

type passageFocus uint8

const (
	passageEditor passageFocus = iota
	passageConversation
	passageShelf
)

type passageReadKind uint8

const (
	passageLatest passageReadKind = iota
	passageOlder
	passageNewer
	passageSeal
	passageJump
)

type passageRead struct {
	view   *passageView
	kind   passageReadKind
	req    api.ReviewPageRequest
	page   api.ReviewPage
	window uint64
	err    error
}

type passageTick struct{ view *passageView }
type passageLeave struct{}
type passageBack struct{}

type passageReturn struct {
	book   reading
	window api.ReviewPage
	focus  passageFocus
	follow bool
}

type passageChip struct {
	x, y, width int
	citation    api.ReviewCitation
}

type passageCheckoutHit struct {
	folder     string
	generation uint64
	file       api.ReviewFile // zero for the heading
}

type passageView struct {
	windowGeneration uint64
	checkout         *checkout.Report
	diff             *checkoutDiff
	ground           *ground
	gitHit           *passageCheckoutHit
	gitHeadingY      int
	gitShelfWidth    int
	gitError         string
	gitReadAt        time.Time
	gitLane          lane
	gitReview        uint64
	gitTargetMissing bool
	gitFiles         map[int]api.ReviewFile
	seekGeneration   uint64
	journal          string
	answer           *api.ReviewInteraction
	answerTarget     api.ReviewTarget
	answerEpoch      string
	answerText       string
	bindings         map[api.ReviewBindingItem]api.ReviewBinding
	searching        bool
	jumpBack         bool
	chips            []passageChip
	shelfFirst       int
	shelfRows        int
	composerY        int
	parentY          int
	ctx              context.Context
	cancel           context.CancelFunc
	client           *fleetclient.Client
	ref              fleetclient.Reference
	name             string
	profile          string
	cwd              string
	parent           *api.SessionRef
	previous         *passageView
	leave            func() tea.Msg
	stateDir         string
	local            passageEditorState
	localUnavailable bool
	note             bool
	editGeneration   uint64
	editing          bool
	sending          bool
	sendAfterEdit    *passageSendIntent
	child            *passageChild
	width            int
	height           int
	focus            passageFocus
	follow           bool
	book             reading
	window           api.ReviewPage
	latest           api.ReviewPage
	shelf            []api.ReviewCitation
	row              int
	notice           string
	rows             bookRows
	startX           int
	startY           int
	textW            int
	shelfX           int
	shelfY           int
	copyY            int
	drag             bool
	save             bool
	copy             string
	reading          bool
	reveal           *passageReturn
	seekCancel       context.CancelFunc
	seekID           *api.ReviewSeek
}

func openPassageView(ctx context.Context, client *fleetclient.Client, ref fleetclient.Reference, name string) *passageView {
	ctx, cancel := context.WithCancel(ctx)
	p := &passageView{ctx: ctx, cancel: cancel, client: client, ref: ref, name: name, follow: true,
		leave: tea.Quit, stateDir: client.StateDirectory(), shelfX: -1}
	p.readLocal()
	return p
}

func RunManaged(ctx context.Context, client *fleetclient.Client, ref fleetclient.Reference, row fleetclient.Session, input, output *os.File) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pane := openPassageView(ctx, client, ref, row.Name)
	palette := terminalGround(output)
	pane.ground = &palette
	pane.cwd, pane.profile, pane.parent = row.CWD, row.Agent.Profile, row.Parent
	_, err := tea.NewProgram(pane, tea.WithContext(ctx), tea.WithInput(input), tea.WithOutput(output), tea.WithColorProfile(palette.profile)).Run()
	return err
}

func (p *passageView) Init() tea.Cmd {
	return tea.Batch(p.ground.probe(), p.read(passageLatest, "", nil), p.readCheckout())
}

func (p *passageView) tick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return passageTick{p} })
}

func (p *passageView) read(kind passageReadKind, cursor string, seek *api.ReviewSeek) tea.Cmd {
	request := pageRequest(p.ref, "conversation", nil, cursor)
	request.Conversation = p.latest.Conversation
	ctx := p.ctx
	if kind == passageLatest {
		request.Latest = true
		request.Since = p.latest.Revision
	} else if seek != nil {
		request.Seek = seek
		ctx, p.seekCancel = context.WithCancel(ctx)
		p.seekID = seek
	} else {
		p.reading = true
	}
	generation := p.windowGeneration
	return func() tea.Msg {
		var page api.ReviewPage
		err := p.client.Review(ctx, p.ref.Machine, http.MethodPost, "/v1/review-pages", request, &page)
		return passageRead{view: p, kind: kind, req: request, page: page, window: generation, err: err}
	}
}

func (p *passageView) accept(r passageRead) tea.Cmd {
	if r.view != p {
		return nil
	}
	if r.kind == passageOlder || r.kind == passageNewer {
		p.reading = false
		if r.window != p.windowGeneration {
			return nil
		}
	}
	if r.req.Seek != nil {
		if r.req.Seek != p.seekID {
			return nil
		}
		p.seekCancel()
		p.seekID, p.seekCancel = nil, nil
	}
	if r.err != nil {
		var failure *fleetclient.Failure
		if errors.As(r.err, &failure) {
			switch failure.Code {
			case "TerminalTargetChanged", "SessionNotFound", "SessionIdentityMismatch":
				if r.kind == passageLatest {
					p.checkoutTargetGone()
				}
				p.notice = "source offline"
			case "ReviewPositionUnavailable":
				p.notice = "original position unavailable"
			case "PassageProtocolMismatch", "PassageWorkerMismatch", "ReviewSourceBusy", "ReviewWindowExpired":
				p.notice = failure.Message
			default:
				p.notice = "source offline"
			}
		}
		if r.kind == passageLatest {
			return p.tick()
		}
		return nil
	}
	switch r.kind {
	case passageLatest:
		if r.page.Editor != nil && p.latest.Editor != nil && r.page.Epoch == p.latest.Epoch &&
			r.page.Editor.Revision < p.latest.Editor.Revision {
			r.page.Editor, r.page.EditorRevision = p.latest.Editor, p.latest.EditorRevision
		}
		finished := p.latest.Activity == "working" && r.page.Activity != "" && r.page.Activity != "working"
		p.latest = r.page
		p.observeEditor(r.page.Editor)
		var bindings tea.Cmd
		if p.follow && !p.drag && !r.page.Unchanged {
			p.showPage(r.page, true)
			bindings = p.readBindings()
		}
		var checkout tea.Cmd
		if finished || p.gitTargetMissing {
			p.gitTargetMissing = false
			checkout = p.readCheckout()
		}
		return tea.Batch(p.tick(), p.flushEditor(), bindings, checkout)
	case passageOlder, passageNewer:
		p.showPage(r.page, r.kind == passageOlder)
		return p.readBindings()
	case passageSeal, passageJump:
		switch r.page.SeekState {
		case "finding":
			seek := *r.req.Seek
			seek.Continuation = r.page.Continuation
			p.notice = "finding original…"
			return p.read(r.kind, "", &seek)
		case "found":
			if r.kind == passageSeal && r.page.Citation != nil {
				p.shelf = append(p.shelf, *r.page.Citation)
				p.row, p.focus = len(p.shelf)-1, passageShelf
				p.notice = ""
				return nil
			}
			if r.kind == passageJump {
				before := passageReturn{p.book, p.window, p.focus, p.follow}
				p.showPage(r.page, false)
				if p.highlight(r.req.Seek.Parts) {
					p.reveal, p.follow, p.focus = &before, false, passageConversation
					p.notice = ""
					return p.readBindings()
				}
				p.book, p.window = before.book, before.window
			}
		}
		p.notice = "original position unavailable"
	}
	return nil
}

func (p *passageView) showPage(page api.ReviewPage, atEnd bool) {
	p.window = page
	p.book = capturedPage(page)
	if atEnd && len(p.book.page.Blocks) > 0 {
		last := len(p.book.page.Blocks) - 1
		p.book.top = bookPos{last, len(p.book.page.Blocks[last].VisibleText)}
	}
}

func (p *passageView) highlight(parts []api.ReviewAnchor) bool {
	var first, last bookPos
	for i, part := range parts {
		found := false
		for j, block := range p.book.page.Blocks {
			end := block.StartByte + len(block.VisibleText)
			if block.Source != part.Source || part.StartByte < block.StartByte || part.EndByte > end {
				continue
			}
			if i == 0 {
				first = bookPos{j, part.StartByte - block.StartByte}
			}
			last = bookPos{j, part.EndByte - block.StartByte}
			found = true
			break
		}
		if !found {
			return false
		}
	}
	p.book.anchor, p.book.caret, p.book.top = first, last, first
	return len(parts) != 0
}

func (p *passageView) saveSelection() tea.Cmd {
	var parts []api.ReviewAnchor
	total := 0
	for selected := range p.book.selected {
		block := p.book.page.Blocks[selected.block]
		if !block.Sealed || block.Source.Kind != "item" {
			p.notice = "wait for the reply to finish"
			return nil
		}
		excerpt := block.VisibleText[selected.start:selected.end]
		total += len(excerpt)
		parts = append(parts, api.ReviewAnchor{
			Source: block.Source, StartByte: block.StartByte + selected.start,
			EndByte: block.StartByte + selected.end, Text: excerpt,
		})
	}
	if len(parts) == 0 {
		return nil
	}
	if total+len(parts)-1 > api.ReviewTextLimit {
		p.notice = "select a shorter passage"
		return nil
	}
	cancel := p.cancelSeek()
	p.notice = "saving passage…"
	return tea.Batch(cancel, p.read(passageSeal, "", &api.ReviewSeek{Seal: true, Parts: parts}))
}

func (p *passageView) jump(citation api.ReviewCitation) tea.Cmd {
	if len(citation.Parts) == 0 {
		return nil
	}
	cancel := p.cancelSeek()
	p.windowGeneration++
	source := citation.Parts[0].Source
	scope := p.latest.Conversation
	if scope == nil || !scope.MatchesAccount(source.Provider, source.Account) || source.Thread != scope.Thread {
		return tea.Batch(cancel, p.resolveCitation(citation))
	}
	p.notice = "finding original…"
	return tea.Batch(cancel, p.read(passageJump, "", &api.ReviewSeek{Parts: citation.Parts}))
}

func (p *passageView) scroll(delta int) tea.Cmd {
	if len(p.book.page.Blocks) == 0 || p.drag {
		return nil
	}
	area := p.book.window(p.textW, p.book.top, max(1, min(p.height, absDelta(delta))))
	at := area.rowOf(p.book.top)
	next := at + delta
	if !p.reading {
		switch {
		case next < 0 && p.window.OlderCursor != "":
			p.follow = false
			return p.read(passageOlder, p.window.OlderCursor, nil)
		case next > len(area)-1 && p.window.NewerCursor != "":
			p.follow = false
			return p.read(passageNewer, p.window.NewerCursor, nil)
		}
	}
	p.book.top = area[max(0, min(len(area)-1, next))].pos()
	p.follow = delta > 0 && next >= len(area)-1 && p.window.NewerCursor == "" && p.reveal == nil
	return nil
}

func absDelta(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func (p *passageView) pointer(msg tea.MouseMsg) tea.Cmd {
	hit := p.gitHit
	p.gitHit = nil
	m := msg.Mouse()
	switch event := msg.(type) {
	case tea.MouseWheelMsg:
		if event.Button == tea.MouseWheelUp {
			return p.scroll(-3)
		}
		if event.Button == tea.MouseWheelDown {
			return p.scroll(3)
		}
	case tea.MouseClickMsg:
		if event.Button != tea.MouseLeft {
			return nil
		}
		if hit != nil {
			if hit.generation != p.gitReview || p.checkout == nil || p.checkout.Folder != hit.folder || p.checkout.Repository == nil {
				return nil
			}
			repo := p.checkout.Repository
			if hit.file.Path == "" && repo.Changed > 0 {
				return p.checkoutReview(nil)
			}
			if slices.ContainsFunc(repo.Files, func(row checkout.SizedFile) bool { return row.File == hit.file }) {
				return p.checkoutReview(&hit.file)
			}
			return nil
		}
		for _, chip := range p.chips {
			if m.Y == chip.y && m.X >= chip.x && m.X < chip.x+chip.width {
				return p.jump(chip.citation)
			}
		}
		if p.parentY >= 0 && m.Y == p.parentY && m.X >= p.startX && m.X < p.startX+p.textW {
			return p.returnParent()
		}
		if p.copy != "" && m.X >= p.startX && m.X < p.startX+4 && m.Y == p.copyY {
			return p.copyText()
		}
		if p.shelfX >= 0 && m.X >= p.shelfX && m.Y >= p.shelfY && m.Y < p.shelfY+p.shelfRows {
			p.row, p.focus = p.shelfFirst+m.Y-p.shelfY, passageShelf
			if m.X < p.shelfX+3 {
				return p.jump(p.shelf[p.row])
			}
			return nil
		}
		if m.X >= p.startX && m.Y >= p.composerY && p.composerY >= 0 {
			p.focus = passageEditor
			return nil
		}
		if m.Y < p.startY || m.Y >= p.startY+len(p.rows) || m.X < p.startX || m.X >= p.startX+p.textW {
			return nil
		}
		p.drag = true
		p.save = m.Mod&tea.ModAlt != 0
		p.book.anchor = p.book.atX(p.rows[m.Y-p.startY], m.X-p.startX)
		p.book.caret = p.book.anchor
		p.copy = ""
	case tea.MouseMotionMsg:
		if p.drag && len(p.rows) != 0 {
			row := p.rows[max(0, min(len(p.rows)-1, m.Y-p.startY))]
			p.book.caret = p.book.atX(row, max(0, m.X-p.startX))
		}
	case tea.MouseReleaseMsg:
		if p.drag && event.Button == tea.MouseLeft {
			p.drag = false
			if len(p.rows) != 0 {
				row := p.rows[max(0, min(len(p.rows)-1, m.Y-p.startY))]
				p.book.caret = p.book.atX(row, max(0, m.X-p.startX))
			}
			if p.save {
				return p.saveSelection()
			}
			p.copy = p.book.selectedText()
			if p.copy != "" && len(p.rows) != 0 {
				p.book.top = p.rows[0].pos()
				p.follow = false
			}
		}
	}
	return nil
}

type passageClipboardError struct{ err error }

func (p *passageView) copyText() tea.Cmd {
	if command := viewerCopy(p.ctx, p.copy); command != nil {
		return command
	}
	p.notice = "clipboard unavailable in this terminal"
	return nil
}

func (p *passageView) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if p.diff != nil {
		switch value := msg.(type) {
		case tea.KeyPressMsg:
			if value.String() == "esc" || value.String() == "q" || value.String() == "ctrl+c" {
				p.diff = nil
				return p, nil
			}
			_, command := p.diff.Update(msg)
			return p, command
		case tea.MouseMsg:
			_, command := p.diff.Update(msg)
			return p, command
		case checkoutMore, passageClipboardError:
			_, command := p.diff.Update(msg)
			return p, command
		case tea.WindowSizeMsg:
			p.diff.Update(msg)
		}
	}
	switch event := msg.(type) {
	case tea.RawMsg, tea.ForegroundColorMsg, tea.BackgroundColorMsg, uv.PrimaryDeviceAttributesEvent, groundExpired:
		_, cmd := p.ground.observe(p.ctx, msg)
		return p, cmd
	case tea.WindowSizeMsg:
		wasWide := p.width >= compositor.WideColumns
		p.width, p.height = event.Width, event.Height
		p.drag = false
		if !wasWide && p.width >= compositor.WideColumns {
			return p, p.readCheckout()
		}
	case passageCheckout:
		return p, p.acceptCheckout(event)
	case passageRead:
		return p, p.accept(event)
	case passageTick:
		if event.view == p {
			var checkout tea.Cmd
			if p.gitLane.flight == 0 && time.Since(p.gitReadAt) >= time.Minute {
				checkout = p.readCheckout()
			}
			return p, tea.Batch(p.read(passageLatest, "", nil), checkout)
		}
	case passageControlAnswer:
		if event.view == p && event.err != nil {
			p.notice = reviewError(event.err)
		}
	case passageSourceResolved:
		return p.acceptResolved(event)
	case passageBindings:
		if event.view == p && p.window.Conversation != nil && *p.window.Conversation == event.scope {
			if p.bindings == nil {
				p.bindings = make(map[api.ReviewBindingItem]api.ReviewBinding)
			}
			for _, binding := range event.items {
				p.bindings[binding.ReviewBindingItem] = binding
			}
		}
	case passageClipboardError:
		if event.err != nil {
			p.notice = "could not copy passage"
		}
	case passageFlush:
		if event.view == p && event.generation == p.editGeneration {
			return p, p.flushEditor()
		}
	case passageEditResponse:
		return p, p.settleEdit(event)
	case passageSendResponse:
		p.settleDelivery(event)
	case passageChildResponse:
		return p, p.handleChild(event)
	case passageOpened:
		if event.from == p {
			p.sendAfterEdit = nil
			next := openPassageView(p.ctx, p.client, event.ref, event.name)
			p.retireCheckout()
			next.ground = p.ground
			next.cwd, next.profile, next.parent = event.cwd, event.profile, event.parent
			next.width, next.height, next.leave, next.previous = p.width, p.height, p.leave, p
			return next, next.Init()
		}
	case passageBack:
		if p.previous != nil {
			previous := p.previous
			p.retireCheckout()
			previous.width, previous.height = p.width, p.height
			p.cancel()
			return previous, previous.Init()
		}
	case tea.MouseMsg:
		return p, p.pointer(event)
	case tea.PasteMsg:
		if p.focus == passageEditor && (p.child == nil || p.child.field == childQuestion && !p.child.preview) {
			return p, p.insertText(event.Content)
		}
	case tea.KeyPressMsg:
		return p, p.key(event)
	}
	return p, nil
}

func (p *passageView) key(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "ctrl+c":
		return p.interrupt()
	case "alt+i":
		p.showInteraction()
		return nil
	case "alt+x":
		return p.cancelPending()
	case "alt+enter":
		return p.retryPending()
	case "alt+u":
		return p.freshDraft()
	case "alt+n":
		if len(p.local.Note) != 0 {
			p.note, p.child, p.focus = true, nil, passageEditor
		}
		return nil
	case "alt+a":
		if p.local.Child != nil || p.local.LastChild != nil {
			return p.ask(api.ReviewCitation{})
		}
		return nil
	}
	if p.answer != nil {
		return p.answerKey(key)
	}
	if p.child != nil && p.focus == passageEditor {
		if handled, command := p.childKey(key); handled {
			return command
		}
	}
	switch key.String() {
	case "ctrl+]":
		p.sendAfterEdit = nil
		if p.previous != nil {
			return func() tea.Msg { return passageBack{} }
		}
		return p.leave
	case "esc":
		p.sendAfterEdit = nil
		if p.seekCancel != nil {
			p.notice = ""
			return p.cancelSeek()
		}
		if p.jumpBack {
			return func() tea.Msg { return passageBack{} }
		}
		if back := p.reveal; back != nil {
			p.book, p.window, p.focus, p.follow = back.book, back.window, back.focus, back.follow
			p.reveal = nil
			return nil
		}
		if p.focus == passageEditor {
			if len(p.shelf) != 0 {
				p.focus = passageShelf
				return nil
			}
			if p.previous != nil {
				return func() tea.Msg { return passageBack{} }
			}
			return p.leave
		}
		p.focus = passageEditor
		return nil
	case "ctrl+up":
		p.focus = passageConversation
		return nil
	case "ctrl+right":
		if len(p.shelf) != 0 {
			p.focus = passageShelf
		}
		return nil
	case "pgup":
		return p.scroll(-max(1, len(p.rows)-1))
	case "pgdown":
		return p.scroll(max(1, len(p.rows)-1))
	}
	switch p.focus {
	case passageShelf:
		if len(p.shelf) == 0 {
			return nil
		}
		switch key.String() {
		case "up":
			p.row = max(0, p.row-1)
		case "down":
			p.row = min(len(p.shelf)-1, p.row+1)
		case "x":
			p.shelf = append(p.shelf[:p.row], p.shelf[p.row+1:]...)
			p.row = max(0, min(len(p.shelf)-1, p.row))
		case "j":
			return p.jump(p.shelf[p.row])
		case "q", "n":
			p.child = nil
			p.note, p.focus = key.String() == "n", passageEditor
			_, caret := p.editorText()
			citation := p.shelf[p.row]
			return p.changeEditor(*caret, *caret, []api.ReviewSegment{{Citation: &citation}})
		case "a":
			return p.ask(p.shelf[p.row])
		}
	case passageEditor:
		return p.editKey(key)
	case passageConversation:
		switch key.String() {
		case "up", "down", "left", "right", "shift+up", "shift+down", "shift+left", "shift+right":
			p.moveCaret(key.String())
		case "enter":
			return p.saveSelection()
		}
	}
	return nil
}

func (p *passageView) moveCaret(key string) {
	if len(p.book.page.Blocks) == 0 {
		return
	}
	caret := p.book.caret
	plain := strings.TrimPrefix(key, "shift+")
	if plain == "up" || plain == "down" {
		rows := p.book.window(p.textW, caret, 1)
		at := rows.rowOf(caret)
		step := -1
		if plain == "down" {
			step = 1
		}
		caret = rows[max(0, min(len(rows)-1, at+step))].pos()
	} else {
		text := p.book.page.Blocks[caret.block].VisibleText
		if plain == "left" {
			if caret.offset > 0 {
				caret.offset = prevByte(text, caret.offset)
			} else if caret.block > 0 {
				caret.block--
				caret.offset = len(p.book.page.Blocks[caret.block].VisibleText)
			}
		} else if caret.offset < len(text) {
			caret.offset = nextByte(text, caret.offset)
		} else if caret.block+1 < len(p.book.page.Blocks) {
			caret.block++
			caret.offset = 0
		}
	}
	p.book.caret, p.book.top, p.follow = caret, caret, false
	if plain == key {
		p.book.anchor = caret
	}
}
