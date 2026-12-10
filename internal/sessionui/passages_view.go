package sessionui

import (
	"context"
	"net/http"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type passageFocus uint8

const (
	passageEditor passageFocus = iota
	passageConversation
	passagePending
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
	readerFocus
	painted         []paintedRow
	pendingHits     map[int]pendingHit
	clickedPending  pendingHit
	requestFlight   string
	requestChecking bool
	paintedReceipt  string
	requestEdit     requestCardEdit
	requestFailure  map[string]string
	requestForms    map[pendingID]*requestForm
	keysPaint       passageKeys
	now             func() time.Time
	heardAt         time.Time
	clockTicking    bool
	stoppedRoot     string
	stopID          string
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
	answer                           *api.MessageQuestion
	answerTarget                     api.ReviewTarget
	answerEpoch                      string
	answerInputs                     []field
	answerField                      int
	answerTop                        int
	answerBusy                       string
	answerFeedback                   string
	answerFailed                     bool
	bindings                         map[api.ReviewBindingItem]api.ReviewBinding
	searching                        bool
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
	book                             transcriptBook
	window                           api.ReviewPage
	live                             *api.LiveTarget
	visitStore                       api.StoreIncarnation
	visit                            *fleetclient.ManagedVisit
	latest                           api.ReviewPage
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
	if p.visible() && (p.answerInFlight() || p.sending ||
		p.workCurrent && (p.latest.Activity == "working" || p.hasOpenRequest())) {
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
		p.clearPaintedRequest()
		p.clearMissingPendingFocus()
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
			case "enter", "tab":
				return p, nil
			}
			p.fail("finishing stash edit · ctrl+] d detaches")
			return p, p.flushEditor()
		case tea.PasteMsg, tea.MouseMsg:
			return p, nil
		}
	}
	if p.activeOverlay() == diffOverlay {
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
	case requestResult:
		if event.view == p {
			p.settleRequestCard(event)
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
		overlay := p.activeOverlay()
		panel := p.clickedAnswer
		p.clickedAnswer = answerHit{}
		if overlay != noOverlay {
			p.pointerPress, p.pressedRead, p.drag = passageHit{}, readingButton{}, false
		}
		defer func() {
			p.clickedPending = pendingHit{}
			p.wheelTranscript = false
		}()
		click, left := event.(tea.MouseClickMsg)
		left = left && click.Button == tea.MouseLeft
		if wheel, ok := event.(tea.MouseWheelMsg); ok && p.wheelTranscript {
			switch wheel.Button {
			case tea.MouseWheelUp:
				return p, p.scroll(-3)
			case tea.MouseWheelDown:
				return p, p.scroll(3)
			}
		}
		switch overlay {
		case commandsOverlay:
			if left && panel.menu == p.commandsMenu && panel.command != "" {
				return p, p.runCommand(panel.command, panel.nativeOffer)
			}
			return p, nil
		case terminalOverlay:
			p.shellPointer(event, p.shellHit)
			return p, nil
		case detailOverlay:
			detail := p.detail
			if wheel, ok := event.(tea.MouseWheelMsg); ok {
				switch wheel.Button {
				case tea.MouseWheelUp:
					detail.top = max(0, detail.top-3)
				case tea.MouseWheelDown:
					detail.top += 3
				}
			}
			return p, nil
		case workOverlay:
			return p, p.workPointer(event)
		case noOverlay:
		default:
			return p, nil
		}
		if cmd, handled := p.pendingInput(event); handled {
			return p, cmd
		}
		if p.local.Switch != nil {
			return p, nil
		}
		if p.lifecycle != nil {
			return p, nil
		}
		return p, p.pointer(event)
	case tea.PasteMsg:
		switch p.activeOverlay() {
		case commandsOverlay:
			if p.commandsMenu.query.paste(event.Content) {
				p.chooseCommand()
			}
			return p, nil
		case lifecycleOverlay:
			l := p.lifecycle
			if l.custom && !l.busy && (l.undo == nil || !l.undo.busy) && l.date.paste(event.Content) {
				p.browser.selectField(nil)
			}
			return p, nil
		case terminalOverlay:
			d := p.terminalDrawer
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
		case detailOverlay:
			if plan := p.detail.plan; plan != nil && plan.editing {
				plan.path.paste(event.Content)
			}
			return p, nil
		case threadPickerOverlay:
			picker := p.threadPicker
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
		case inputHistoryOverlay:
			h := p.inputHistory
			if !h.saving && h.query.paste(event.Content) {
				return p, p.readInputHistory()
			}
			return p, nil
		case workspaceOverlay:
			if picker := p.workspacePicker; !picker.chooseSource {
				picker.path.paste(event.Content)
			}
			return p, nil
		case transcriptOverlay:
			if input := p.transcript.activeField(); input != nil {
				input.paste(event.Content)
			}
			return p, nil
		case attachmentPickerOverlay:
			picker := p.attachmentPicker
			if picker.mime != "" && !picker.loading {
				picker.path.paste(event.Content)
			}
			return p, nil
		case messageQuestionOverlay:
			return p, p.pasteAnswer(event.Content)
		case workOverlay:
			if confirm := p.work.confirm; confirm != nil && (confirm.offer.Operation != "queue.edit" || confirm.queueBase != "") && (confirm.queue == nil || !confirm.queue.staging) {
				confirm.form.insert(confirm.inputOffer(), event.Content)
			}
			return p, nil
		case noOverlay:
		default:
			return p, nil
		}
		if cmd, handled := p.pendingInput(event); handled {
			return p, cmd
		}
		if p.local.Switch != nil {
			p.fail(p.switchNotice())
			return p, nil
		}
		if p.focus == passageEditor && p.child != nil {
			if _, input := p.editChildText(func(f *field) fieldInput { return fieldInput{handled: true, changed: f.paste(event.Content)} }); input.handled {
				p.browser.selectField(nil)
				return p, nil
			}
		}
		if p.focus == passageEditor && (p.child == nil || p.child.field == childQuestion && !p.child.preview) {
			return p, p.pasteComposer(event.Content)
		}
	case tea.KeyPressMsg:
		return p, p.key(event)
	}
	return p, nil
}

