package sessionui

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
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
	passageWorkLatest
	passageQueueEdit
	passageUsageLimits
)

type passageRendered struct{ view *passageView }

type passageRead struct {
	view   *passageView
	kind   passageReadKind
	req    api.ReviewPageRequest
	page   api.ReviewPage
	window uint64
	err    error
}

type passageTick struct {
	view       *passageView
	generation uint64
}
type passageLeave struct{ from *passageView }
type passageBack struct {
	from    *passageView
	history *passageHistory
}

type passageReturn struct {
	book   reading
	window api.ReviewPage
	focus  passageFocus
	follow bool
}

type passageChip struct {
	x, y, width int
	citation    api.ReviewCitation
	quote       *api.ReviewComment
}

type passageCheckoutHit struct {
	folder     string
	generation uint64
	file       api.ReviewFile // zero for the heading
}

type passageView struct {
	keptCodeNote      string // note of a quote whose reader closed under it
	clickedFigure     *passageFigureButton
	figureButton      passageFigureButton
	promptHit         promptHint
	promptClick       promptHint
	triage            *triageNotice
	pasteTarget       string
	pasteSequence     int
	selection         *composerSelection
	plainPaste        bool
	outputActions     *passageOutputActions
	linkedFile        *linkedFileView
	promptEdit        *selectedPrompt
	shellHit          shellViewport
	terminalDrawer    *passageTerminal
	lifecycle         *lifecycleMenu
	shortcutsOpen     bool
	stashPicker       *passageStashPicker
	speechHelper      string
	speechConfirm     bool
	speech            *speechCapture
	speechDraft       *dictationDraft
	speechText        string
	speechTop         int
	rootPainted       bool
	appPainted        string
	appRun            string
	appAttempted      string
	appReadID         string
	appReadFlight     string
	pollGeneration    uint64
	lastMaintenance   time.Time
	readPainted       string
	readAttempted     string
	blurred           bool
	transcript        *passageTranscript
	work              *passageWorkPanel
	detail            *passageDetail
	workCurrent       bool
	workBusy          bool
	sideChatBusy      bool
	switchBusy        bool
	switchChoices     []api.Profile
	switchRow         int
	workNotice        string
	windowGeneration  uint64
	checkout          *checkout.Report
	diff              *checkoutDiff
	ground            *ground
	gitHit            *passageCheckoutHit
	gitHeadingY       int
	gitShelfWidth     int
	gitError          string
	gitReadAt         time.Time
	gitLane           lane
	gitReview         uint64
	gitTargetMissing  bool
	gitFiles          map[int]api.ReviewFile
	gitCopyReview     pointerTarget
	seekGeneration    uint64
	journal           string
	journalSaved      bool
	answer            *api.ReviewInteraction
	answerTarget      api.ReviewTarget
	answerEpoch       string
	answerManaged     bool
	answerForm        *passageActionForm
	answerText        string
	answerField       int
	answerChoice      int
	answerTop         int
	answerBusy        string
	answerFeedback    string
	bindings          map[api.ReviewBindingItem]api.ReviewBinding
	searching         bool
	jumpBack          bool
	chips             []passageChip
	shelfFirst        int
	shelfRows         int
	composerY         int
	browser           *model
	familyShelf       passageFamilyShelf
	appViewer         context.CancelFunc
	ctx               context.Context
	cancel            context.CancelFunc
	client            *fleetclient.Client
	ref               fleetclient.Reference
	name              string
	profile           string
	cwd               string
	inventoryCWD      string
	previous          *passageHistory
	leave             func() tea.Msg
	stateDir          string
	local             passageEditorState
	localUnavailable  bool
	note              bool
	editGeneration    uint64
	editing           bool
	sending           bool
	queueReadInFlight bool
	sendAfterEdit     *passageSendIntent
	deliveryArm       freshContextArm
	attachmentPicker  *passageAttachmentPicker
	attachmentPreview *attachmentPreview
	workspacePicker   *passageWorkspacePicker
	threadPicker      *passageThreadPicker
	inputHistory      *passageInputHistory
	child             *passageChild
	width             int
	height            int
	focus             passageFocus
	follow            bool
	book              reading
	window            api.ReviewPage
	latest            api.ReviewPage
	shelf             []api.ReviewCitation
	row               int
	notice            string
	rows              bookRows
	startX            int
	startY            int
	textW             int
	shelfX            int
	shelfY            int
	copyY             int
	drag              bool
	save              bool
	copy              string
	reading           bool
	latestReading     bool
	latestFailure     string
	reveal            *passageReturn
	seekCancel        context.CancelFunc
	seekRequest       *api.ReviewPageRequest
	inspectionTop     int
}

func openPassageView(ctx context.Context, client *fleetclient.Client, ref fleetclient.Reference, name string) *passageView {
	ctx, cancel := context.WithCancel(ctx)
	p := &passageView{triage: &triageNotice{}, ctx: ctx, cancel: cancel, client: client, ref: ref, name: name, follow: true,
		leave: tea.Quit, stateDir: client.StateDirectory(), shelfX: -1, speechHelper: localDesktopHelper("skid-apple-speech")}
	return p
}

// Only a rendered full conversation can acknowledge the completion it saw.
// List polling, search, background windows and child work never touch read state.
type appReadReply struct {
	view     *passageView
	id       string
	revision string
	err      error
}

func (p *passageView) acknowledgeDisplayed() tea.Cmd {
	revision := p.readPainted
	page := p.window
	if !p.visible() || p.blurred || page.Conversation == nil {
		return nil
	}
	appRead := p.acknowledgeApp(page)
	if revision == "" || revision == p.readAttempted || revision != page.ReadRevision ||
		p.profile == "" || p.cwd == "" || page.Conversation.Provider != "Codex" {
		return appRead
	}
	p.readAttempted = revision
	request := api.AgentConversationAction{Profile: p.profile, CWD: p.cwd, Conversation: *page.Conversation, Operation: "thread.read", Revision: revision}
	return tea.Batch(appRead, func() tea.Msg {
		_, _ = p.client.ChangeConversation(p.ctx, p.ref.Machine, newUUID(), request)
		return nil
	})
}

