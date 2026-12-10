// Package sessionui presents the same fleet client as one terminal browser.
package sessionui

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
	uv "github.com/charmbracelet/ultraviolet"
)

type inventoryMsg struct {
	seen       api.CurrentRevision
	owner      *inventoryLane
	generation uint64
	result     fleetclient.Result
}
type contextMsg struct {
	owner      *inventoryLane
	generation uint64
	rows       []fleetclient.Session
}
type notificationMsg struct {
	generation uint64
	state      attention.State
	err        error
}
type fleetMsg struct{}
type tickMsg struct{}
type actionMsg struct {
	operation statusOperation
	owner     *inventoryLane
	request   fleetclient.Request
	subject   string
	result    fleetclient.Result
}
type searchMsg struct {
	machine, text string
	revision      int
	result        fleetclient.Result
}
type revealMsg struct{ generation int }

type model struct {
	relaunch              browserRelaunch
	listKeys              bool
	chatPaint             stagePaint
	chatMouse             tea.MouseMsg
	chatPress             *stagePress
	chromePress           bool
	fieldDrag             *field
	selectedField         *field
	discardMouse          bool
	triage                triageNotice
	launches              []*launchFlight
	readingLaunches       bool
	launchReadReports     map[string]bool // true once the path was reported invalid
	launchLocks           context.Context
	launchVisit           *visitLaunch
	directNext            api.LiveTarget
	directNotice          string
	recapFocus            *desktopReviewFocus
	ground                ground
	ctx                   context.Context
	client                *fleetclient.Client
	fleetPending          bool
	peers                 []fleetclient.Peer
	rows                  []browserRow
	savedBrowser          savedBrowser
	workCatalog           map[browserRowKey]*browserWorkPage
	workExpanded          map[browserRowKey]bool
	searchCollapsed       map[api.SessionRef]bool
	wantedDecision        *browserRowKey
	cursor                int
	browserNavigated      bool // preserve deliberate selection as the initial inventories arrive
	guest                 bool
	busy                  bool
	closing               *branchDialog // submitted proposal, independent of the fold on screen
	closeInput            *branchDialog
	inputTTY              *readerTerminal
	width, height         int
	status                windowStatus
	unresolvedCloses      []unresolvedClose
	uncertainInterrupts   []statusIssue
	activationDisarmed    bool
	bar                   *question
	barFrame              barFrame
	screen                windowScreen
	enterUntil            time.Time
	fold                  fold
	band                  bool
	reveal                time.Time // start of the active reveal
	now                   time.Time // shared by every projection of this update
	revealGeneration      int
	form                  createDraft
	createRecall          createRecall
	parkedCreates         []parkedCreate
	worktreeRemoval       *worktreeRemoval
	view                  selectedView
	top                   int
	searchRevision        int
	searchCancel          context.CancelFunc
	blurred               bool
	paintedPointer        pointerHit
	touch                 touch
	firstQueued           api.StatusSign
	pendingReadyByPaneRef map[fleetclient.Reference]*attention.Foreground
	notificationFailed    bool
	rail                  rail
	nav                   *paneSelection
	navFrame              navFrame
	navRoute              *paneStageNavigation
	navActivation         navTarget
	navOpening            *paneOpening
	navSequence           uint64
	navOutput             *paneOutput
	tenant                tenant
	managedViews          map[fleetclient.Reference]*passageView
	shortcutOrigin        navBinding
	nativePrefix          compositor.NavEvent
	parkClose             *paneClosePark
	freshContexts         map[api.ReviewThreadRef]freshThreadState
	dismissedPrompts      map[api.ReviewThreadRef]string
	compactionAnswers     map[api.ReviewThreadRef]compactionAnswer
	standalone            bool
	side                  side
	inventoryLanes        []*inventoryLane
	notificationLane      lane
	notificationHints     <-chan struct{}
	usageLane             lane
	sessionLineage
	extent        columnExtent
	expanded      map[api.SessionRef]bool
	usage         []api.QuotaProfileView
	usageFleet    string
	usageRevision uint64
	usageFailed   bool
	usageNext     time.Time
	usageDemand   []quotaDemand
	quotaDetails  quotaDetails
	spend         *spendView
	zone          *time.Location // the viewer's, from viewerZone
	// sessionSearch is whether the search box has the keys, and the view and row
	// a search returns to.
	sessionSearch struct {
		typing bool
		input  field
		from   selectedView
		row    fleetclient.Reference
	}
}

