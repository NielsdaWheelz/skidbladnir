package sessionui

import (
	"context"
	"net/http"
	"reflect"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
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
	passageSeal
	passageJump
	passageWorkLatest
	passageQueueEdit
	passageUsageLimits
)

type passageRendered struct{ view *passageView }

type passageRead struct {
	composerFence, composerBase uint64
	originEpoch                 string
	currentVisit                bool
	parked                      bool
	view                        *passageView
	live                        *api.LiveTarget
	kind                        passageReadKind
	req                         api.ReviewPageRequest
	page                        api.ReviewPage
	window                      uint64
	err                         error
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
	book    transcriptBook
	window  api.ReviewPage
	focus   passageFocus
	reading *readingTranscript
	copy    string
}

type passageChip struct {
	x, y, width int
	citation    api.ReviewCitation
	quote       *api.ReviewComment
}

type passageView struct {
	keysPaint       passageKeys
	now             func() time.Time
	heardAt         time.Time
	clockTicking    bool
	stoppedRoot     string
	stopID          string
	waiting         []passageActivity
	waitingRow      int
	noteField       bool
	panelHits       map[int]answerHit
	clickedAnswer   answerHit
	clickedWork     func() tea.Cmd
	wheelTranscript bool

	panelFieldHits    []fieldHit
	fieldMouseHandled bool

	keptCodeNote                     string // note of a quote whose reader closed under it
	figureButton                     passageFigureButton
	promptHit                        promptHint
	triage                           *triageNotice
	pasteTarget                      string
	pasteSequence                    int
	mainField                        composerField
	noteComposer                     composerField
	followUpField                    composerField
	childField                       composerField
	childFieldOwner                  *passageChildDraft
	composerHit                      composerHit
	composerDrag                     bool
	outputActions                    *passageOutputActions
	linkedFile                       *linkedFileView
	promptEdit                       *selectedPrompt
	shellHit                         shellViewport
	terminalDrawer                   *passageTerminal
	lifecycle                        *lifecycleMenu
	commandsMenu                     *passageCommandMenu
	modelPicker                      *passageModelPicker
	historyCycle                     *passageHistoryCycle
	historyHint                      *passageHistoryHint
	lastEscape                       time.Time
	stashPicker                      *passageStashPicker
	stashing                         bool
	cancelStash                      *passageCancelStash
	rootPainted                      bool
	appPainted                       string
	appRun                           string
	appAttempted                     string
	appReadID                        string
	appReadFlight                    string
	parkedEpoch                      string
	parkedRoot                       *api.ReviewPage
	pollGeneration                   uint64
	composerFence                    uint64
	composerPolling                  bool
	lastMaintenance                  time.Time
	readPainted                      string
	readAttempted                    string
	blurred                          bool
	transcript                       *passageTranscript
	work                             *passageWorkPanel
	wantedWork                       *passageWorkVisit
	detail                           *passageDetail
	workCurrent                      bool
	workBusy                         bool
	sideChatBusy                     bool
	switchBusy                       bool
	switchChoices                    []api.Profile
	switchRow                        int
	workNotice                       string
	workNoticeFailed                 bool
	editorResult                     *passageWorkReceipt
	editorResultText                 string
	windowGeneration                 uint64
	diff                             *checkoutDiff
	ground                           *ground
	seekGeneration                   uint64
	journal                          string
	journalSaved                     bool
	answer                           *api.ReviewInteraction
	answerTarget                     api.ReviewTarget
	answerEpoch                      string
	answerManaged                    bool
	answerForm                       *passageActionForm
	answerEditors                    []field
	answerField                      int
	answerChoice                     int
	answerTop                        int
	answerBusy                       string
	answerFeedback                   string
	answerFailed                     bool
	bindings                         map[api.ReviewBindingItem]api.ReviewBinding
	searching                        bool
	jumpBack                         bool
	chips                            []passageChip
	composerY                        int
	browser                          *model
	sourceProblem                    string
	workOperation, deliveryOperation statusOperation
	receiptResult                    *statusResult // written while applying one operation’s reply on the UI thread
	pointerHits                      []passageHit
	pointerPress, pointerPainted     passageHit
	pointerPressChanged              bool
	appViewer                        context.CancelFunc
	ctx                              context.Context
	cancel                           context.CancelFunc
	client                           *fleetclient.Client
	ref                              fleetclient.Reference
	tabWriter                        api.PeerForeground
	name                             string
	profile                          string
	cwd                              string
	inventoryCWD                     string
	previous                         *passageHistory
	leave                            func() tea.Msg
	stateDir                         string
	local                            passageEditorState
	localUnavailable                 bool
	note                             bool
	editGeneration                   uint64
	editing                          bool
	sending                          bool
	queueReadInFlight                bool
	keepCompactionItem               string
	sendAfterEdit                    *passageSendIntent
	deliveryArm                      freshContextArm
	attachmentPicker                 *passageAttachmentPicker
	pastedFiles                      *pastedFileOffer
	attachmentPreview                *attachmentPreview
	workspacePicker                  *passageWorkspacePicker
	threadPicker                     *passageThreadPicker
	inputHistory                     *passageInputHistory
	child                            *passageChild
	width                            int
	height                           int
	focus                            passageFocus
	book                             transcriptBook
	window                           api.ReviewPage
	live                             *api.LiveTarget
	visitStore                       api.StoreIncarnation
	visit                            *fleetclient.ManagedVisit
	latest                           api.ReviewPage
	shelf                            []api.ReviewCitation
	row                              int
	rows                             []transcriptRow
	startX                           int
	startY                           int
	textW                            int
	readButtons                      []readingButton
	clickedRead                      readingButton
	pressedRead                      readingButton
	dragStart                        transcriptPos
	quoteDraft                       *readingDraft
	drag                             bool
	save                             bool
	copy                             string
	reading                          *readingTranscript
	transcriptHeight                 int
	latestReading                    bool
	latestFailure                    string
	reveal                           *passageReturn
	seekCancel                       context.CancelFunc
	seekRequest                      *api.ReviewPageRequest
	inspectionTop                    int
	inspectionHeight                 int
}