type passageOverlay uint8

const (
	noOverlay passageOverlay = iota
	diffOverlay
	linkedFileOverlay
	attachmentPreviewOverlay
	commandsOverlay
	modelOverlay
	outputOverlay
	promptEditOverlay
	lifecycleOverlay
	stashOverlay
	detailOverlay
	switchOverlay
	threadPickerOverlay
	inputHistoryOverlay
	workspaceOverlay
	transcriptOverlay
	attachmentPickerOverlay
	messageQuestionOverlay
	workOverlay
	terminalOverlay
)

// Pickers and previews can leave their origin intact. Only the visible
// owner receives modal input. A terminal drawer occupies its own rail.
func (p *passageView) activeOverlay() passageOverlay {
	switch {
	case p.diff != nil:
		return diffOverlay
	case p.linkedFile != nil:
		return linkedFileOverlay
	case p.attachmentPreview != nil:
		return attachmentPreviewOverlay
	case p.commandsMenu != nil:
		return commandsOverlay
	case p.modelOpen():
		return modelOverlay
	case p.outputActions != nil:
		return outputOverlay
	case p.promptEdit != nil:
		return promptEditOverlay
	case p.lifecycle != nil:
		return lifecycleOverlay
	case p.stashPicker != nil:
		return stashOverlay
	case p.detail != nil:
		return detailOverlay
	case len(p.switchChoices) != 0:
		return switchOverlay
	case p.threadPicker != nil:
		return threadPickerOverlay
	case p.inputHistory != nil:
		return inputHistoryOverlay
	case p.workspacePicker != nil:
		return workspaceOverlay
	case p.transcript != nil && p.transcript.mode != "":
		return transcriptOverlay
	case p.attachmentPicker != nil:
		return attachmentPickerOverlay
	case p.answer != nil:
		return messageQuestionOverlay
	case p.work != nil:
		return workOverlay
	case p.terminalDrawer != nil:
		return terminalOverlay
	default:
		return noOverlay
	}
}