// Run browses until quit, cancels its reads and joins any compositor mutation.
func Run(ctx context.Context, client *fleetclient.Client, input, output *os.File, compositorClient *compositor.Client, release BrowserRelease) error {
	state, err := compositorClient.State()
	if err != nil {
		return err
	}
	browserContext, cancel := signal.NotifyContext(ctx, syscall.SIGHUP)
	tty := &readerTerminal{ctx: browserContext, input: input, output: output, reviewInput: new(terminalclient.ReviewInput)}
	if err := tty.acquireInput(); err != nil {
		cancel()
		return err
	}
	m := &model{
		ground: terminalGround(output),
		ctx:    browserContext, client: client, inputTTY: tty,
		rail:   rail{client: compositorClient, state: state, title: "skid"},
		cursor: -1, width: state.Columns, height: state.Rows, now: time.Now(), zone: viewerZone(),
	}
	m.relaunch = browserRelaunch{current: release}
	m.restoreBrowser(compositorClient.Resume())
	m.recapFocus = startDesktopReviewFocus(browserContext, client)
	hints, watchDone := make(chan struct{}, 1), make(chan struct{})
	m.notificationHints = hints
	go func() {
		defer close(watchDone)
		client.WatchNotificationEvents(browserContext, func() {
			select {
			case hints <- struct{}{}:
			default:
			}
		})
	}()
	m.usageFleet, m.usageRevision = client.QuotaConfigRevision()
	m.initRoster()
	m.navOutput = &paneOutput{File: output}
	err = m.runReaderProgram()
	m.recapFocus.close()
	cancel()
	<-watchDone
	m.rail.mutations.Wait()
	tty.done.Wait()
	m.closeReaders()
	return errors.Join(err, m.rail.err, tty.err, m.releaseInput())
}
func (m *model) initRoster() {
	for _, machine := range m.client.Machines() {
		m.peers = append(m.peers, fleetclient.Peer{Label: machine.Label, Machine: machine.Handle})
		m.inventoryLanes = append(m.inventoryLanes, &inventoryLane{})
	}
}

func (m *model) Init() tea.Cmd {
	defer m.settleBar()
	var opening tea.Cmd
	if m.navOpening != nil {
		opening = m.holdOpeningInput(m.navOpening)
	} else if m.inputTTY != nil {
		m.inputTTY.startInput()
	}
	if m.standalone {
		var reader tea.Cmd
		if p := m.chat(); p != nil {
			reader = p.Init()
		} else if v := m.launchVisit; v != nil {
			if v.status == "" {
				reader = m.openVisitDraft(v)
			} else {
				reader = m.paintLaunchKeys(v)
			}
		}
		return tea.Batch(opening, m.ground.probe(), reader, m.loadLaunches(), m.refresh(false), tick())
	}
	return tea.Batch(m.ground.probe(), m.loadLaunches(), m.refresh(false), m.refreshSavedBrowser(), m.refreshUsage(nil), tick(),
		m.waitForCompositor(), m.waitForPaneInput(), m.waitForNotificationHint(), m.checkBrowserRelease(), m.checkOutstandingCloses(false))
}
func tick() tea.Cmd { return tea.Tick(5*time.Second, func(time.Time) tea.Msg { return tickMsg{} }) }

// The reveal is the browser's one motion: fifteen frames a second from u until
// the longest chew has ended. Hiding the band or entering a terminal retires it.
const (
	revealFrame  = time.Second / 15
	revealFrames = 2*usageGauge + 1
)

func (m *model) revealTick() tea.Cmd {
	generation := m.revealGeneration
	delay := revealFrame - m.now.Sub(m.reveal)%revealFrame
	return tea.Tick(delay, func(time.Time) tea.Msg { return revealMsg{generation} })
}