func (p *passageView) publish(r statusResult) {
	if p.receiptResult != nil {
		*p.receiptResult = r
	} else if p.visible() {
		p.browser.status.publish(r)
	}
}

func (p *passageView) fail(text string) {
	if text != "" {
		p.publish(statusFailure{text})
	}
}

func (p *passageView) receipt(text string) {
	if text != "" {
		p.publish(statusReceipt{text})
	}
}

func (p *passageView) resultText() (string, bool) {
	r := p.browser.status.result()
	if p.receiptResult != nil {
		r = *p.receiptResult
	}
	switch v := r.(type) {
	case statusFailure:
		return v.text, true
	case statusReceipt:
		return v.text, false
	}
	return "", false
}

func (p *passageView) appendResult(suffix string) {
	text, failed := p.resultText()
	p.result(text+suffix, failed)
}

func (p *passageView) result(message string, failed bool) {
	if failed {
		p.fail(message)
	} else {
		p.receipt(message)
	}
}
func openPassageView(ctx context.Context, client *fleetclient.Client, ref fleetclient.Reference, name string) *passageView {
	ctx, cancel := context.WithCancel(ctx)
	p := &passageView{now: time.Now, triage: &triageNotice{}, ctx: ctx, cancel: cancel, client: client, ref: ref, name: name,
		leave: tea.Quit, stateDir: client.StateDirectory()}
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
	if !p.legacyActionsAllowed() || !p.visible() || p.blurred || page.Conversation == nil {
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
	return p.read(passageLatest, "", nil)
}

func (p *passageView) tick() tea.Cmd {
	delay := time.Second
	if p.visible() && p.workCurrent && !p.blurred && p.following() && p.rootPainted &&
		(p.sending || p.latest.Activity == "working" && !p.hasBlockingInteraction()) {
		delay = 100 * time.Millisecond
	}
	p.pollGeneration++
	generation := p.pollGeneration
	return tea.Batch(p.pollComposer(), tea.Tick(delay, func(time.Time) tea.Msg { return passageTick{p, generation} }))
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
		if p.parkedEpoch != "" {
			request.Conversation, request.Since = nil, ""
		}
		request.Delta = request.Since != "" && p.candidatePage()
	} else if kind == passageWorkLatest || kind == passageQueueEdit {
		request.Latest = true
	} else {
		request.Seek = seek
	}
	return p.readPage(kind, request)
}

func (p *passageView) readEpoch() string {
	if p.parkedEpoch != "" {
		return p.parkedEpoch
	}
	return p.latest.Epoch
}