// A manual rewind stays unread until a new visit or a different completion.
func (p *passageView) acknowledgeApp(page api.ReviewPage) tea.Cmd {
	life := page.Lifecycle
	revision := p.appPainted
	if life == nil || life.Read == nil || revision == "" || revision != life.CompletedRevision || page.Conversation == nil {
		return nil
	}
	if p.appRun != life.LatestRunID {
		p.appRun, p.appAttempted, p.appReadID = life.LatestRunID, revision, ""
		if !*life.Read {
			p.appReadID = newUUID()
		}
	}
	if *life.Read || p.appAttempted != revision || p.appReadFlight != "" || p.appReadID == "" {
		return nil
	}
	id, thread := p.appReadID, page.Conversation.Thread
	p.appReadFlight = id
	return func() tea.Msg {
		_, err := p.client.ConversationLifecycle(p.ctx, p.ref.Machine, thread, id, &api.AppLifecycleChange{Operation: "mark-read", CompletedRevision: revision})
		return appReadReply{view: p, id: id, revision: revision, err: err}
	}
}

func (p *passageView) Init() tea.Cmd {
	return tea.Batch(p.read(passageLatest, "", nil), p.readCheckout())
}

func (p *passageView) tick() tea.Cmd {
	delay := time.Second
	if p.visible() && p.workCurrent && !p.blurred && p.follow && p.rootPainted &&
		(p.sending || p.latest.Activity == "working" && !p.hasBlockingInteraction()) {
		delay = 100 * time.Millisecond
	}
	p.pollGeneration++
	generation := p.pollGeneration
	return tea.Tick(delay, func(time.Time) tea.Msg { return passageTick{p, generation} })
}

func (p *passageView) read(kind passageReadKind, cursor string, seek *api.ReviewSeek) tea.Cmd {
	workID := ""
	if kind != passageLatest {
		workID = p.window.WorkID
	}
	return p.readScoped(kind, cursor, seek, workID)
}

func (p *passageView) readScoped(kind passageReadKind, cursor string, seek *api.ReviewSeek, workID string) tea.Cmd {
	request := pageRequest(p.ref, "conversation", nil, cursor)
	request.Conversation = p.latest.Conversation
	if saved := p.local.Recipient; request.Conversation == nil && saved != nil && saved.valid(p.ref) {
		request.Conversation = &saved.Conversation
	}
	request.WorkID = workID
	if workID != "" {
		scope := p.latest
		if p.work == nil && kind != passageJump && p.window.WorkID == workID {
			scope = p.window
		}
		request.Conversation, request.Epoch = scope.Conversation, scope.Epoch
	}
	if kind == passageLatest {
		if p.latestReading {
			return nil
		}
		p.latestReading = true
		request.Latest = true
		request.Since = p.latest.Revision
		request.Delta = request.Since != "" && p.candidatePage()
	} else if kind == passageWorkLatest || kind == passageQueueEdit {
		request.Latest = true
	} else if seek != nil {
		request.Seek = seek
	} else {
		p.reading = true
	}
	return p.readPage(kind, request)
}