func (m *model) execute(request fleetclient.Request, subject, pending string) tea.Cmd {
	m.busy = true
	machine := request.Ref.Machine
	var owner *inventoryLane
	if index := m.peerIndex(machine); index >= 0 {
		m.checkInventory(index)
		owner = m.inventoryLanes[index]
		owner.writing = true
		m.rebuild()
	}
	ctx, client, operation := m.ctx, m.client, m.status.beginWork(pending)
	return func() tea.Msg {
		return actionMsg{operation: operation, owner: owner, request: request, subject: subject, result: client.Execute(ctx, request)}
	}
}

func (m *model) Update(message tea.Msg) (_ tea.Model, next tea.Cmd) {
	if result, ok := message.(titleSet); ok {
		m.rail.titleBusy = false
		if result.err != nil {
			m.rail.title = ""
			return m, nil
		}
		m.rail.title = result.title
		return m, m.updateTitle()
	}
	var enterFrame uint64
	if enter, ok := message.(paintedEnter); ok {
		message, enterFrame = enter.press, enter.frame
	}
	defer func() {
		m.settleBar()
		if m.height >= minimumHeight {
			next = tea.Batch(next, m.status.wake(m.statusForeground()))
		}
	}()
	m.now = time.Now()
	switch input := message.(type) {
	case tea.KeyPressMsg:
		key := input.String()
		if key != "ctrl+c" {
			m.status.disarmCancel()
		}
		if !enterKey(key) {
			m.enterUntil = time.Time{}
		} else if m.keysOwner() != keysTenant {
			held := m.now.Before(m.enterUntil)
			m.enterUntil = m.now.Add(enterQuiet)
			if held {
				return m, nil
			}
		}
	case tea.MouseClickMsg, tea.PasteMsg, tea.BlurMsg:
		m.status.disarmCancel()
	}
	switch review := message.(type) {
	case closeReviewAccepted:
		m.acceptCloseReview(review)
		return m, nil
	case closeReviewFinished:
		return m, m.finishCloseReview(review)
	}
	if m.quotaDetails.pending != nil {
		switch message.(type) {
		case tea.KeyPressMsg, tea.KeyReleaseMsg, tea.MouseMsg, tea.PasteMsg:
			return m, nil
		}
	}
	if m.closeInput != nil {
		switch message.(type) {
		case tea.KeyPressMsg, tea.KeyReleaseMsg, tea.MouseMsg, tea.PasteMsg, tea.BlurMsg, tea.FocusMsg:
			return m, nil
		}
	}

	if k, ok := message.(tea.KeyPressMsg); ok && !k.IsRepeat && k.Code == 'y' && k.Mod&^(tea.ModCapsLock|tea.ModNumLock) == 0 && m.inputTTY != nil &&
		m.parkClose == nil && m.fold.branch == nil {
		m.inputTTY.reviewInput.WorkYHandled()
	}
	if _, mouse := message.(tea.MouseMsg); mouse && (m.discardMouse || m.height < minimumHeight) {
		m.discardMouse = false
		return m, nil
	}
	if m.status.updateClock(message, m.now) {
		return m, nil
	}
	if m.height < minimumHeight {
		switch input := message.(type) {
		case tea.KeyPressMsg:
			if !m.busy {
				switch input.String() {
				case "q":
					return m, tea.Quit
				case "ctrl+c":
					if m.chat() == nil && m.bar == nil && m.fold.kind == foldNone &&
						!m.sessionSearch.typing && !(m.view.kind == viewResume && m.savedBrowser.typing) {
						return m, tea.Batch(m.quitOnCancel(), m.status.wake(nil))
					}
				}
			}
			return m, nil
		case tea.PasteMsg:
			return m, nil
		}
	}
	if motion, ok := message.(tea.MouseMotionMsg); !ok || motion.Button != tea.MouseNone || m.chatPress != nil {
		m.chatPaint = stagePaint{}
	}
	previousFold := m.fold.kind
	previousLaunch := m.launchVisit
	launchFit := launchFormFits(m.windowSize())
	placeBrowser := false
	defer func() {
		if id := m.side.browser; id != nil {
			if row := m.selectedEntry(); row == nil || row.key != *id || m.chat() != nil || m.fold.kind != foldNone {
				m.side.browser = nil
			}
		}
		if v := m.launchVisit; v != nil {
			if m.fold.kind == foldDraft {
				var key api.OperationKey
				if f := m.form.submission; f != nil {
					key = f.receipt.Key
				}
				if key != v.key || v == previousLaunch && !launchFit && launchFormFits(m.windowSize()) {
					v.key = key
					next = tea.Batch(next, m.paintLaunchKeys(v))
				}
			}
			if previousFold == foldDraft && m.fold.kind == foldNone && !v.key.Valid() {
				key, _ := message.(tea.KeyPressMsg)
				next = tea.Batch(next, m.leaveVisitLaunch("", key.String() == "esc"))
			}
		}
		m.reconcileSavedRows()
		if placeBrowser {
			m.reconcileQuotaDetails()
			frame := m.viewport()
			m.top = frame.top
			// The band is not drawn under the page, so the page asks for expiry detail itself.
			demand := frame.bankedReads
			if m.fold.kind == foldUsage {
				demand = quotaDemands(m.usageRows(), m.now)
			}
			next = tea.Batch(next, m.followSide(), m.refreshUsage(demand), m.prepareQuotaDetails())
		}
		if m.chat() != nil && previousFold != m.fold.kind && previousFold != foldBranch && m.fold.kind != foldBranch {
			m.listKeys = m.fold.kind != foldNone
		}
		if inspect := m.status.inspection; inspect != nil && (inspect.origin != m.statusSurface() || !m.ownsStatusKeys()) {
			m.status.inspection = nil
		}
		next = tea.Batch(next, m.updateTitle())
	}()
	switch message := message.(type) {
	case passageClipboardResult:
		m.status.completeClipboard(message)
		return m, nil
	case approvalURLResult:
		var result statusResult = statusReceipt{"opened approval link"}
		if message.err != nil {
			result = statusFailure{"could not open link here · y copy link"}
		}
		m.status.finish(message.operation, result)
		return m, nil
	}
	if route := m.navRoute; route != nil {
		defer func() {
			if m.navRoute == route {
				next = tea.Batch(next, m.restorePaneStage())
			}
		}()
	}
	if command, handled := m.barInput(message, enterFrame); handled {
		return m, command
	} else if command != nil {
		defer func() { next = tea.Batch(next, command) }()
	}
	if command, handled := m.updateVisitLaunch(message); handled {
		return m, command
	}
	if command, handled := m.updatePaneInput(message); handled {
		return m, command
	}
	if _, blurred := message.(tea.BlurMsg); blurred {
		if m.rail.client == nil {
			m.closeBar()
		}
		m.leaveStatusQuestion()
	}
	if m.ownsStatusKeys() {
		switch input := message.(type) {
		case tea.KeyPressMsg:
			if input.String() == "f2" || m.status.inspection != nil {
				alreadyOpen := m.status.inspection != nil
				if !m.outerFocused() ||
					(input.String() == "enter" || input.String() == "d") && (!m.statusPainted() || m.rail.moving) {
					return m, nil
				}
				if handled, action := m.status.inspectKey(input, m.statusPresentation()); handled {
					if action != nil {
						m.activationDisarmed = true
						return m, m.applySavedStatusAction(*action)
					}
					if !alreadyOpen {
						m.leaveStatusQuestion()
						if p := m.chat(); p != nil {
							p.leaveStatusQuestion()
						}
						m.status.inspection.origin = m.statusSurface()
					}
					return m, nil
				}
			}
		case tea.MouseMsg, tea.PasteMsg:
			if m.status.inspection != nil {
				return m, nil
			}
		}
	}
	if press, ok := message.(tea.KeyPressMsg); ok && m.ownsStatusKeys() && m.status.inspection == nil {
		switch press.String() {
		case "f3":
			if len(m.unresolvedCloses) != 0 {
				return m, m.checkOutstandingCloses(false)
			}
		case "f4":
			if m.relaunch.available() {
				return m, m.relaunchBrowser()
			}
		case "f5":
			if m.relaunch.available() {
				m.relaunch.dismissed = m.relaunch.installed.version
				return m, nil
			}
		}
	}

	var reply tea.Cmd
	var handled bool
	switch r := message.(type) {
	case browserWorkRead:
		reply, handled = m.acceptBrowserWork(r), true
	case browserCheckoutRead:
		return m, m.acceptBrowserCheckout(r)
	default:
		reply, handled = m.updateSavedBrowser(message)
	}
	if handled {
		if m.chat() == nil {
			m.top = m.viewport().top
		}
		return m, reply
	}
	if r, ok := message.(linkedFileRead); ok {
		r.view.accept(r)
		return m, nil
	}
	if r, ok := message.(savedHistoryRead); ok {
		if p := m.fold.conversations; p != nil && r.view == p.history {
			r.view.accept(r)
		}
		return m, nil
	}
	if r, ok := message.(defaultsRead); ok {
		return m, m.settleDefaults(r)
	}
	if r, ok := message.(attachmentPreviewRead); ok {
		r.apply()
		return m, nil
	}
	if cmd, handled := m.updateLaunch(message); handled {
		return m, cmd
	}
	if command, handled := m.updateReader(message); handled {
		return m, tea.Batch(command, m.followSide())
	}
	if m.standalone && m.launchVisit == nil {
		switch message.(type) {
		case fleetMsg, inventoryMsg, currentWatchMsg, notificationMsg, tickMsg,
			tea.RawMsg, tea.ForegroundColorMsg, tea.BackgroundColorMsg, uv.PrimaryDeviceAttributesEvent, groundExpired:
		default:
			return m, nil
		}
	}
	painted := m.paintedPointer
	m.paintedPointer = pointerHit{}
	if m.rail.err != nil {
		return m, tea.Quit
	}
	var command tea.Cmd
	switch message := message.(type) {
	case tea.RawMsg, tea.ForegroundColorMsg, tea.BackgroundColorMsg, uv.PrimaryDeviceAttributesEvent, groundExpired:
		var settled bool
		settled, command = m.ground.observe(m.ctx, message)
		if settled && m.rail.client != nil {
			command = m.paintGround()
		}
	case tea.WindowSizeMsg:
		// The browser's pane is the window, so readRail sees the resize and ends the touch.
		if m.standalone {
			m.width, m.height = message.Width, message.Height
		} else if !m.rail.moving {
			command = m.readRail(nil)
		}
	case compositorWake:
		command = m.waitForCompositor()
		if !m.rail.moving {
			command = tea.Batch(command, m.readRail(nil))
		}
	case movementResult:
		command = m.finishMovement(message)
	case tea.BlurMsg:
		m.blurred = true
		m.touch = touch{}
		if p := m.fold.conversations; p != nil {
			p.stop()
		}
		m.clearDirectorySearch()
	case tea.FocusMsg:
		wasBlurred := m.blurred
		m.blurred = false
		if p := m.fold.conversations; p != nil && wasBlurred {
			command = m.searchConversations()
		}
	case tickMsg:
		proof := m.checkOutstandingCloses(true)
		if m.rail.client == nil {
			return m, tea.Batch(m.refresh(false), m.loadLaunches(), syncTriage(m.ctx, m.client), tick(), proof)
		}
		// The terminal never reports the pointer leaving: a hover ends once it
		// has rested a whole tick.
		if m.touch.rested {
			m.touch.hovered = pointerTarget{}
		}
		m.touch.rested = true
		command = tea.Batch(m.refresh(false), m.loadLaunches(), syncTriage(m.ctx, m.client), tick(), m.checkBrowserRelease(), proof)
	case browserBuild:
		m.relaunch.installed = message
	case revealMsg:
		if message.generation == m.revealGeneration && !m.reveal.IsZero() {
			if m.now.Sub(m.reveal) < revealFrames*revealFrame {
				command = m.revealTick()
			} else {
				m.reveal = time.Time{}
			}
		}
	case fleetMsg:
		command = m.onFleet()
	case checkoutMsg:
		command = m.acceptCheckout(message)
	case sideActionMsg:
		command = m.acceptSideAction(message)
	case sideResolveReady:
		command = m.admitSideResolve(message)
	case sidePollMsg:
		command = m.readSideRun(message.action, false)
	case sideRunMsg:
		command = m.acceptSideRun(message)
	case editorMsg:
		m.onEditor(message)
	case diffFetched:
		if !m.stageFits() {
			m.side.popup = popupNone
			m.status.finish(message.operation, statusFailure{reviewError(compositor.ErrStageSmall{})})
			break
		}
		m.side.popup = popupShown
		ctx, comp := m.ctx, m.rail.client
		command = func() tea.Msg { return diffClosed{message.operation, comp.CheckoutDiff(ctx, message.data)} }
	case diffClosed:
		m.side.popup = popupNone
		if message.err != nil {
			m.status.finish(message.operation, statusFailure{reviewError(message.err)})
		}
	case usageMsg:
		m.acceptUsage(message)
	case spendMsg:
		m.acceptSpend(message)
	case priceMsg:
		command = m.acceptPrice(message)
	case quotaPrepareMsg:
		m.acceptQuotaPreparation(message)
	case quotaRedeemMsg:
		m.acceptQuotaRedemption(message)
	case reviewHandoffMsg:
		report := m.side.report
		if message.err != nil && message.shown == m.shown() && report != nil && report.PullRequest != nil &&
			report.control(message.target.kind, report.PullRequest.URL) == message.target {
			m.side.copyReview = report.control(pointerVisitReview, report.PullRequest.URL)
			if message.target.kind == pointerCopyReview {
				m.status.finish(message.operation, statusFailure{"could not copy pr url"})
			} else {
				m.status.finish(message.operation, statusFailure{"could not open pull request"})
			}
		}
	case quotaHandoffMsg:
		var result statusResult
		if message.err != nil {
			result = statusFailure{"could not open claude usage settings · use the address shown"}
		}
		m.status.finish(message.operation, result)
	case inventoryMsg:
		command = m.acceptInventory(message)
	case currentWatchMsg:
		command = m.acceptCurrentWatch(message)
	case contextMsg:
		command = m.acceptContext(message)
	case notificationMsg:
		command = m.acceptNotifications(message)
	case notificationHint:
		command = tea.Batch(m.refreshNotifications(true), m.waitForNotificationHint())
	// Keys that left while a write was in flight close nothing: read the
	// compositor before the write's result releases the browser.
	case actionMsg:
		if m.rail.client != nil {
			command = m.readRail(nil)
		}
		command = tea.Batch(command, m.onAction(message))
	case parentReadMsg:
		m.onParentRead(message)
	case parentWriteMsg:
		command = m.onParentWrite(message)
	case exactCloseMsg:
		command = m.onExactClose(message)
	case searchMsg:
		command = m.onSearch(message)
	case createTrustResponse:
		m.settleCreateWorkspace(message)
	case worktreeRemovalMsg:
		command = m.settleWorktreeRemoval(message)
	case triageBatch:
		message.notice.accept(message)
		if p := m.fold.conversations; p != nil {
			command = m.searchConversations()
		}
	case triageSynced:
		if p := m.fold.conversations; p != nil {
			command = m.searchConversations()
		}
	case lifecycleReply:
		message.menu.accept(message)
	case savedConversationActionMsg:
		command = m.settleSavedConversationAction(message)
	case conversationOrderMsg:
		command = m.acceptConversationOrder(message)
	case conversationSearchMsg:
		m.onConversationSearch(message)
	case tea.PasteMsg, tea.KeyPressMsg:
		if paste, ok := message.(tea.PasteMsg); ok && paste.Content == "" {
			break
		}
		m.touch = touch{}
		command = m.browserInput(message, painted)
	case tea.MouseMotionMsg:
		// Motion acts on nothing, so it needs neither the keys nor a compositor read.
		if !m.rail.moving {
			command = m.pointerInput(message, painted)
		}
	case tea.MouseMsg:
		command = m.browserInput(message, painted)
	}
	if m.rail.client == nil {
		return m, command
	}
	placeBrowser = true
	return m, tea.Batch(command, m.sizeReader())
}

