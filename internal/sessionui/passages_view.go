package sessionui

import (
	"context"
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

type passageTick struct{ view *passageView }
type passageLeave struct{ from *passageView }
type passageBack struct {
	from    *passageView
	history *passageHistory
}

type passageReturn struct {
	book   transcriptBook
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
	now             func() time.Time
	heardAt         time.Time
	clockTicking    bool
	stoppedRoot     string
	stopID          string
	stopNoticeUntil time.Time
	requestSeen     map[string]bool
	noteField       bool
	panelChoice     int
	panelHits       map[int]answerHit
	clickedAnswer   answerHit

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
	appInFlight       bool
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
	answer            *api.ReviewInteraction
	answerTarget      api.ReviewTarget
	answerEpoch       string
	answerManaged     bool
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
	book              transcriptBook
	window            api.ReviewPage
	latest            api.ReviewPage
	shelf             []api.ReviewCitation
	row               int
	notice            string
	rows              []transcriptRow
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
	p := &passageView{now: time.Now, triage: &triageNotice{}, ctx: ctx, cancel: cancel, client: client, ref: ref, name: name, follow: true,
		leave: tea.Quit, stateDir: client.StateDirectory(), shelfX: -1, speechHelper: localDesktopHelper("skid-apple-speech")}
	p.readLocal()
	return p
}

// Only a rendered full conversation can acknowledge the completion it saw.
// List polling, search, background windows and child work never touch read state.
type appReadReply struct {
	view     *passageView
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
	if *life.Read || p.appAttempted != revision || p.appInFlight || p.appReadID == "" {
		return nil
	}
	p.appInFlight = true
	id, thread := p.appReadID, page.Conversation.Thread
	return func() tea.Msg {
		_, err := p.client.ConversationLifecycle(p.ctx, p.ref.Machine, thread, id, &api.AppLifecycleChange{Operation: "mark-read", CompletedRevision: revision})
		return appReadReply{view: p, revision: revision, err: err}
	}
}

func (p *passageView) Init() tea.Cmd {
	return tea.Batch(p.read(passageLatest, "", nil), p.readCheckout())
}

func (p *passageView) tick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return passageTick{p} })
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
		case checkoutMore:
			_, cmd := p.diff.Update(value)
			return p, cmd
		case passageClipboardError, filePreviewClosed:
			_, command := p.diff.Update(msg)
			return p, command
		case tea.WindowSizeMsg:
			p.diff.Update(msg)
		}
	}
	switch event := msg.(type) {
	case tea.WindowSizeMsg:
		firstSize := p.width == 0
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
		if firstSize {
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
		if event.view == p {
			p.appInFlight = false
			if event.err == nil && p.appAttempted == event.revision {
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
	case passageClock:
		if event.view == p {
			p.clockTicking = false
			return p, p.clockTick()
		}
	case passageTick:
		if !p.stopNoticeUntil.IsZero() && !p.now().Before(p.stopNoticeUntil) {
			p.stopNoticeUntil = time.Time{}
			p.notice = ""
		}
		if event.view == p {
			var checkout tea.Cmd
			if p.gitLane.flight == 0 && time.Since(p.gitReadAt) >= time.Minute {
				checkout = p.readCheckout()
			}
			return p, tea.Batch(p.read(passageLatest, "", nil), syncTriage(p.ctx, p.client), checkout, p.observeQueuedAttachments(), p.acknowledgeDisplayed())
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
		if p.stashPicker != nil || p.outputActions != nil {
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
		if p.answer != nil || p.shortcutsOpen {
			if wheel, ok := event.(tea.MouseWheelMsg); ok {
				switch wheel.Button {
				case tea.MouseWheelUp:
					return p, p.scroll(-3)
				case tea.MouseWheelDown:
					return p, p.scroll(3)
				}
			}
			hit := p.clickedAnswer
			p.clickedAnswer = answerHit{}
			if click, ok := event.(tea.MouseClickMsg); ok && click.Button == tea.MouseLeft && hit.offer != nil && hit.offer == p.answer {
				return p, p.instantChoice(hit.choice)
			}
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
		if p.stashPicker != nil || p.outputActions != nil {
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
		if p.shortcutsOpen {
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
	if !p.stopNoticeUntil.IsZero() {
		p.stopNoticeUntil = time.Time{}
		p.notice = ""
	}
	if key.String() == "ctrl+]" && p.terminalDrawer == nil {
		p.sendAfterEdit = nil
		if p.previous != nil {
			return p.back()
		}
		return p.leave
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
		return p.actionPanelKey(key)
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
	if p.answer != nil && key.String() != "esc" {
		return p.answerKey(key)
	}
	if p.work != nil && p.answer == nil && key.String() != "ctrl+]" {
		return p.workKey(key)
	}
	if p.familyShelf.tree != nil {
		return p.treeKey(key.String())
	}
	// Named chords share the action list's availability and dispatch.
	// Unmodified editor text is the common path and needs no action lookup.
	if key.Mod != 0 && key.String() != "esc" {
		for _, a := range p.shortcuts() {
			if a.chord == key.String() {
				return a.run()
			}
		}
		if key.Text == "" {
			return nil
		}
	}
	return p.conversationKey(key)
}

func (p *passageView) conversationKey(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "ctrl+s":
		return p.promptStash(false)
	case "ctrl+]":
		return p.key(key)
	case "ctrl+z":
		return p.triage.reverse(p.ctx, p.client)
	case "ctrl+g":
		p.panelChoice = 0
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
		if p.canReferenceThreads() || len(p.local.Note) != 0 || len(p.local.NoteAttachments) != 0 || len(p.attachmentRecoveries(true)) != 0 {
			p.note, p.child, p.focus = true, nil, passageEditor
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
	case "esc":
		p.sendAfterEdit = nil
		if p.seekCancel != nil {
			p.windowGeneration++
			p.notice = ""
			return p.cancelSeek()
		}
		if p.jumpBack {
			return p.back()
		}
		if back := p.reveal; back != nil {
			p.book, p.window, p.focus, p.follow = back.book, back.window, back.focus, back.follow
			p.windowGeneration++
			p.reveal = nil
			if p.follow {
				p.showPage(p.latest, true)
			}
			p.notice = ""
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
			p.focus = passageEditor
			return nil
		}
		return p.stopTurn()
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

type passageClock struct{ view *passageView }

func (p *passageView) receivedPage(previous api.ReviewPage) tea.Cmd {
	p.heardAt = p.now()
	if previous.Epoch != p.latest.Epoch || previous.CurrentRoot != p.latest.CurrentRoot {
		p.stoppedRoot = ""
	}
	p.observeRequest()
	return p.clockTick()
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
		if turn.State == "running" {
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
		if offer.Reason != "" {
			continue
		}
		if offer.Operation == "session.interrupt" && offer.Target != "" && offer.Target == p.latest.Target.Thread {
			return offer, true
		}
		if offer.Operation == "work.stop" && offer.Target == p.latest.CurrentRoot {
			root = offer
		}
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

func (p *passageView) stopTurn() tea.Cmd {
	if p.latest.CurrentRoot == "" || p.stoppedRoot == p.latest.CurrentRoot {
		return nil
	}
	if p.workBusy || p.local.WorkReceipt != nil {
		p.notice = "another action is unsettled · ctrl+c opens work"
		return nil
	}
	offer, ok := p.stopOffer()
	if !ok {
		p.notice = "stop is not offered right now"
		return nil
	}
	cmd := p.confirmWork(passageWorkConfirmation{offer: offer, target: *p.latest.Target, epoch: p.latest.Epoch}, api.ReviewArguments{})
	if cmd != nil {
		p.stopID = p.local.WorkReceipt.ID
		p.stoppedRoot = p.latest.CurrentRoot
		p.notice = p.stopLabel("stopping")
	} else {
		p.notice = p.workNotice
	}
	return cmd
}