func (p *passageView) readPage(kind passageReadKind, request api.ReviewPageRequest) tea.Cmd {
	ctx := p.ctx
	if request.Seek != nil {
		ctx, p.seekCancel = context.WithCancel(ctx)
		p.seekRequest = &request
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
	if r.kind == passageLatest {
		p.latestReading = false
	}
	if r.kind == passageOlder || r.kind == passageNewer {
		p.reading = false
	}
	if (r.kind == passageOlder || r.kind == passageNewer || r.kind == passageWorkLatest || r.kind == passageQueueEdit || r.kind == passageUsageLimits) && r.window != p.windowGeneration {
		return nil
	}
	if r.kind == passageUsageLimits {
		if p.work == nil || p.work.detail != "usage limits" {
			return nil
		}
		profile := r.page.UsageLimits
		if r.err != nil || profile == nil || r.page.Target == nil || p.latest.Target == nil ||
			*r.page.Target != *p.latest.Target || r.page.Conversation == nil || r.req.Conversation == nil ||
			*r.page.Conversation != *r.req.Conversation || r.req.Epoch != r.page.Epoch || p.latest.Epoch != r.page.Epoch ||
			profile.Key != r.page.Target.Profile || profile.Provider != r.page.Target.Foreground.Provider {
			p.work.limits = []string{"allowance unavailable for this account"}
			return nil
		}
		p.work.limits = ConversationUsageLines(*profile, p.browser.now)
		if profile.State == api.QuotaReady && strings.EqualFold(api.TrimPromptText(p.plainComposerText()), "/usage-limits") {
			words, _ := p.editorText()
			return p.changeEditor(0, passageDraftSize(*words), nil)
		}
		return nil
	}
	if r.req.Seek != nil {
		if p.seekRequest == nil || r.req.Seek != p.seekRequest.Seek {
			return nil
		}
		p.seekCancel()
		p.seekRequest, p.seekCancel = nil, nil
	}
	if r.err == nil && (!p.matchesWorkPage(r.page, r.req) ||
		(r.kind == passageWorkLatest || r.kind == passageQueueEdit) && (p.latest.Epoch != r.req.Epoch || p.latest.Conversation == nil ||
			r.req.Conversation == nil || *p.latest.Conversation != *r.req.Conversation)) {
		r.err = &fleetclient.Failure{Code: "ReviewWorkScopeUnavailable", Message: "work output identity changed"}
	}
	if r.kind == passageQueueEdit {
		if p.work == nil || p.work.confirm == nil || p.work.confirm.offer.Target != r.req.WorkID {
			return nil
		}
		row := r.page.QueuedMessage
		if r.err != nil || row == nil {
			p.work.confirm = nil
			p.workNotice = "queued message changed · choose it again"
			return nil
		}
		confirm := p.work.confirm
		confirm.queueBase = row.Digest
		confirm.form.values = map[string]string{"text": row.Text}
		confirm.form.caret = len(row.Text)
		if row.RichEdit {
			confirm.openQueueEdit(*row)
		}
		return nil
	}
	if r.kind == passageLatest {
		p.latestFailure = ""
		if r.err != nil {
			p.latestFailure = "offline"
		}
	}
	if r.err != nil {
		if r.kind == passageLatest {
			p.workCurrent = false
		}
		var failure *fleetclient.Failure
		if errors.As(r.err, &failure) {
			switch failure.Code {
			case "TerminalTargetChanged", "SessionNotFound", "SessionIdentityMismatch":
				if r.kind == passageLatest {
					p.checkoutTargetGone()
				}
				p.notice = "source offline"
				if failure.Code == "TerminalTargetChanged" && p.local.Recipient != nil && r.kind == passageLatest {
					p.latestFailure, p.notice = "source changed", "saved draft kept for its original session"
				}
			case "ReviewPositionUnavailable":
				p.notice = "original position unavailable"
			case "PassageProtocolMismatch", "PassageWorkerMismatch", "ReviewSourceBusy", "ReviewWindowExpired", "ReviewWorkScopeUnavailable":
				if r.kind == passageLatest {
					p.latestFailure = "unavailable"
				}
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
		previous, next := p.latest, &r.page
		p.workCurrent = next.Target != nil && next.Epoch != "" && next.Session == p.ref.SessionRef() &&
			next.Target.Session == next.Session && next.Target.PaneID == p.ref.PaneID
		sameLive := p.workCurrent && previous.Target != nil && *next.Target == *previous.Target
		samePane := next.Session == p.ref.SessionRef() && next.Session == previous.Session &&
			next.Target == nil && previous.Target == nil && next.Activity == "offline" && previous.Activity == "offline"
		same := (sameLive || samePane) && next.Conversation != nil && previous.Conversation != nil &&
			*next.Conversation == *previous.Conversation && next.Epoch != "" && next.Epoch == previous.Epoch
		if next.Unchanged || next.RetainBlocks != nil || next.BaseRevision != "" {
			valid := same && r.req.Since != "" && r.req.Since == previous.Revision
			switch {
			case next.Unchanged && valid && next.Revision == previous.Revision && next.RetainBlocks == nil && next.BaseRevision == "":
				p.receiveWorktreeDraft(next)
				p.latest.RecalledNotes = next.RecalledNotes
				p.latest.PromptSuggestion = next.PromptSuggestion
				p.latest.Capabilities = next.Capabilities
				p.latest.WorkspaceCWD = next.WorkspaceCWD
				p.latest.ReadRevision = next.ReadRevision
				p.latest.Lifecycle = next.Lifecycle
				p.rememberRecipient()
				if p.visible() && p.follow && !p.drag {
					p.window.ReadRevision = next.ReadRevision
					p.window.Lifecycle = next.Lifecycle
				}
				p.recheckDiff()
				checkout := p.refreshWorkspace(next.WorkspaceCWD)
				if checkout == nil {
					checkout = p.checkoutAfterLatest(false)
				}
				return tea.Batch(p.tick(), p.flushEditor(), checkout)
			case p.workCurrent && !next.Unchanged && valid && r.req.Delta && next.BaseRevision == previous.Revision &&
				next.RetainBlocks != nil && *next.RetainBlocks >= 0 && *next.RetainBlocks <= len(previous.Blocks):
				next.Blocks = append(slices.Clone(previous.Blocks[:*next.RetainBlocks]), next.Blocks...)
			default:
				p.workCurrent = false
				p.latest.Revision = ""
				p.notice = "conversation window changed · refreshing"
				return p.tick()
			}
		}
		if p.notice == "conversation window changed · refreshing" || p.notice == "source offline" {
			p.notice = ""
		}
		if r.page.Editor != nil && p.latest.Editor != nil && r.page.Epoch == p.latest.Epoch &&
			r.page.Editor.Revision < p.latest.Editor.Revision {
			r.page.Editor, r.page.EditorRevision = p.latest.Editor, p.latest.EditorRevision
		}
		finished := p.latest.Activity == "working" && r.page.Activity != "" && r.page.Activity != "working"
		p.latest = r.page
		if p.journal == "" && !p.localUnavailable && p.workCurrent && p.latest.Editor != nil {
			p.readLocal(false)
		}
		p.rememberRecipient()
		if p.answer != nil && p.answer.ResponseMode == "message" && p.answerManaged && next.Activity != "offline" {
			p.answerManaged = p.currentMessageQuestion()
		}
		if picker := p.attachmentPicker; picker != nil && picker.cancelCapture != nil &&
			(!sameLive || next.Epoch != previous.Epoch || picker.question != nil && !p.questionAllowsFiles()) {
			picker.cancelCapture()
		}
		p.pruneQuestions()
		p.recheckDiff()
		p.observeEditor(r.page.Editor)
		p.receiveWorktreeDraft(&r.page)
		var bindings tea.Cmd
		if p.visible() && p.follow && !p.drag {
			p.showPage(r.page, true)
			bindings = p.readBindings()
		}
		var rendered tea.Cmd
		if p.visible() && p.follow && r.page.ReadRevision != "" && r.page.ReadRevision != p.readAttempted {
			rendered = func() tea.Msg { return passageRendered{p} }
		}
		checkout := p.refreshWorkspace(r.page.WorkspaceCWD)
		if checkout == nil {
			checkout = p.checkoutAfterLatest(finished)
		}
		return tea.Batch(p.tick(), p.flushEditor(), bindings, checkout, rendered)
	case passageOlder, passageNewer:
		p.showPage(r.page, r.kind == passageOlder)
		return p.readBindings()
	case passageWorkLatest:
		if p.work != nil {
			if p.work.id != r.req.WorkID {
				return nil
			}
			p.work = nil
		}
		if p.reveal == nil {
			p.reveal = &passageReturn{p.book, p.window, p.focus, p.follow}
		}
		p.showPage(r.page, true)
		p.follow, p.focus, p.notice = false, passageConversation, ""
		if len(r.page.Blocks) == 0 && r.page.WorkInspection == nil {
			p.notice = "no output retained for this work"
		}
	case passageSeal, passageJump:
		switch r.page.SeekState {
		case "finding":
			request := r.req
			seek := *request.Seek
			seek.Continuation = r.page.Continuation
			request.Seek = &seek
			p.notice = "finding original…"
			return p.readPage(r.kind, request)
		case "found":
			if r.kind == passageSeal && r.page.Citation != nil && r.page.Citation.WorkID == r.req.WorkID {
				p.shelf = append(p.shelf, *r.page.Citation)
				p.row, p.focus = len(p.shelf)-1, passageShelf
				p.notice = ""
				return nil
			}
			if r.kind == passageJump {
				before := passageReturn{p.book, p.window, p.focus, p.follow}
				p.showPage(r.page, false)
				if p.highlight(r.req.Seek.Parts) {
					if p.reveal == nil {
						p.reveal = &before
					}
					p.follow, p.focus = false, passageConversation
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

func (p *passageView) matchesWorkPage(page api.ReviewPage, request api.ReviewPageRequest) bool {
	if page.WorkID != request.WorkID {
		return false
	}
	if inspect := page.WorkInspection; inspect != nil && (request.WorkID == "" || !request.Latest ||
		!inspect.Matches(request.WorkID) || len(page.Blocks) != 0 || page.Citation != nil ||
		page.OlderCursor != "" || page.NewerCursor != "") {
		return false
	}
	return request.WorkID == "" || page.Session == p.ref.SessionRef() &&
		request.Conversation != nil && page.Conversation != nil && *request.Conversation == *page.Conversation &&
		(request.Epoch == "" || page.Epoch == request.Epoch) &&
		!slices.ContainsFunc(page.Blocks, func(block api.ReviewBlock) bool { return block.WorkID != request.WorkID })
}

func (p *passageView) showPage(page api.ReviewPage, atEnd bool) {
	if p.window.WorkID != page.WorkID || page.WorkInspection == nil {
		p.inspectionTop = 0
	}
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
	p.sendAfterEdit = nil
	cancel := p.cancelSeek()
	p.windowGeneration++
	source := citation.Parts[0].Source
	if source.Kind == "terminal" && p.latest.Conversation != nil {
		p.detail = &passageDetail{title: "terminal excerpt · " + citation.Route.Handle() + " pane " + displaytext.SingleLine(source.PaneID), conversation: *p.latest.Conversation, epoch: p.latest.Epoch, block: &api.ReviewBlock{VisibleText: citation.Text}}
		return cancel
	}
	scope := p.latest.Conversation
	if scope == nil || !scope.MatchesAccount(source.Provider, source.Account) || source.Thread != scope.Thread {
		return tea.Batch(cancel, p.resolveCitation(citation))
	}
	p.notice = "finding original…"
	return tea.Batch(cancel, p.readScoped(passageJump, "", &api.ReviewSeek{Parts: citation.Parts}, citation.WorkID))
}

func (p *passageView) scroll(delta int) tea.Cmd {
	if p.window.WorkInspection != nil {
		p.inspectionTop = max(0, p.inspectionTop+delta)
		return nil
	}
	if len(p.book.page.Blocks) == 0 || p.drag {
		return nil
	}
	area := p.book.window(p.textW-p.speakerWidth(), p.book.top, max(1, min(p.height, absDelta(delta))))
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
	painted := p.familyShelf.painted
	p.familyShelf.painted = passageHit{}
	if p.work != nil || p.answer != nil {
		p.familyShelf.press = passageHit{}
		return nil
	}
	switch event := msg.(type) {
	case tea.MouseWheelMsg:
		if p.familyShelf.tree != nil && p.onShelf(m.X) {
			if event.Button == tea.MouseWheelDown {
				return p.treeKey("down")
			}
			if event.Button == tea.MouseWheelUp {
				return p.treeKey("up")
			}
			return nil
		}
		if event.Button == tea.MouseWheelUp {
			return p.scroll(-3)
		}
		if event.Button == tea.MouseWheelDown {
			return p.scroll(3)
		}
	case tea.MouseClickMsg:
		p.familyShelf.press = passageHit{}
		p.familyShelf.pressChanged = false
		if event.Button != tea.MouseLeft {
			return nil
		}
		if p.promptClick.text.RunID != "" {
			if p.promptClick == p.promptHit {
				cmd, _ := p.takePrompt(false)
				return cmd
			}
			return nil
		}
		if hit := hitFamily(p.familyShelf.hits, m.X, m.Y); hit.target.kind != 0 || painted.target.kind != 0 {
			if hit != painted {
				p.notice = listingChanged
				return nil
			}
			p.familyShelf.press = painted
			return nil
		}
		if p.familyShelf.tree != nil {
			if !p.onShelf(m.X) {
				p.familyShelf.tree = nil
			}
			return nil
		}
		if hit != nil {
			if hit.generation != p.gitReview || p.checkout == nil || p.checkout.Folder != hit.folder || p.checkout.Repository == nil || !p.onShelf(m.X) {
				return nil
			}
			repo := p.checkout.Repository
			if hit.file.Path == "" && m.Y == p.gitHeadingY && repo.Changed > 0 {
				return p.checkoutReview(nil)
			}
			if file, ok := p.gitFiles[m.Y]; ok && file == hit.file && slices.ContainsFunc(repo.Files, func(row checkout.SizedFile) bool { return row.File == file }) {
				return p.checkoutReview(&file)
			}
			return nil
		}
		for _, chip := range p.chips {
			if m.Y == chip.y && m.X >= chip.x && m.X < chip.x+chip.width {
				if chip.quote != nil {
					p.openCodeQuote(*chip.quote)
					return nil
				}
				return p.jump(chip.citation)
			}
		}
		if p.copy != "" && m.X >= p.startX && m.X < p.startX+4 && m.Y == p.copyY {
			return p.copyText()
		}
		if p.onShelf(m.X) && m.Y >= p.shelfY && m.Y < p.shelfY+p.shelfRows {
			p.row, p.focus = p.shelfFirst+m.Y-p.shelfY, passageShelf
			p.familyShelf.selected = pointerTarget{}
			if m.X < p.shelfX+3 {
				return p.jump(p.shelf[p.row])
			}
			return nil
		}
		if p.onShelf(m.X) {
			return nil
		}
		if m.X >= p.startX && m.X < p.startX+p.textW && m.Y >= p.composerY && p.composerY >= 0 {
			p.focus = passageEditor
			return nil
		}
		if m.Y < p.startY || m.Y >= p.startY+len(p.rows) || m.X < p.startX+p.speakerWidth() || m.X >= p.startX+p.textW {
			return nil
		}
		p.drag = true
		p.save = m.Mod&tea.ModAlt != 0
		p.book.anchor = p.book.atX(p.rows[m.Y-p.startY], m.X-p.startX-p.speakerWidth())
		p.book.caret = p.book.anchor
		if p.selectedApp() != nil || p.selectedDetailBlock() != nil || p.selectedForkTurn() != "" || p.selectedOutputBlock() != nil {
			p.focus = passageConversation
		}
		p.copy = ""
	case tea.MouseMotionMsg:
		if p.drag && len(p.rows) != 0 {
			row := p.rows[max(0, min(len(p.rows)-1, m.Y-p.startY))]
			p.book.caret = p.book.atX(row, max(0, m.X-p.startX-p.speakerWidth()))
		}
	case tea.MouseReleaseMsg:
		if pressed := p.familyShelf.press; pressed.target.kind != 0 {
			p.familyShelf.press = passageHit{}
			if event.Button != tea.MouseLeft || !pressed.contains(m.X, m.Y) {
				return nil
			}
			p.paint()
			if p.familyShelf.pressChanged || pressed != painted || pressed != hitFamily(p.familyShelf.hits, m.X, m.Y) {
				p.notice = listingChanged
				return nil
			}
			return p.activateFamily(pressed.target)
		}
		if p.drag && event.Button == tea.MouseLeft {
			p.drag = false
			if len(p.rows) != 0 {
				row := p.rows[max(0, min(len(p.rows)-1, m.Y-p.startY))]
				p.book.caret = p.book.atX(row, max(0, m.X-p.startX-p.speakerWidth()))
			}
			// Keep the painted rows under the pointer until the release has been read.
			p.copy = p.book.selectedText()
			if (p.focus == passageConversation || p.copy != "") && len(p.rows) != 0 {
				p.book.top = p.rows[0].pos()
				p.follow = false
			}
			if p.save {
				return p.saveSelection()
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
	if edit := p.local.Edit; edit != nil && edit.Request.RequireIdle {
		switch input := msg.(type) {
		case tea.KeyPressMsg:
			if input.String() != "ctrl+]" {
				p.notice = "finishing stash edit · ctrl+] closes the reader"
				return p, p.flushEditor()
			}
		case tea.PasteMsg, tea.MouseMsg:
			return p, nil
		}
	}
	if p.diff != nil {
		switch value := msg.(type) {
		case tea.KeyPressMsg:
			if p.diff.basePicker != nil {
				return p, p.diff.basePicker.key(p.diff, value)
			}
			if p.diff.quote != nil {
				_, cmd := p.diff.Update(msg)
				return p, cmd
			}
			if value.String() == "esc" || value.String() == "q" || value.String() == "ctrl+c" {
				if p.diff.visualCancel != nil {
					p.diff.visualCancel()
				}
				p.diff = p.diff.parent
				return p, nil
			}
			if p.diff.saved != nil {
				if value.String() == "enter" {
					return p, p.openCurrentLines()
				}
			} else if value.String() == "a" {
				p.startCodeQuote()
				return p, nil
			}
			if p.diff.workspace != "" {
				switch value.String() {
				case "v":
					return p, p.diff.visualPreview()
				case "o", "O", "enter":
					return p, p.openDiffSelection(value.String())
				case "r":
					if pending := p.local.WorkReceipt; pending != nil && pending.Action.Operation == api.ReviewWorkspaceEditorOperation {
						return p, p.workRequest(pending, false)
					}
				}
			}
			_, command := p.diff.Update(msg)
			return p, command
		case tea.MouseMsg:
			if picker := p.diff.basePicker; picker != nil {
				click, ok := value.(tea.MouseClickMsg)
				if ok && click.Button == tea.MouseLeft && !p.diff.loading && click.Y >= 2 && click.Y < p.diff.height-1 {
					matches := picker.matches()
					at := max(0, picker.at-p.diff.height+4) + click.Y - 2
					if at < len(matches) {
						return p, p.diff.fetchBase(matches[at], "")
					}
				}
				return p, nil
			}
			_, command := p.diff.Update(msg)
			return p, command
		case tea.PasteMsg:
			if p.diff.quote != nil {
				_, cmd := p.diff.Update(msg)
				return p, cmd
			}
		case passageClipboardError, filePreviewClosed:
			_, command := p.diff.Update(msg)
			return p, command
		case tea.WindowSizeMsg:
			p.diff.Update(msg)
		}
	}
	switch event := msg.(type) {
	case tea.WindowSizeMsg:
		wasWide := p.width >= compositor.WideColumns
		p.width, p.height = event.Width, event.Height
		if d := p.terminalDrawer; d != nil && d.stage != nil {
			w, h := p.shellDimensions()
			d.stage.Resize(w, h)
		}
		if p.width < compositor.WideColumns {
			p.familyShelf.tree = nil
			p.familyShelf.selected = pointerTarget{}
			if p.focus == passageShelf && len(p.shelf) == 0 {
				p.focus = passageEditor
			}
		}
		p.familyShelf.press = passageHit{}
		p.drag = false
		if !wasWide && p.width >= compositor.WideColumns {
			return p, p.readCheckout()
		}
	case triageBatch:
		event.notice.accept(event)
		if p.lifecycle != nil {
			return p, p.lifecycle.send(nil, true)
		}
	case triageSynced:
		if p.lifecycle != nil {
			return p, p.lifecycle.send(nil, true)
		}
	case lifecycleReply:
		if p.lifecycle == event.menu {
			p.lifecycle.accept(event)
		}
	case passageCheckout:
		return p, p.acceptCheckout(event)
	case passageReviewHandoff:
		if event.err != nil && event.generation == p.gitReview {
			p.gitCopyReview = event.target
			p.gitCopyReview.kind = pointerVisitReview
			p.gitCopyReview.source = fleetclient.Reference{}
			if event.target.kind == pointerCopyReview {
				p.notice = "could not copy pr url"
			}
		}
	case passageRead:
		return p, p.accept(event)
	case codeQuoteResult:
		return p, p.acceptCodeQuote(event)
	case passagePlanDownloaded:
		if p.detail == event.detail {
			if event.err != nil {
				p.notice = "could not download plan · " + event.err.Error()
			} else {
				p.notice = "downloaded " + event.path
			}
		}
	case linkedFileRead:
		if p.linkedFile == event.view {
			event.view.accept(event)
		}
		return p, nil
	case passageFigureRead:
		return p, p.acceptFigure(event)
	case passageDetailRead:
		if p.detail != nil && p.detail == event.detail {
			p.detail.block = event.block
			if button := p.detail.openPublication; button != nil {
				p.detail.openPublication = nil
				if event.err == nil && p.ref == button.ref && p.planCurrent() && event.block != nil &&
					event.block.Detail != nil && *event.block.Detail == button.item {
					if i := slices.Index(event.block.Figures, button.figure); i >= 0 {
						p.detail.figureIndex = i
						_, cmd := p.figureKey("enter")
						return p, cmd
					}
					p.detail.problem = "selected publication changed"
				}
			}
			if event.err == nil && p.detail.plan != nil {
				p.detail.plan.export = event.export
			}
			if event.err != nil {
				p.detail.problem = reviewError(event.err)
			}
		}
	case appReadReply:
		if event.view == p && p.appReadFlight == event.id {
			p.appReadFlight = ""
			if event.err == nil && p.appReadID == event.id && p.appAttempted == event.revision {
				p.appReadID = ""
			}
		}
	case passageRendered:
		if event.view == p {
			return p, p.acknowledgeDisplayed()
		}
	case passageTranscriptResult:
		return p, p.acceptTranscript(event)
	case tea.BlurMsg:
		p.blurred = true
		if p.speech != nil && p.speech.recording && !p.speech.finishing {
			p.cancelDictation()
		}
		p.readPainted, p.readAttempted, p.appPainted, p.appRun = "", "", "", ""
	case tea.FocusMsg:
		p.blurred = false
	case passageTick:
		if event.view == p && event.generation == p.pollGeneration {
			read := p.read(passageLatest, "", nil)
			if time.Since(p.lastMaintenance) < time.Second {
				return p, read
			}
			p.lastMaintenance = time.Now()
			var checkout tea.Cmd
			if p.gitLane.flight == 0 && time.Since(p.gitReadAt) >= time.Minute {
				checkout = p.readCheckout()
			}
			return p, tea.Batch(read, syncTriage(p.ctx, p.client), checkout, p.observeQueuedAttachments(), p.acknowledgeDisplayed())
		}
	case passageQueueReceipts:
		if event.view == p {
			p.settleQueuedAttachments(event)
		}
	case passageQueueStaged:
		if event.view == p && p.work != nil && p.work.confirm == event.confirm {
			event.confirm.queue.staging = false
			if event.err != nil {
				event.confirm.form.problem = event.err.Error()
				return p, nil
			}
			p.work.confirm = nil
			return p, p.confirmWork(*event.confirm, event.args)
		}
		return p, nil
	case passageWorkResult:
		workspaceEditor := p.local.WorkReceipt != nil && p.local.WorkReceipt.Action.Operation == api.ReviewWorkspaceEditorOperation
		receipt := p.selectedPlanReceipt()
		planSave := receipt != nil && receipt.ID == event.id
		cmd := p.settleWork(event)
		if planSave && event.view == p {
			p.notice = p.workNotice
		}
		if workspaceEditor && event.view == p {
			if p.diff != nil {
				p.diff.notice = p.workNotice
			} else {
				p.notice = p.workNotice
			}
		}
		return p, cmd
	case passageQuestionStaged:
		if event.view == p {
			return p, p.finishQuestionUpload(event)
		}
	case passageAnswerResult:
		if event.view == p {
			p.settleAnswer(event)
		}
	case passageControlAnswer:
		if event.view == p && event.err != nil {
			p.notice = reviewError(event.err)
			if p.work != nil {
				p.workNotice = p.notice
			}
		}
	case passageBindings:
		if event.view == p && p.window.Conversation != nil && *p.window.Conversation == event.scope {
			if p.bindings == nil {
				p.bindings = make(map[api.ReviewBindingItem]api.ReviewBinding)
			}
			for _, binding := range event.items {
				p.bindings[binding.ReviewBindingItem] = binding
			}
		}
	case passageAppClosed:
		if event.view == p {
			p.appViewer = nil
			p.notice = ""
			if event.err != nil {
				p.notice = reviewError(event.err)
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
		if event.view == p && p.visible() {
			return p, p.read(passageLatest, "", nil)
		}
	case passageDictation:
		if event.capture == p.speech && event.view == p {
			if event.Recording {
				event.capture.recording = true
				if p.blurred {
					p.cancelDictation()
					return p, nil
				}
				return p, func() tea.Msg { return <-event.capture.events }
			}
			p.speech = nil
			if !p.ownsDictation() {
				p.speechText, p.speechDraft, p.notice = "", nil, "dictation draft changed"
			} else if event.capture.cleaning && event.Error != "" {
				p.notice = event.Error + " · original retained"
			} else if event.capture.cleaning && !p.sameCleanupSelection() {
				p.notice = "draft changed · original retained"
			} else {
				p.speechText, p.speechTop, p.notice = event.Text, 0, event.Error
				if !event.capture.cleaning {
					p.speechDraft.original = event.Text
				}
			}
		}
	case attachmentPreviewRead:
		event.apply()
	case passageAttachmentPicked:
		p.acceptAttachment(event)
	case passageHistoryRead:
		if h := p.inputHistory; h != nil && h == event.picker && h.search == event.search {
			h.loading = false
			h.row, h.list = 0, event.list
			if event.err != nil {
				p.notice = reviewError(event.err)
			}
		}
	case passageHistorySaved:
		if h := p.inputHistory; h != nil && h == event.picker {
			h.saving = false
			switch {
			case event.err != nil:
				p.notice = reviewError(event.err)
			case event.result.State != "applied":
				p.notice = "draft changed · reopen input history"
			case p.latest.Target == nil || *p.latest.Target != h.target || p.latest.Epoch != h.epoch:
				p.inputHistory = nil
			default:
				p.inputHistory = nil
				if latest := p.latest.Editor; latest == nil || latest.Revision <= event.result.Editor.Revision {
					p.latest.Editor, p.latest.EditorRevision = &event.result.Editor, event.result.Editor.Revision
					p.observeEditor(&event.result.Editor)
					p.local.Caret = event.result.Caret
				}
				p.notice = "previous input restored · edit or send"
			}
		}
	case passageThreadResponse:
		p.receiveThreadPicker(event)
		return p, nil
	case passageWorkspaceResponse:
		return p, p.acceptWorkspace(event)
	case passageAttachmentsStaged:
		return p, p.acceptStagedAttachments(event)
	case passageChildResponse:
		return p, p.handleChild(event)
	case forkTrustResponse:
		if p.local.Fork == event.fork {
			p.workBusy = false
			p.workNotice = event.problem
			if event.result != nil {
				previous := event.fork.Trust
				event.fork.Trust = event.result
				if !p.persist() {
					event.fork.Trust = previous
					p.workNotice = p.notice
				}
			}
		}
		return p, nil
	case tea.MouseMsg:
		if p.terminalDrawer != nil {
			p.shellPointer(event, p.shellHit)
			return p, nil
		}
		if p.stashPicker != nil || p.outputActions != nil || p.linkedFile != nil {
			return p, nil
		}
		if p.speechText != "" || p.speechConfirm || p.speech != nil {
			return p, nil
		}
		if pressed := p.clickedFigure; pressed != nil {
			p.clickedFigure = nil
			return p, p.pressFigure(*pressed)
		}
		if detail := p.detail; detail != nil {
			if wheel, ok := event.(tea.MouseWheelMsg); ok {
				switch wheel.Button {
				case tea.MouseWheelUp:
					detail.top = max(0, detail.top-3)
				case tea.MouseWheelDown:
					detail.top += 3
				}
			}
			return p, nil
		}
		if p.inputHistory != nil || p.workspacePicker != nil || p.threadPicker != nil || p.attachmentPicker != nil || p.transcript != nil && p.transcript.mode != "" {
			return p, nil
		}
		return p, p.pointer(event)
	case tea.PasteMsg:
		if p.attachmentPreview != nil {
			return p, nil
		}
		plain := p.takePlainPaste()
		if d := p.terminalDrawer; d != nil {
			if d.mode == "project-edit" && d.project.field < 2 {
				if d.project.field == 0 {
					d.project.draft.Name += displaytext.SingleLine(event.Content)
				} else {
					d.project.draft.Command += strings.ReplaceAll(strings.ReplaceAll(event.Content, "\r\n", "\n"), "\r", "\n")
				}
			} else if d.mode == "live" {
				if err := d.stage.Paste(d.ctx, event.Content); err != nil {
					p.notice = "shell paste unavailable"
				}
			}
			return p, nil
		}
		if p.stashPicker != nil || p.outputActions != nil || p.linkedFile != nil {
			return p, nil
		}
		if p.speechText != "" || p.speechConfirm || p.speech != nil {
			return p, nil
		}
		if p.detail != nil {
			if plan := p.detail.plan; plan != nil && plan.editing {
				plan.typePath(event.Content)
			}
			return p, nil
		}
		if p.threadPicker != nil {
			if picker := p.threadPicker; picker.pulls != nil {
				return p, p.editPullQuery(event.Content, false)
			}
			p.threadPickerText(event.Content)
			return p, nil
		}
		if p.inputHistory != nil {
			return p, p.typeInputHistory(event.Content)
		}
		if p.workspacePicker != nil {
			p.workspaceType(event.Content)
			return p, nil
		}
		if p.transcript != nil && p.transcript.mode != "" {
			p.transcriptInsert(event.Content)
			return p, nil
		}
		if picker := p.attachmentPicker; picker != nil {
			if picker.mime != "" && !picker.loading && !strings.ContainsRune(event.Content, 0) {
				picker.path += event.Content
			}
			return p, nil
		}
		if p.answer != nil {
			p.pasteAnswer(event.Content, plain)
			return p, nil
		}
		if p.work != nil && p.work.confirm != nil {
			confirm := p.work.confirm
			if confirm.queue == nil || !confirm.queue.staging {
				confirm.form.insert(confirm.inputOffer(), event.Content)
			}
			return p, nil
		}
		if p.familyShelf.tree == nil && p.work == nil && p.focus == passageEditor && (p.child == nil || p.child.field == childQuestion && !p.child.preview) {
			return p, p.pasteComposer(event.Content, plain)
		}
	case tea.KeyPressMsg:
		return p, p.key(event)
	}
	return p, nil
}

func (p *passageView) takePlainPaste() bool {
	plain := p.plainPaste
	if plain && p.notice == "next paste stays inline" {
		p.notice = ""
	}
	p.plainPaste = false
	return plain
}

func (p *passageView) key(key tea.KeyPressMsg) tea.Cmd {
	if v := p.linkedFile; v != nil {
		switch key.String() {
		case "esc", "ctrl+]":
			v.cancel()
			p.linkedFile = nil
		case "left":
			v.showText(-1)
		case "right":
			v.showText(1)
		case "enter":
			if v.pin != nil && !p.linkCurrent(v) {
				v.body = "message changed · select it again"
				v.pin = nil
				return nil
			}
			return v.open()
		default:
			v.scroll(key.String(), max(1, p.height-6))
		}
		return nil
	}
	if v := p.attachmentPreview; v != nil {
		if key.String() == "esc" || key.String() == "ctrl+]" {
			v.cancel()
			p.attachmentPreview = nil
		} else {
			v.scroll(key.String(), max(1, p.height-6))
		}
		return nil
	}
	p.takePlainPaste()
	if p.outputActions != nil {
		return p.outputActionKey(key.String())
	}
	if key.String() == "ctrl+z" && p.triage.caption() != "" && p.terminalDrawer == nil && p.lifecycle == nil {
		return p.triage.reverse(p.ctx, p.client)
	}
	if p.promptEdit != nil {
		return p.confirmPromptEdit(key.String())
	}
	if p.terminalDrawer != nil {
		return p.terminalKey(key)
	}
	if p.lifecycle != nil && key.String() != "ctrl+]" {
		cmd, back := p.lifecycle.key(key)
		if back {
			p.lifecycle = nil
		}
		return cmd
	}
	if p.speechConfirm {
		switch key.String() {
		case "enter":
			p.speechConfirm = false
			return p.startDictation()
		case "esc":
			p.speechConfirm = false
		}
		return nil
	}
	if active := p.speech; active != nil {
		switch key.String() {
		case "esc":
			p.cancelDictation()
		case "enter":
			if active.recording && !active.finishing {
				if _, err := active.control.WriteString("finish\n"); err != nil {
					active.cancel()
				}
				active.finishing = true
			}
		}
		return nil
	}
	if p.speechText != "" {
		if !p.ownsDictation() {
			p.speechText, p.speechDraft, p.notice = "", nil, "dictation draft changed"
			return nil
		}
		switch key.String() {
		case "c":
			if p.speechText == p.speechDraft.original {
				return p.cleanDictation()
			}
		case "r":
			p.speechText, p.speechTop, p.notice = p.speechDraft.original, 0, ""
		case "enter":
			if p.speechText != p.speechDraft.original && !p.sameCleanupSelection() {
				p.speechText, p.speechTop, p.notice = p.speechDraft.original, 0, "draft changed · review original"
				return nil
			}
			cmd, inserted := p.tryInsertText(p.speechText)
			if inserted {
				p.speechText, p.speechDraft = "", nil
			}
			return cmd
		case "esc":
			p.speechText, p.speechDraft = "", nil
		case "up", "pgup":
			p.speechTop = max(0, p.speechTop-max(1, p.height-8-len(p.dictationHint())))
		case "down", "pgdown":
			lines := wrapped(displaytext.SingleLine(p.speechText), p.textW)
			room := max(1, p.height-8-len(p.dictationHint()))
			p.speechTop = min(max(0, len(lines)-room), p.speechTop+room)
		}
		return nil
	}
	if p.stashPicker != nil {
		if key.String() != "ctrl+]" {
			return p.stashKey(key.String())
		}
		p.stashPicker = nil
	}
	if p.shortcutsOpen {
		p.shortcutsOpen = false
		for _, choice := range p.shortcuts() {
			if key.String() == string(choice.key) {
				if choice.key == 'h' {
					return p.openHostTerminal()
				}
				if choice.key == 'b' {
					return p.promptStash(true)
				}
				return p.key(tea.KeyPressMsg{Code: choice.key, Mod: tea.ModAlt})
			}
		}
		return nil
	}
	if detail := p.detail; detail != nil {
		if handled, cmd := p.figureKey(key.String()); handled {
			return cmd
		}
		if detail.plan != nil && key.String() != "ctrl+]" {
			if handled, cmd := p.planKey(key); handled {
				return cmd
			}
		}
		switch key.String() {
		case "esc", "ctrl+]":
			p.detail = nil
		case "up":
			detail.top = max(0, detail.top-1)
		case "down":
			detail.top++
		case "pgup":
			detail.top = max(0, detail.top-max(1, p.height-7))
		case "pgdown":
			detail.top += max(1, p.height-7)
		}
		if key.String() != "ctrl+]" {
			return nil
		}
	}
	if p.local.Switch != nil && key.String() != "ctrl+]" && key.String() != "alt+v" && key.String() != "ctrl+g" {
		p.notice = "provider switch pending · option+v checks it"
		return nil
	}
	if len(p.switchChoices) > 0 && key.String() != "ctrl+]" {
		return p.switchKey(key.String())
	}
	if p.threadPicker != nil && key.String() != "ctrl+]" {
		return p.threadPickerKey(key)
	}
	if p.inputHistory != nil && key.String() != "ctrl+]" {
		return p.inputHistoryKey(key)
	}
	if p.workspacePicker != nil && key.String() != "ctrl+]" {
		return p.workspaceKey(key)
	}
	if p.transcript != nil && p.transcript.mode != "" && key.String() != "ctrl+]" {
		return p.transcriptKey(key)
	}
	if p.attachmentPicker != nil && key.String() != "ctrl+]" {
		return p.attachmentKey(key)
	}
	if p.answer != nil && key.String() != "ctrl+]" {
		return p.answerKey(key)
	}
	if p.work != nil && key.String() != "ctrl+]" {
		return p.workKey(key)
	}
	if p.familyShelf.tree != nil {
		return p.treeKey(key.String())
	}
	switch key.String() {
	case "ctrl+s":
		return p.promptStash(false)
	case "ctrl+g":
		p.shortcutsOpen = true
		return nil
	case "ctrl+c":
		p.openWork()
		return nil
	case "alt+m":
		p.speechConfirm = p.speechHelper != "" && p.focus == passageEditor && p.child == nil
		return nil
	case "alt+l":
		if p.latest.Conversation == nil || p.latest.Lifecycle == nil || p.child != nil {
			return nil
		}
		p.lifecycle = &lifecycleMenu{undo: p.triage, ctx: p.ctx, client: p.client, machine: p.ref.Machine, thread: p.latest.Conversation.Thread, current: p.latest.Lifecycle}
		return p.lifecycle.send(nil, true)
	case "alt+v":
		return p.openSwitch()
	case "alt+w":
		if p.answer == nil {
			p.openWork()
		}
		return nil
	case "alt+t":
		p.showTranscript()
		return nil
	case "alt+d":
		return p.openPassageDiff("workspace-diff", api.ReviewWork{})
	case "alt+e":
		return p.openPassageDiff("edits", api.ReviewWork{})
	case "alt+,", "alt+.":
		if state := p.transcript; state != nil {
			step := 1
			if key.String() == "alt+," {
				step = -1
			}
			return p.openTranscriptMatch(state.index + step)
		}
		return nil
	case "alt+i":
		p.showInteraction("")
		return nil
	case "alt+x":
		return p.cancelPending()
	case "alt+enter":
		if p.local.SideChat != nil {
			return p.checkSideChat(false)
		}
		return p.retryPending()
	case "alt+u":
		return p.freshDraft()
	case "alt+c":
		if _, offer := p.returnCompaction(); offer != nil {
			p.toggleKeepHistory()
			return nil
		}
		if arm := p.freshArm(); arm.id != "" && !p.sending && p.local.Delivery == nil {
			p.disarmFresh(arm)
			p.sendAfterEdit = nil
			p.notice = "fresh context canceled"
		}
		return nil
	case "alt+n":
		if p.canOpenNote() {
			p.note, p.focus = !p.note, passageEditor
		}
		return nil
	case "alt+a":
		if p.local.Child != nil || p.local.LastChild != nil {
			return p.ask(api.ReviewCitation{})
		}
		return nil
	case "alt+f":
		if p.focus == passageEditor && p.child == nil {
			p.openAttachmentPicker()
		}
		return nil
	case "alt+#":
		if p.focus == passageEditor && p.canPickPull() {
			return p.openPullPicker(false)
		}
		return nil
	case "alt+k":
		if p.focus == passageEditor && p.child == nil {
			return p.openThreadPicker()
		}
		return nil
	case "alt+q":
		if chip := p.quoteNearCaret(); chip != nil && p.focus == passageEditor {
			p.openCodeQuote(*chip)
		}
		return nil
	case "alt+o":
		return p.launchHostEditor(api.ReviewSource{NewPath: "."})
	case "alt+p":
		if p.focus == passageEditor && p.child == nil {
			return p.openWorkspacePicker()
		}
		return nil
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
			return p.back()
		}
		return p.leave
	case "esc":
		p.sendAfterEdit = nil
		if cmd, handled := p.takePrompt(true); handled {
			return cmd
		}
		p.windowGeneration++
		if p.seekCancel != nil {
			p.notice = ""
			return p.cancelSeek()
		}
		if p.jumpBack {
			return p.back()
		}
		if back := p.reveal; back != nil {
			p.book, p.window, p.focus, p.follow = back.book, back.window, back.focus, back.follow
			p.reveal = nil
			if p.follow {
				p.showPage(p.latest, true)
			}
			p.notice = ""
			return nil
		}
		if p.focus == passageEditor {
			if len(p.shelf) != 0 {
				p.focus = passageShelf
				return nil
			}
			if p.previous != nil {
				return p.back()
			}
			return p.leave
		}
		p.focus = passageEditor
		return nil
	case "ctrl+up":
		if p.follow && len(p.rows) != 0 {
			p.book.caret = p.rows[len(p.rows)-1].pos()
			p.book.anchor, p.book.top, p.follow = p.book.caret, p.rows[0].pos(), false
		}
		p.focus = passageConversation
		return nil
	case "ctrl+right":
		p.focusShelf()
		return nil
	case "pgup", "pgdown":
		step := max(1, len(p.rows)-1)
		if p.window.WorkInspection != nil {
			step = max(1, p.height-8-len(p.dictationHint())-p.startY)
		}
		if key.String() == "pgup" {
			step = -step
		}
		return p.scroll(step)
	}
	switch p.focus {
	case passageShelf:
		if handled, cmd := p.familyKey(key.String()); handled {
			return cmd
		}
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
		case "j", "enter":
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
		case "v":
			return p.openMCPApp()
		case "o":
			if block := p.selectedOutputBlock(); block != nil {
				p.outputActions = &passageOutputActions{block: *block, target: *p.latest.Target, epoch: p.latest.Epoch}
			}
		case "e":
			return p.openPromptEdit()
		case "f":
			return p.forkSelectedTurn()
		case "d":
			return p.openDetail()
		case "r":
			if p.window.WorkID != "" {
				p.windowGeneration++
				return p.readScoped(passageWorkLatest, "", nil, p.window.WorkID)
			}
		case "up", "down", "left", "right", "shift+up", "shift+down", "shift+left", "shift+right":
			if p.window.WorkInspection != nil {
				switch key.String() {
				case "up":
					return p.scroll(-1)
				case "down":
					return p.scroll(1)
				}
				return nil
			}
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
		rows := p.book.window(p.textW-p.speakerWidth(), caret, 1)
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