func (m *model) onFleet() tea.Cmd {
	m.fleetPending = false
	fleetID, revision := m.client.QuotaConfigRevision()
	quotaChanged := fleetID != m.usageFleet || revision != m.usageRevision
	rosterChanged := m.reconcileFleet()
	if quotaChanged {
		m.usageFleet, m.usageRevision = fleetID, revision
		m.usage, m.usageFailed = nil, false
		if m.quotaDetails.pending == nil {
			m.quotaDetails = m.quotaDetails.at(m.quotaDetails.key)
		}
	}
	if quotaChanged || rosterChanged {
		m.usageLane.fence()
		m.usageLane.trailing = true
	}
	var commands []tea.Cmd
	for index, lane := range m.inventoryLanes {
		if rosterChanged && !lane.settled || lane.route != m.client.CurrentRoute(m.peers[index].Machine) {
			commands = append(commands, m.refreshInventory(index, false))
		}
	}
	return tea.Batch(commands...)
}

func (m *model) onAction(msg actionMsg) tea.Cmd {
	request, subject := msg.request, msg.subject
	if request.Operation == "shell" && m.ctx.Err() != nil {
		return nil // the browser is closing: never enter what it created
	}
	m.busy = false
	index := slices.Index(m.inventoryLanes, msg.owner)
	if index >= 0 {
		msg.owner.writing = false
	}
	var outcome statusResult
	var enter tea.Cmd
	if !msg.result.OK {
		failure := msg.result.Error
		m.invalidateAccess(request.Ref.Machine, failure)
		text := fleetview.ErrorMessage(*failure, request)
		switch request.Operation {
		case "rename", "group":
			switch {
			case failure.Dispatch == "unknown" && request.Operation == "rename":
				outcome = statusUnconfirmed{"rename of " + subject + " unconfirmed · check its name in the list"}
			case failure.Dispatch == "unknown":
				outcome = statusUnconfirmed{"group change for " + subject + " unconfirmed · check the list"}
			case failure.Code == "SessionNotFound":
				outcome = statusReceipt{subject + " is gone"}
			case failure.Code == "SessionNameChanged":
				outcome = statusFailure{subject + " was renamed meanwhile · press r to try again"}
			default:
				verb := "move"
				if request.Operation == "rename" {
					verb = "rename"
				}
				if failure.Code == "SessionNameConflict" {
					label := request.Ref.Machine
					if index >= 0 {
						label = m.peers[index].Label
					}
					text = label + " already has " + request.Naming.Name
				}
				outcome = statusFailure{"can't " + verb + " " + subject + " · " + text}
			}
		case "stop":
			if failure.Dispatch == "unknown" {
				m.interruptUnconfirmed(request.Ref, subject)
			} else {
				outcome = statusFailure{"can't interrupt " + subject + " · " + text}
			}
		default:
			outcome = statusFailure{subject + ": " + text}
		}
	} else {
		switch request.Operation {
		case "shell":
			if index >= 0 {
				enter = m.adoptCreated(index, msg.result.Value.(fleetclient.ObservedSession))
			}
		case "stop":
			if msg.result.Value.(api.WriteResult).Outcome == "unknown" {
				m.interruptUnconfirmed(request.Ref, subject)
			} else {
				ref := request.Ref.Encode()
				m.uncertainInterrupts = slices.DeleteFunc(m.uncertainInterrupts, func(i statusIssue) bool { return i.subject == ref })
				outcome = statusReceipt{"interrupt sent to " + subject}
			}
		}
	}
	m.status.finish(msg.operation, outcome)
	return tea.Batch(enter, m.refreshMutation(index))
}