func (p *passageView) key(key tea.KeyPressMsg) tea.Cmd {
	overlay := p.activeOverlay()
	if overlay == noOverlay {
		if cmd, handled := p.pendingInput(key); handled {
			return cmd
		}
	}
	if p.local.Switch != nil && overlay == noOverlay {
		switch key.String() {
		case "shift+tab", "esc", "ctrl+g", "ctrl+f":
		case "up", "down":
			if p.focus == passageEditor {
				return nil
			}
		case "/":
			draft := p.composerDraft()
			if p.focus == passageEditor && !p.note && p.child == nil && len(draft.words)+len(draft.refs)+len(draft.files) == 0 {
				return p.openCommands()
			}
			fallthrough
		default:
			p.fail(p.switchNotice())
			return nil
		}
	}
	cancel := key.String() == "ctrl+c"
	if key.String() == "ctrl+z" && (overlay == noOverlay || overlay == messageQuestionOverlay) && p.triage.caption() != "" && p.terminalDrawer == nil && p.local.Switch == nil {
		return p.triage.reverse(p.ctx, p.client)
	}

	switch overlay {
	case commandsOverlay:
		return p.actionPanelKey(key)
	case modelOverlay:
		return p.modelKey(key)
	case linkedFileOverlay:
		v := p.linkedFile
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
	case attachmentPreviewOverlay:
		v := p.attachmentPreview
		if key.String() == "esc" || cancel {
			v.cancel()
			p.attachmentPreview = nil
		} else {
			v.scroll(key.String(), max(1, p.height-4))
		}
		return nil
	case outputOverlay:
		return p.outputActionKey(key.String())
	case promptEditOverlay:
		return p.confirmPromptEdit(key.String())
	case terminalOverlay:
		return p.terminalKey(key)
	case lifecycleOverlay:
		cmd, back := p.lifecycle.key(key, p.browser)
		if back {
			p.lifecycle = nil
		}
		return cmd
	case stashOverlay:
		return p.stashKey(key.String())
	case detailOverlay:
		detail := p.detail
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
	case switchOverlay:
		cmd := p.switchKey(key.String())
		if p.local.Switch != nil {
			p.painted = nil
		}
		return cmd
	case threadPickerOverlay:
		return p.threadPickerKey(key)
	case inputHistoryOverlay:
		return p.inputHistoryKey(key)
	case workspaceOverlay:
		return p.workspaceKey(key)
	case transcriptOverlay:
		return p.transcriptKey(key)
	case attachmentPickerOverlay:
		return p.attachmentKey(key)
	case messageQuestionOverlay:
		if key.String() == "ctrl+g" {
			return p.openCommands()
		}
		return p.answerKey(key)
	case workOverlay:
		return p.workKey(key)
	case noOverlay:
	default:
		return nil
	}
	if p.focus == passageEditor {
		if cancel {
			return p.cancelComposer()
		}
		if key.String() == "esc" && p.collapseComposerSelection() {
			return nil
		}
		if p.composerClaims(key) {
			return p.editKey(key)
		}
	}
	if handled, cmd := p.shortcut(key); handled {
		return cmd
	}
	if p.focus == passagePending {
		if p.item == (pendingID{}) {
			p.receipt("nothing selected · ↑ to choose")
		}
		return nil
	}
	if p.focus == passageEditor && p.child == nil && key.String() == "shift+tab" {
		live, _, _ := p.livePending(p.item)
		return p.moveReaderFocus("shift+tab", live)
	}
	return p.conversationKey(key)
}

func (p *passageView) conversationKey(key tea.KeyPressMsg) tea.Cmd {
	if p.child != nil && p.focus == passageEditor {
		if handled, command := p.childKey(key); handled {
			return command
		}
	}
	switch key.String() {
	case "esc":
		p.sendAfterEdit = nil
		if p.seekCancel != nil {
			p.windowGeneration++

			return p.cancelSeek()
		}
		if back := p.reveal; back != nil {
			p.restoreReader(back)
			p.windowGeneration++
			p.reveal = nil

			return nil
		}
		if p.focus == passageConversation {
			return p.moveReaderFocus("esc", nil)
		}
		if cmd, handled := p.takePrompt(true); handled {
			return cmd
		}
		if p.child != nil || p.note {
			p.child = nil
			p.note = false
		}
		return nil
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
	if p.pendingPageCurrent() {
		for id := range p.requestForms {
			if id.scope != p.latest.Epoch || !slices.ContainsFunc(p.latest.Awaiting.Requests, func(r api.Request) bool { return r.Handle == id.id }) {
				delete(p.requestForms, id)
			}
		}
	}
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
	return p.workBusy || local.WorkReceipt != nil || p.answerBusy != "" || len(local.MessageAnswers) > 0 ||
		p.sending || local.Delivery != nil || local.WaitUnknown || local.Edit != nil && local.Edit.Request.RequireIdle ||
		local.Switch != nil || local.SideChat != nil || local.Child != nil && local.Child.Confirmed
}