func (p *passageView) readPage(kind passageReadKind, request api.ReviewPageRequest) tea.Cmd {
	ctx := p.ctx
	if request.Seek != nil {
		ctx, p.seekCancel = context.WithCancel(ctx)
		p.seekRequest = &request
	}
	generation, originEpoch := p.windowGeneration, p.readEpoch()
	parked := p.parkedEpoch != ""
	expected := request.Conversation
	appLatest := kind == passageLatest && p.ref.ConversationID != ""
	if appLatest {
		request.Conversation = nil
	}
	live, store := p.live, p.visitStore
	fence, base := p.composerFence, p.latest.ComposerSequence
	return func() tea.Msg {
		var page api.ReviewPage
		read := func() error {
			if live != nil {
				return p.client.ReviewScopedPage(ctx, *live, store, request, &page)
			}
			return p.client.Review(ctx, p.ref.Machine, http.MethodPost, "/v1/review-pages", request, &page)
		}
		err := read()
		changed := appLatest && err == nil && page.Conversation != nil && (parked || expected != nil && (originEpoch == "" || *expected != *page.Conversation) || originEpoch != "" && page.Epoch != originEpoch)
		if changed && (page.Unchanged || page.RetainBlocks != nil || page.BaseRevision != "") {
			request.Since, request.Delta = "", false
			page = api.ReviewPage{}
			err = read()
		}
		return passageRead{view: p, live: live, kind: kind, req: request, page: page, window: generation, originEpoch: originEpoch, err: err,
			composerFence: fence, composerBase: base, currentVisit: changed && err == nil}
	}
}

func (p *passageView) copyText() tea.Cmd {
	return p.browser.status.copy(p.ctx, p.copy, "passage")
}