func (m *model) interruptUnconfirmed(ref fleetclient.Reference, subject string) {
	issue := statusIssue{"interrupt", ref.Machine, "terminal", ref.Encode(), "interrupt unconfirmed for " + subject}
	if !slices.ContainsFunc(m.uncertainInterrupts, func(i statusIssue) bool { return i.subject == issue.subject }) {
		m.uncertainInterrupts = append(m.uncertainInterrupts, issue)
	}
}

func (m *model) recordCreated(index int, session fleetclient.Session) {
	created := session.Ref.Reference
	isCreated := func(session fleetclient.Session) bool { return session.Ref.SessionEqual(created) }
	if row := slices.IndexFunc(m.peers[index].Sessions, isCreated); row >= 0 {
		m.peers[index].Sessions[row] = session
	} else {
		m.peers[index].Sessions = append(m.peers[index].Sessions, session)
		slices.SortStableFunc(m.peers[index].Sessions, fleetclient.CompareSessions)
	}
}

// adoptCreated reveals and selects the new session, then attaches it unless the
// session shown has the keys.
func (m *model) adoptCreated(index int, value fleetclient.ObservedSession) tea.Cmd {
	// Creation is a separate sample. Do not attach its observation metadata
	// to this peer's earlier inventory receipt.
	m.endSearch()
	if m.view.kind == viewNeedsInput || m.view.kind == viewGroup && m.view.label != value.Session.Group {
		m.view = selectedView{kind: viewGroup, label: value.Session.Group}
	}
	m.recordCreated(index, value.Session)
	created := value.Session.Ref.Reference
	m.rebuildRevealing(created)
	if row := m.rowIndex(created); row >= 0 {
		m.selectRow(row)
	}
	// Update read the compositor just before this result; a failed read is quitting.
	if m.rail.err != nil {
		return nil
	}
	if m.rail.state.StageKeys {
		return nil
	}
	if !m.stageFits() {
		m.fail("terminal created on " + value.Label + "; " + attachSize + ".")
		return nil
	}
	return m.enter(created)
}