func (p *passageView) Update(msg tea.Msg) (_ tea.Model, next tea.Cmd) {
	defer func() {
		if p.cancelStash != nil {
			next = tea.Batch(next, p.finishCancelStash())
		}
	}()
	// A late reply still settles its domain state. The original operation alone
	// can publish the result into the window shared by the reader and checkout.
	if r, ok := msg.(interface{ receiptOperation() statusOperation }); ok {
		var result statusResult
		p.receiptResult = &result
		defer func() {
			p.receiptResult = nil
			p.browser.status.finish(r.receiptOperation(), result)
		}()
	}
	if _, blurred := msg.(tea.BlurMsg); blurred {
		p.leaveStatusQuestion()
	}
	if _, mouse := msg.(tea.MouseMsg); mouse && p.fieldMouseHandled {
		p.fieldMouseHandled = false
		return p, nil
	}
	priorEdit := p.local.Edit
	if p.historyCycle != nil {
		if k, ok := msg.(tea.KeyPressMsg); ok && (k.String() == "esc" || k.String() == "ctrl+c") {
			if k.String() == "esc" && p.collapseComposerSelection() {
				return p, nil
			}
			p.endPromptHistory()
			p.lastEscape = time.Time{}
			return p, nil
		}
		if !p.preparePromptHistory(msg) {
			return p, nil
		}
		defer p.checkPromptHistory(msg)
	}
	if p.seekRequest != nil && p.seekRequest.Seek == nil {
		switch msg.(type) {
		case tea.KeyPressMsg, tea.PasteMsg, tea.MouseClickMsg, tea.MouseWheelMsg, tea.BlurMsg:
			p.cancelSeek()
		}
	}
	switch k := msg.(type) {
	case tea.KeyPressMsg:
		if k.String() != "esc" {
			p.lastEscape = time.Time{}
		}
	case tea.MouseMsg, tea.PasteMsg, tea.BlurMsg, tea.FocusMsg:
		p.lastEscape = time.Time{}
	}

	switch msg.(type) {
	case tea.KeyPressMsg, tea.PasteMsg, tea.MouseClickMsg, tea.MouseWheelMsg:
		p.wantedWork = nil
	}

	// The keystroke that adopts a history entry can also submit it. Later
	// input waits for its pending transfer to settle.
	if p.local.Edit == priorEdit && p.editorTransferPending() {
		switch input := msg.(type) {
		case tea.KeyPressMsg:
			switch input.String() {
			case "enter", "tab", compactChord:
				return p, nil
			}
			p.fail("finishing stash edit · ctrl+] d detaches")
			return p, p.flushEditor()
		case tea.PasteMsg, tea.MouseMsg:
			return p, nil
		}
	}
	if p.diff != nil {
		switch value := msg.(type) {
		case tea.KeyPressMsg:
			if p.diff.basePicker != nil {
				_, command := p.diff.Update(msg)
				return p, command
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
				if p.diff == nil {
					p.browser.side.owe()
				}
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
					if pending := p.local.WorkReceipt; p.showsEditorReceipt(pending) {
						return p, p.workRequest(pending, false)
					}
				}
			}
			_, command := p.diff.Update(msg)
			return p, command
		case tea.MouseMsg:
			_, command := p.diff.Update(msg)
			return p, command
		case tea.PasteMsg:
			if p.diff.basePicker != nil || p.diff.quote != nil {
				_, cmd := p.diff.Update(msg)
				return p, cmd
			}
		case filePreviewClosed:
			_, command := p.diff.Update(msg)
			return p, command
		case tea.WindowSizeMsg:
			p.diff.Update(msg)
		}
	}
	switch event := msg.(type) {
	case tea.WindowSizeMsg:
		p.width, p.height = event.Width, event.Height
		if d := p.terminalDrawer; d != nil && d.stage != nil {
			w, h := p.shellDimensions()
			d.stage.Resize(w, h)
		}
		p.pointerPress = passageHit{}
		p.drag = false
	case triageBatch:
		event.notice.accept(event)
		if event.notice.problem != "" && p.lifecycle == nil {
			p.fail(event.notice.problem)
		}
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
	case readingMessageResult:
		return p, p.receiveMessage(event)
	case scrollReply:
		return p, p.settleScroll(event)
	case passageRead:
		if event.live != p.live {
			return p, nil
		}
		cmd := p.accept(event)
		if event.view == p && event.kind == passageLatest && p.wantedWork != nil && (event.err != nil || p.latest.Revision != "" || p.workCurrent) {
			visit := *p.wantedWork
			p.wantedWork = nil
			return p, tea.Batch(cmd, p.visitWork(visit))
		}
		return p, cmd
	case codeQuoteResult:
		return p, p.acceptCodeQuote(event)
	case passagePlanDownloaded:
		if event.err != nil {
			p.fail("could not download plan · " + event.err.Error())
		} else {
			p.receipt("downloaded " + event.path)
		}
	case linkedFileRead:
		if p.linkedFile == event.view {
			event.view.accept(event)
		}
		return p, nil
	case passageFigureRead:
		return p, p.acceptFigure(event)
	case ledgerOutputRead:
		if event.view == p && p.detail != nil && p.detail.ledger == event.detail {
			r := event.detail
			r.reading = false
			if event.err != nil {
				r.problem = reviewError(event.err)
			} else if event.copy {
				return p, p.browser.status.copy(p.ctx, event.text, "inspector section")
			} else {
				r.output, p.detail.top = event.window, 0
			}
		}
	case ledgerRawRead:
		if event.view == p && p.detail != nil && p.detail.ledger == event.detail {
			r := event.detail
			r.reading = false
			if event.err != nil {
				r.problem = reviewError(event.err)
			} else if event.text != "" {
				return p, p.browser.status.copy(p.ctx, event.text, "raw record")
			} else {
				r.raw = event.page
			}
		}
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
		p.readPainted, p.readAttempted, p.appPainted, p.appRun = "", "", "", ""
	case tea.FocusMsg:
		p.blurred = false
		return p, p.pollComposer()
	case passageComposerRead:
		return p, p.acceptComposer(event)
	case passageClock:
		if event.view == p {
			p.clockTicking = false
			return p, p.clockTick()
		}
	case passageTick:
		if event.view == p && event.generation == p.pollGeneration {
			read := p.read(passageLatest, "", nil)
			if time.Since(p.lastMaintenance) < time.Second {
				return p, read
			}
			p.lastMaintenance = time.Now()
			return p, tea.Batch(read, syncTriage(p.ctx, p.client), p.observeQueuedAttachments(), p.acknowledgeDisplayed())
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
		pending := p.local.WorkReceipt
		cmd := p.settleWork(event)
		p.observeModelResult(event)
		if event.view == p && pending != nil && pending.ID == event.id && pending.Action.Operation == api.ReviewWorkspaceEditorOperation {
			p.editorResult, p.editorResultText = pending, editorLabel(pending)+" · "+p.workNotice
			if p.workNoticeFailed {
				p.fail(p.editorResultText)
				p.editorResultText = "" // The feedback row holds the failure.
			} else {
				p.receipt(p.editorResultText)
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
			p.fail(reviewError(event.err))
			if p.work != nil {
				p.workNotice, p.workNoticeFailed = p.resultText()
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

			if event.err != nil {
				p.fail(reviewError(event.err))
			}
		}
	case passageFlush:
		if event.view == p && event.generation == p.editGeneration {
			return p, p.flushEditor()
		}
	case passageStashFiles:
		return p, p.acceptStashFiles(event)
	case passageEditResponse:
		return p, p.settleEdit(event)
	case passageSendResponse:
		resolving := event.action == p.local.DeliveryID && p.local.Delivery != nil &&
			p.local.CommandID == event.action && explicitResolve(p.local.Delivery.Segments)
		p.settleDelivery(event)
		if a := p.browser.side.action; resolving && p.visible() && a != nil && a.delivery == event.action && p.local.DeliveryID == "" {
			a.pending = false
			if receipt := event.delivery.Receipt; receipt != nil && (receipt.State == "accepted" || receipt.State == "steered") {
				a.asked = p.browser.now
			} else {
				a.refused = true
			}
			p.browser.side.owe()
		}
		if event.view == p && p.visible() {
			return p, p.read(passageLatest, "", nil)
		}
	case attachmentPreviewRead:
		event.apply()
	case passageAttachmentPicked:
		return p, p.acceptAttachment(event)
	case passageHistoryRead:
		p.acceptInputHistory(event)
	case passageHistorySaved:
		if h := p.inputHistory; h != nil && h == event.picker {
			h.saving = false
			switch {
			case event.err != nil:
				p.fail(reviewError(event.err))
			case event.result.State != "applied":
				p.fail("draft changed · reopen input history")
			case p.latest.Target == nil || *p.latest.Target != h.target || p.latest.Epoch != h.epoch:
				p.inputHistory = nil
			default:
				p.inputHistory = nil
				if event.result.Editor.Observation.Epoch == h.epoch && event.result.Editor.Observation.Sequence != 0 &&
					!editorObservedAfter(p.latest.Editor, &event.result.Editor, h.epoch) {
					p.latest.Editor, p.latest.EditorRevision = &event.result.Editor, event.result.Editor.Revision
					p.observeEditor(&event.result.Editor)
					p.local.Caret = event.result.Caret
				}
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
			p.workNotice, p.workNoticeFailed = event.problem, true
			if event.result != nil {
				previous := event.fork.Trust
				event.fork.Trust = event.result
				if !p.persist() {
					event.fork.Trust = previous
					p.workNotice, p.workNoticeFailed = p.resultText()
				}
			}
		}
		return p, nil
	case tea.MouseMsg:
		if wheel, ok := event.(tea.MouseWheelMsg); ok && p.wheelTranscript {
			switch wheel.Button {
			case tea.MouseWheelUp:
				return p, p.scroll(-3)
			case tea.MouseWheelDown:
				return p, p.scroll(3)
			}
		}
		if p.commandsMenu != nil {
			hit := p.clickedAnswer
			p.clickedAnswer = answerHit{}
			if click, ok := event.(tea.MouseClickMsg); ok && click.Button == tea.MouseLeft && hit.menu == p.commandsMenu && hit.command != "" {
				return p, p.runCommand(hit.command, hit.nativeOffer)
			}
			return p, nil
		}
		if p.modelOpen() {
			return p, nil
		}
		if hit := p.clickedAnswer.activity; hit.kind != "" {
			p.clickedAnswer = answerHit{}
			return p, p.openActivity(hit)
		}
		if p.waiting != nil {
			return p, nil
		}
		if p.terminalDrawer != nil {
			p.shellPointer(event, p.shellHit)
			return p, nil
		}
		if p.stashPicker != nil || p.outputActions != nil || p.linkedFile != nil {
			return p, nil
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

		if p.answer != nil {
			hit := p.clickedAnswer
			p.clickedAnswer = answerHit{}
			if click, ok := event.(tea.MouseClickMsg); ok && click.Button == tea.MouseLeft && hit.offer != nil && hit.offer == p.answer {
				return p, p.instantChoice(hit.choice)
			}
			return p, nil
		}
		if p.work != nil && p.answer == nil {
			return p, p.workPointer(event)
		}
		if p.lifecycle != nil {
			return p, nil
		}
		return p, p.pointer(event)
	case tea.PasteMsg:
		if p.local.Switch != nil {
			p.fail("provider switch pending")
			return p, nil
		}
		if m := p.commandsMenu; m != nil {
			if m.query.paste(event.Content) {
				p.chooseCommand()
			}
			return p, nil
		}
		if l := p.lifecycle; l != nil {
			if l.custom && !l.busy && (l.undo == nil || !l.undo.busy) && l.date.paste(event.Content) {
				p.browser.selectField(nil)
			}
			return p, nil
		}
		if p.modelOpen() {
			return p, nil
		}
		if p.waiting != nil {
			return p, nil
		}
		if p.attachmentPreview != nil {
			return p, nil
		}
		if d := p.terminalDrawer; d != nil {
			if d.mode == "project-edit" && d.project.field < 2 {
				if d.project.field == 0 {
					d.project.name.paste(event.Content)
				} else {
					d.project.command.paste(event.Content)
				}
			} else if d.mode == "live" {
				if err := d.stage.Paste(d.ctx, event.Content); err != nil {
					p.fail("shell paste unavailable")
				}
			}
			return p, nil
		}
		if p.stashPicker != nil || p.outputActions != nil || p.linkedFile != nil {
			return p, nil
		}
		if p.detail != nil {
			if plan := p.detail.plan; plan != nil && plan.editing {
				plan.path.paste(event.Content)
			}
			return p, nil
		}
		if picker := p.threadPicker; picker != nil {
			if picker.pulls != nil {
				if picker.history != nil || picker.watchPull != "" {
					return p, nil
				}
				next := picker.query
				input := fieldInput{handled: true, changed: next.paste(event.Content)}
				return p, p.applyPullQuery(next, input)
			}
			picker.query.paste(event.Content)
			return p, nil
		}
		if h := p.inputHistory; h != nil {
			if !h.saving && h.query.paste(event.Content) {
				return p, p.readInputHistory()
			}
			return p, nil
		}
		if picker := p.workspacePicker; picker != nil {
			if !picker.chooseSource {
				picker.path.paste(event.Content)
			}
			return p, nil
		}
		if state := p.transcript; state != nil && state.mode != "" {
			if input := state.activeField(); input != nil {
				input.paste(event.Content)
			}
			return p, nil
		}
		if picker := p.attachmentPicker; picker != nil {
			if picker.mime != "" && !picker.loading {
				picker.path.paste(event.Content)
			}
			return p, nil
		}

		if p.answer != nil {
			p.pasteAnswer(event.Content)
			return p, nil
		}
		if p.work != nil && p.work.confirm != nil {
			confirm := p.work.confirm
			if (confirm.offer.Operation != "queue.edit" || confirm.queueBase != "") && (confirm.queue == nil || !confirm.queue.staging) {
				confirm.form.insert(confirm.inputOffer(), event.Content)
			}
			return p, nil
		}
		if p.work == nil && p.focus == passageEditor && p.child != nil {
			if _, input := p.editChildText(func(f *field) fieldInput { return fieldInput{handled: true, changed: f.paste(event.Content)} }); input.handled {
				p.browser.selectField(nil)
				return p, nil
			}
		}
		if p.work == nil && p.focus == passageEditor && (p.child == nil || p.child.field == childQuestion && !p.child.preview) {
			return p, p.pasteComposer(event.Content)
		}
	case tea.KeyPressMsg:
		if p.waiting != nil && p.commandsMenu == nil && !p.modelOpen() {
			if handled, cmd := p.waitingKey(event); handled {
				return p, cmd
			}
		}
		return p, p.key(event)
	}
	return p, nil
}

func (p *passageView) key(key tea.KeyPressMsg) tea.Cmd {
	previousEscape := p.lastEscape
	p.lastEscape = time.Time{}

	if p.commandsMenu != nil {
		return p.actionPanelKey(key)
	}
	if p.modelOpen() {
		return p.modelKey(key)
	}
	cancel := key.String() == "ctrl+c"

	if v := p.linkedFile; v != nil {
		switch key.String() {
		case "esc", "ctrl+c":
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
			v.scroll(key.String(), max(1, p.height-4))
		}
		return nil
	}
	if v := p.attachmentPreview; v != nil {
		if key.String() == "esc" || cancel {
			v.cancel()
			p.attachmentPreview = nil
		} else {
			v.scroll(key.String(), max(1, p.height-4))
		}
		return nil
	}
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
	if p.lifecycle != nil {
		cmd, back := p.lifecycle.key(key, p.browser)
		if back {
			p.lifecycle = nil
		}
		return cmd
	}
	if p.stashPicker != nil {
		return p.stashKey(key.String())
	}

	if detail := p.detail; detail != nil {
		if detail.ledger != nil {
			return p.ledgerDetailKey(key)
		}
		if handled, cmd := p.figureKey(key.String()); handled {
			return cmd
		}
		if detail.plan != nil {
			if handled, cmd := p.planKey(key); handled {
				return cmd
			}
		}
		switch key.String() {
		case "esc":
			p.detail = nil
		case "up":
			detail.top = max(0, detail.top-1)
		case "down":
			detail.top++
		case "pgup":
			detail.top = max(0, detail.top-max(1, p.height-5))
		case "pgdown":
			detail.top += max(1, p.height-5)
		}
		return nil
	}
	if p.local.Switch != nil && key.String() != "ctrl+g" && key.String() != "ctrl+f" {
		switch key.String() {
		case "enter", "tab", compactChord:
			return nil
		}
		if key.Text == "/" && p.focus == passageEditor && !p.note && p.child == nil && p.answer == nil && len(p.switchChoices) == 0 && textedit.SegmentsSize(p.local.Draft) == 0 && len(p.local.MainThreads) == 0 {
			return p.openCommands()
		}
		p.fail("provider switch pending · /switch checks it")
		return nil
	}
	if len(p.switchChoices) > 0 {
		return p.switchKey(key.String())
	}
	if p.threadPicker != nil {
		return p.threadPickerKey(key)
	}
	if p.inputHistory != nil {
		return p.inputHistoryKey(key)
	}
	if p.workspacePicker != nil {
		return p.workspaceKey(key)
	}
	if p.transcript != nil && p.transcript.mode != "" {
		return p.transcriptKey(key)
	}
	if p.attachmentPicker != nil {
		return p.attachmentKey(key)
	}
	if p.answer != nil && key.String() == "alt+i" {
		return p.inspectPending()
	}
	if p.answer != nil && p.answerForm == nil && key.String() == "esc" {
		return p.answerKey(key)
	}
	if p.answer != nil && key.String() != "ctrl+g" {
		return p.answerKey(key)
	}
	if p.work != nil && p.answer == nil {
		return p.workKey(key)
	}
	if cancel {
		return p.cancelComposer()
	}
	if p.focus == passageEditor && key.String() == "esc" && p.collapseComposerSelection() {
		return nil
	}
	if p.composerClaims(key) {
		return p.editKey(key)
	}
	if handled, cmd := p.shortcut(key); handled {
		return cmd
	}
	return p.conversationKey(key, previousEscape)
}

func (p *passageView) conversationKey(key tea.KeyPressMsg, previousEscape time.Time) tea.Cmd {
	if p.child != nil && p.focus == passageEditor {
		if handled, command := p.childKey(key); handled {
			return command
		}
	}
	switch key.String() {
	case "esc":
		p.sendAfterEdit = nil
		if p.focus == passageShelf {
			p.focus = passageEditor
			return nil
		}
		if p.seekCancel != nil {
			p.windowGeneration++

			return p.cancelSeek()
		}
		if p.jumpBack {
			return p.back()
		}
		if back := p.reveal; back != nil {
			p.restoreReader(back)
			p.windowGeneration++
			p.reveal = nil

			return nil
		}
		if cmd, handled := p.takePrompt(true); handled {
			return cmd
		}
		if p.child != nil || p.note {
			p.child = nil
			p.note = false
			p.focus = passageEditor
			return nil
		}
		if p.focus != passageEditor {
			p.book.prefix = 0
			p.focus = passageEditor
			return nil
		}
		if p.latest.CurrentRoot != "" {
			return p.stopTurn()
		}
		if p.workCurrent && p.composerEmpty() && !p.unsettledAction() && !p.hasBlockingInteraction() {
			now := p.now()
			if !previousEscape.IsZero() && now.Sub(previousEscape) <= 750*time.Millisecond {
				return p.focusMessage(true)
			}
			p.lastEscape = now
		}
		return nil
	case "ctrl+up":
		return p.focusMessage(false)
	case selectionsChord:
		if len(p.shelf) > 0 {
			p.focus = passageShelf
		}
		return nil
	case "ctrl+end":
		if p.canGoLive() {
			p.goLive()
			return p.cancelSeek()
		}
	case "pgup", "pgdown":
		step := max(1, p.transcriptHeight-1)
		if p.window.WorkInspection != nil {
			step = max(1, p.inspectionHeight-1)
		}
		if key.String() == "pgup" {
			step = -step
		}
		return p.scroll(step)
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
			if len(p.shelf) == 0 {
				p.focus = passageEditor
			}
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
		if handled, cmd := p.messageKey(key.String()); handled {
			return cmd
		}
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

type passageClock struct{ view *passageView }

func (p *passageView) receivedPage(previous api.ReviewPage) tea.Cmd {
	p.heardAt = p.now()
	p.observeWriter(previous)
	return tea.Batch(p.clockTick(), p.refreshModel())
}

func (p *passageView) observeWriter(previous api.ReviewPage) {
	if p.visible() {
		switch {
		case previous.WorkspaceCWD != p.latest.WorkspaceCWD:
			p.browser.side.invalidate()
		case previous.Activity == "working" && p.latest.Activity != "" && p.latest.Activity != "working":
			p.browser.side.owe()
		}
	}
	if previous.CurrentRoot != p.latest.CurrentRoot {
		p.stoppedRoot = ""
	}
	if previous.Epoch != p.latest.Epoch || previous.CurrentRoot != p.latest.CurrentRoot {
		p.lastEscape = time.Time{}
	}
	if p.answer != nil {
		if p.answer.ResponseMode != "message" {
			p.answerManaged = p.workScope(p.answerTarget, p.answerEpoch) && p.candidatePage() &&
				slices.ContainsFunc(p.pageInteractions(), func(q api.ReviewInteraction) bool { return reflect.DeepEqual(q, *p.answer) })
		} else if p.answerManaged && p.latest.Activity != "offline" {
			p.answerManaged = p.currentMessageQuestion()
		}
	}
	if picker := p.attachmentPicker; picker != nil && picker.cancelCapture != nil &&
		(!p.workCurrent || p.latest.Target == nil || previous.Target == nil || *p.latest.Target != *previous.Target ||
			previous.Epoch != p.latest.Epoch || picker.question != nil && !p.questionAllowsFiles()) {
		picker.cancelCapture()
	}
	p.pruneQuestions()
}

func (p *passageView) clockTick() tea.Cmd {
	if p.clockTicking || !p.visible() || p.latest.CurrentRoot == "" || p.latest.Clock == "" {
		return nil
	}
	p.clockTicking = true
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return passageClock{p} })
}

func (p *passageView) clockLabel() string {
	var start string
	for _, turn := range p.latest.Turns {
		if turn.ID == p.latest.CurrentRoot && turn.State == "running" {
			start = turn.StartedAt
			break
		}
	}
	begun, err := time.Parse(time.RFC3339Nano, start)
	if err != nil {
		return ""
	}
	clock, err := time.Parse(time.RFC3339Nano, p.latest.Clock)
	if err != nil || p.heardAt.IsZero() {
		return ""
	}
	age := p.now().Sub(p.heardAt)
	if age > 5*time.Second {
		return "last heard " + elapsedLabel(age) + " ago"
	}
	return elapsedLabel(max(0, clock.Sub(begun)+age))
}

func (p *passageView) stopOffer() (api.ReviewAvailableAction, bool) {
	if !p.workCurrent || p.latest.Target == nil || p.latest.Target.Session != p.ref.SessionRef() || p.latest.Target.PaneID != p.ref.PaneID || p.latest.Epoch == "" || p.latest.CurrentRoot == "" {
		return api.ReviewAvailableAction{}, false
	}
	var root api.ReviewAvailableAction
	for _, offer := range p.latest.AvailableActions {
		if offer.Reason != "" || !rootStop(p.latest, offer) {
			continue
		}
		if offer.Operation == "session.interrupt" {
			return offer, true
		}
		root = offer
	}
	return root, root.Operation != ""
}

func (p *passageView) stopLabel(s string) string {
	host := p.ref.Machine
	for _, m := range p.client.Machines() {
		if m.Handle == host {
			host = m.Label
			break
		}
	}
	return displaytext.SingleLine(p.name + " on " + host + " · " + s)
}

// These journal entries still own an unanswered write. A stored stash
// receipt and an accepted queued delivery already have known outcomes.
func (p *passageView) unsettledAction() bool {
	local := &p.local
	return p.workBusy || local.WorkReceipt != nil || p.answerBusy != "" || len(local.AnswerAttempts) > 0 ||
		p.sending || local.Delivery != nil || local.WaitUnknown || local.Edit != nil && local.Edit.Request.RequireIdle ||
		local.Switch != nil || local.SideChat != nil || local.Child != nil && local.Child.Confirmed
}

func (p *passageView) stopTurn() tea.Cmd {
	offer, ok := p.stopOffer()
	if !ok {
		return nil
	}
	return p.stopCurrentOffer(offer)
}