func (m *model) onSearch(message searchMsg) tea.Cmd {
	f := m.form.createForm
	if m.fold.kind != foldDraft || m.blurred || m.ctx.Err() != nil {
		return nil
	}
	var reply directorySearch
	if message.result.OK {
		value := message.result.Value.(workdir.SearchResult)
		reply = searchReady{value.Directories, value.Omitted}
	} else {
		failure := message.result.Error
		problem := "directory search unavailable on " + f.machine.Label
		switch {
		case failure != nil && failure.Code == "DirectorySearchTooLarge":
			problem = "too many results; narrow your search"
		case accessRejected(failure):
			problem = fleetview.ErrorMessage(*failure, fleetclient.Request{})
		}
		reply = searchFailed{problem}
	}
	f, admitted := f.admitted(message.machine, message.text, message.revision, reply)
	if !admitted {
		return nil
	}
	m.clearDirectorySearchCommand()
	m.form.createForm = f.refreshPick(m.createWorld())
	m.invalidateAccess(message.machine, message.result.Error)
	return nil
}

func (m *model) receipt(text string) { m.status.publish(statusReceipt{text}) }
func (m *model) fail(text string)    { m.status.fail(text) }

func (m *model) refuse(text string) { m.status.fail(text) }

// accessRejected reports a failure that holds for its whole host until the next inventory.
func accessRejected(failure *fleetclient.Failure) bool {
	return failure != nil && (failure.Code == "Unauthenticated" || failure.Code == "MachineIdentityMismatch")
}

// Auth and identity failures are authoritative even before the next inventory.
func (m *model) invalidateAccess(machine string, failure *fleetclient.Failure) {
	if !accessRejected(failure) {
		return
	}
	index := m.peerIndex(machine)
	if index < 0 {
		return
	}
	m.clearHostObservation(index, failure)
}

func (m *model) clearHostObservation(index int, failure *fleetclient.Failure) {
	m.fenceInventory(index)
	owner := m.inventoryLanes[index]
	if owner.watch != nil {
		owner.watch.cancel()
		owner.watch = nil
	}
	owner.trailing, owner.ready = false, nil
	peer := &m.peers[index]
	*peer = fleetclient.Peer{Machine: peer.Machine, Label: peer.Label, Error: failure}
	m.afterInventory(peer.Machine)
}
func (m *model) selectedRow() *fleetclient.Row {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return nil
	}
	if row := m.selectedEntry(); row != nil && row.key.kind == browserSession {
		return row.owner
	}
	return nil
}

func (m *model) selectedRef() fleetclient.Reference {
	if row := m.selectedRow(); row != nil {
		return row.Session.Ref.Reference
	}
	return fleetclient.Reference{}
}
