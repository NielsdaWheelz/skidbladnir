// Package sessionui presents the same fleet client as one terminal browser.
package sessionui

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
	"github.com/charmbracelet/colorprofile"
	uv "github.com/charmbracelet/ultraviolet"
)

type inventoryMsg struct {
	owner      *inventoryLane
	generation uint64
	result     fleetclient.Result
}
type contextMsg struct {
	owner      *inventoryLane
	generation uint64
	peer       fleetclient.Peer
}
type notificationMsg struct {
	generation uint64
	state      attention.State
	err        error
}
type fleetMsg struct{}
type tickMsg struct{}
type actionMsg struct {
	owner            *inventoryLane
	machine, subject string
	result           fleetclient.Result
}
type searchMsg struct {
	machine  string
	revision int
	result   fleetclient.Result
}
type revealMsg struct{ generation int }

type model struct {
	ground                ground
	ctx                   context.Context
	client                *fleetclient.Client
	fleetPending          bool
	peers                 []fleetclient.Peer
	rows                  []fleetclient.Row
	cursor                int
	guest                 bool
	busy                  bool
	closing               *branchDialog // submitted proposal, independent of the fold on screen
	width, height         int
	notice                string
	noticeFailure         bool
	feedback              actionCaption
	activationDisarmed    bool
	history               []actionDetail
	nextDetail            uint64
	detailIndex           int
	detailOffset          int
	detailsFrom           foldKind
	metadataChecks        []*metadataEditor
	parkedWrite           *lostDraft // original editor still owns the outstanding request
	pending               fleetclient.Request
	fold                  fold
	band                  bool
	reveal                time.Time // start of the active reveal
	now                   time.Time // shared by every projection of this update
	revealGeneration      int
	form                  createDraft
	field                 int
	groupSelection        groupSelection
	parentSelection       fieldSelection[api.SessionRef]
	view                  selectedView
	parentEditor          *parentEditor
	parkedParents         map[api.SessionRef]*parentEditor
	metadata              *metadataEditor
	top                   int
	searchRevision        int
	searchCancel          context.CancelFunc
	searchState           directorySearchState
	searchProblem         string
	searchOmitted         bool
	searchDirectories     []string
	directorySelection    fieldSelection[string]
	blurred               bool
	paintedPointer        pointerHit
	touch                 touch
	firstQueued           api.StatusSign
	pendingReadyByPaneRef map[fleetclient.Reference]*attention.Foreground
	notificationFailed    bool
	rail                  rail
	side                  side
	inventoryLanes        []*inventoryLane
	notificationLane      lane
	usageLane             lane
	tree                  map[api.SessionRef]*treeNode
	expanded              map[api.SessionRef]bool
	usagePeers            []usagePeer
	claudeUsage           []fleetclient.ProfileUsage
	usageNext             time.Time
	bankReads             map[quotaTarget]*bankRead
	quotaDetails          quotaDetails
	quotaReceipts         map[quotaTarget]quotaReceipt
	// sessionSearch is whether the search box has the keys, and the view and row
	// a search returns to.
	sessionSearch struct {
		typing bool
		from   selectedView
		row    fleetclient.Reference
	}
}

// A receipt can use the existing caption without taking any table input.
type actionCaption struct {
	text    string
	role    role
	expires time.Time
}

// Run browses until quit, cancels its reads and joins any compositor mutation.
func Run(ctx context.Context, client *fleetclient.Client, input, output *os.File, compositorClient *compositor.Client) error {
	state, err := compositorClient.State()
	if err != nil {
		return err
	}
	browserContext, cancel := context.WithCancel(ctx)
	m := &model{
		ground: ground{pigments: plainPigments},
		ctx:    browserContext, client: client,
		rail:   rail{client: compositorClient, state: state},
		cursor: -1, width: state.Columns, height: state.Rows, now: time.Now(),
	}
	m.claudeUsage = client.KnownClaudeUsage()
	for _, machine := range client.Machines() {
		m.peers = append(m.peers, fleetclient.Peer{Label: machine.Label, Machine: machine.Handle})
		m.inventoryLanes = append(m.inventoryLanes, &inventoryLane{})
		m.usagePeers = append(m.usagePeers, usagePeer{machine: machine})
	}
	m.ground.noColor = os.Getenv("NO_COLOR") != ""
	if m.ground.noColor {
		m.ground.profile = colorprofile.ASCII
		m.ground.note = "colours: plain; NO_COLOR requested."
	} else {
		// The device reply can arrive before Bubble Tea's initial profile message.
		m.ground.profile = colorprofile.Detect(output, os.Environ())
	}
	_, err = tea.NewProgram(m, tea.WithContext(browserContext), tea.WithInput(input), tea.WithOutput(output), tea.WithColorProfile(m.ground.profile)).Run()
	cancel()
	m.rail.mutations.Wait()
	return errors.Join(err, m.rail.err)
}
func (m *model) Init() tea.Cmd {
	var query tea.Cmd
	if !m.ground.noColor {
		query = tea.Raw(groundQuery)
	}
	return tea.Batch(query, m.refresh(false), m.refreshUsage(false), tick(), m.waitForCompositor())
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

func (m *model) execute(request fleetclient.Request, subject string) tea.Cmd {
	if m.fold.ownsNotice {
		m.inform("")
	}
	m.pending = request
	m.busy = true
	machine := request.Ref.Machine
	if request.Operation == "start" {
		machine = request.MachineID.String()
	}
	var owner *inventoryLane
	if index := m.peerIndex(machine); index >= 0 {
		m.checkInventory(index)
		owner = m.inventoryLanes[index]
		owner.writing = true
		m.rebuild()
	}
	ctx, client := m.ctx, m.client
	return func() tea.Msg {
		return actionMsg{owner: owner, machine: machine, subject: subject, result: client.Execute(ctx, request)}
	}
}

func (m *model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	painted := m.paintedPointer
	m.paintedPointer = pointerHit{}
	if m.rail.err != nil {
		return m, tea.Quit
	}
	var command tea.Cmd
	m.now = time.Now()
	switch message := message.(type) {
	case tea.RawMsg:
		if m.ground.note == "" && message.Msg == groundQuery {
			ctx := m.ctx
			command = func() tea.Msg {
				timer := time.NewTimer(time.Second)
				defer timer.Stop()
				select {
				case <-timer.C:
					return groundExpired{}
				case <-ctx.Done():
					return nil
				}
			}
		}
	case tea.ForegroundColorMsg:
		if m.ground.note == "" {
			m.ground.ink = message.Color
		}
	case tea.BackgroundColorMsg:
		if m.ground.note == "" {
			m.ground.base = message.Color
		}
	case uv.PrimaryDeviceAttributesEvent:
		if m.ground.note == "" {
			command = m.settleGround(true)
		}
	case groundExpired:
		if m.ground.note == "" {
			command = m.settleGround(false)
		}
	case tea.WindowSizeMsg:
		if message.Width != m.width || message.Height != m.height {
			m.touch = touch{}
		}
		if !m.rail.moving {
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
		if m.searchState != directorySearchIdle {
			m.clearDirectorySearch()
		}
	case tea.FocusMsg:
		m.blurred = false
	case tickMsg:
		if !m.feedback.expires.IsZero() && !m.now.Before(m.feedback.expires) {
			m.feedback = actionCaption{}
		}
		// The terminal never reports the pointer leaving: a hover ends once it
		// has rested a whole tick.
		if m.touch.rested {
			m.touch.hovered = pointerTarget{}
		}
		m.touch.rested = true
		command = tea.Batch(m.refresh(false), m.refreshUsage(false), tick())
	case revealMsg:
		if message.generation == m.revealGeneration && !m.reveal.IsZero() {
			if m.now.Sub(m.reveal) < revealFrames*revealFrame {
				command = m.revealTick()
			} else {
				m.reveal = time.Time{}
			}
		}
	case fleetMsg:
		command = tea.Batch(m.onFleet(), m.reconcileQuotaDetail())
	case checkoutMsg:
		m.acceptCheckout(message)
	case editorMsg:
		m.onEditor(message)
	case reviewClosed:
		command = m.readerClosed(message)
	case usageMsg:
		command = tea.Batch(m.acceptUsage(message), m.reconcileQuotaDetail())
	case bankReadMsg:
		if m.bankReads[message.target] == message.read {
			message.read.detail = message.detail
			message.read.receivedAt = message.receivedAt
			m.invalidateAccess(message.target.machine, message.failure)
		}
	case quotaReadMsg:
		m.acceptQuotaDetail(message)
	case quotaRedeemMsg:
		command = m.acceptQuotaRedemption(message)
	case quotaHandoffMsg:
		d := &m.quotaDetails
		if d.target == message.target && d.generation == message.generation {
			d.handoff = "opened claude usage settings · verify the browser login there"
			if message.err != nil {
				d.handoff = "could not open the browser · use the address above"
			}
		}
	case inventoryMsg:
		command = tea.Batch(m.acceptInventory(message), m.reconcileQuotaDetail())
	case contextMsg:
		command = m.acceptContext(message)
	case notificationMsg:
		command = m.acceptNotifications(message)
	// Keys that left while a write was in flight close nothing: read the
	// compositor before the write's result releases the browser.
	case actionMsg:
		command = tea.Batch(m.readRail(nil), m.onAction(message))
	case branchClosedMsg:
		command = tea.Batch(m.readRail(nil), m.onBranchClosed(message))
	case branchPreviewMsg:
		m.onPreview(message)
	case searchMsg:
		command = m.onSearch(message)
	case tea.PasteMsg, tea.KeyPressMsg:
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
	frame := m.frame()
	m.top = frame.top
	return m, tea.Batch(command, m.paintSide(), m.reconcileBankReads(frame.bankedReads))
}

func (m *model) onFleet() tea.Cmd {
	m.fleetPending = false
	if !m.reconcileFleet() {
		return nil
	}
	commands := []tea.Cmd{m.refreshUsage(false)}
	for index, lane := range m.inventoryLanes {
		if !lane.settled {
			commands = append(commands, m.refreshInventory(index, false))
		}
	}
	return tea.Batch(commands...)
}

// onAction reports a finished action. Keys and paste are refused while busy,
// so the action's pending request and fold still own its result.
func (m *model) onAction(message actionMsg) tea.Cmd {
	if parked := m.parkedWrite; parked != nil {
		defer func() {
			m.releaseDraftOwner(parked)
			m.parkedWrite = nil
		}()
	}
	operation, result := m.pending.Operation, message.result
	if (operation == "start" || operation == "shell") && m.ctx.Err() != nil {
		return nil // the browser is closing: never enter what it created
	}
	m.busy = false
	index := slices.Index(m.inventoryLanes, message.owner)
	if index >= 0 {
		message.owner.writing = false
	}
	if operation == "start" && result.OK {
		created := result.Value.(fleetclient.StartResult)
		if created.Failure != nil {
			failure := *created.Failure
			failure.Target = created.Target
			result = fleetclient.Result{Error: &failure}
		} else {
			result.Value = *created.Terminal
		}
	}
	if !result.OK {
		if index >= 0 {
			m.invalidateAccess(message.machine, result.Error)
		}
		m.onActionFailure(operation, message.subject, result.Error)
		if m.fold.metadata() || m.fold.kind == foldParent {
			m.fold.ownsNotice = true
		}
		return m.refreshMutation(index)
	}
	switch operation {
	case "start", "shell":
		m.fold = fold{}
		m.clearDirectorySearch()
		value := result.Value.(fleetclient.ObservedSession)
		if index >= 0 {
			return tea.Batch(m.adoptCreated(index, value), m.refreshMutation(index))
		}
		m.inform("terminal created on " + value.Label + ".")
	case "group", "rename":
		m.completeMetadata(message.subject, nil)
	case "settle-parent":
		report := result.Value.(fleetclient.ParentEditResult)
		editor := m.parentEditor
		if editor != nil {
			editor.settling = false
			if report.SettlementFailure == nil {
				editor.pending = nil
			}
		}
		if report.SettlementFailure != nil {
			m.fail("previous parent change settlement pending; use ctrl-e to review")
			m.fold.ownsNotice = true
		} else if editor != nil && editor.committed {
			editor.committed, editor.applied = false, true
			if m.fold.lost == nil && m.parkedWrite == nil {
				m.fold = fold{}
				m.parentEditor = nil
			}
			if report.CleanupFailure != nil {
				m.inform("parent changed · former parent cleanup pending")
			}
		} else if report.CleanupFailure != nil {
			m.inform("previous parent change settled · former parent cleanup pending; review and save")
		} else {
			m.inform("previous parent change settled; review and save")
			m.fold.ownsNotice = true
		}
		return m.refresh(true)
	case "set-parent":
		report := result.Value.(fleetclient.ParentEditResult)
		if e := m.parentEditor; e != nil {
			e.applied = true
			e.unconfirmed = false
		}
		text := message.subject + ": parent changed"
		if report.CleanupFailure != nil {
			text += " · former parent cleanup pending"
		}
		if report.SettlementFailure != nil {
			text += "; settlement pending · ctrl-e review"
			if m.parentEditor != nil {
				m.parentEditor.committed = true
				m.parentEditor.unconfirmed = false
				m.parentEditor.edit = nil
				m.parentEditor.pending = report.PendingGrant
				m.parentEditor.saveFocused = true
			}
		} else if m.fold.lost == nil && m.parkedWrite == nil {
			m.fold = fold{}
			m.parentEditor = nil
		} else {
			m.parentEditor.edit = nil
		}
		if report.CleanupFailure != nil || report.SettlementFailure != nil {
			m.inform(text)
			m.fold.ownsNotice = m.fold.kind == foldParent
		}
	default:
		receipt := result.Value.(api.WriteResult)
		text := message.subject + ": " + fleetview.WriteText(operation, receipt)
		if receipt.Outcome == "unknown" {
			m.fail(text)
		} else if operation == "stop" {
			m.feedback = actionCaption{text: message.subject + " · interrupt sent · stopping unconfirmed", expires: m.now.Add(2 * time.Second)}
		} else {
			m.inform(text)
		}
	}
	return m.refreshMutation(index)
}

func (m *model) onActionFailure(operation, subject string, failure *fleetclient.Failure) {
	if operation == "group" || operation == "rename" {
		m.completeMetadata(subject, failure)
		return
	}
	if operation == "set-parent" && m.parentEditor != nil {
		editor := m.parentEditor
		if failure.ParentEditAborted {
			editor.edit = nil
			editor.unconfirmed = false
			editor.saveFocused = false
		}
		if failure.Code == "ParentEditPending" && failure.PendingGrant != nil {
			editor.pending = failure.PendingGrant
			if failure.ParentEditAborted {
				m.fail(subject + ": parent change aborted; settlement pending · ctrl-e review")
			} else if editor.unconfirmed {
				m.fail(subject + ": parent change unconfirmed; previous change pending · ctrl-e review")
			} else {
				m.fail(subject + ": previous parent change pending; use ctrl-e to review")
			}
			return
		}
		if failure.Dispatch == "unknown" {
			editor.unconfirmed = true
			editor.saveFocused = true
			m.fail(subject + ": parent change unconfirmed")
			return
		}
		if editor.unconfirmed {
			m.fail(subject + ": parent change unconfirmed · " + fleetview.ErrorMessage(*failure, m.pending))
			return
		}
		if failure.Dispatch == "not_sent" {
			editor.edit = nil
		}
		if failure.ParentEditAborted {
			m.fail(subject + ": parent change aborted · " + fleetview.ErrorMessage(*failure, m.pending))
			return
		}
		if failure.Code == "BranchChanged" {
			editor.saveFocused = false
			m.fail(subject + ": parent changed; choose and review again")
			return
		}
	}
	if operation == "settle-parent" && m.parentEditor != nil {
		m.parentEditor.settling = false
		m.fail("previous parent change could not be settled")
		return
	}
	text := subject + ": " + fleetview.ErrorMessage(*failure, m.pending)
	if operation == "start" && m.fold.kind == foldDraft && (failure.Code == "WorkingDirectoryInvalid" || failure.Code == "WorkingDirectoryUnavailable") {
		m.focusForm(formDirectory)
	}
	m.fail(text)
}

// adoptCreated reveals and selects the new session, then attaches it unless the
// session shown has the keys.
func (m *model) adoptCreated(index int, value fleetclient.ObservedSession) tea.Cmd {
	// Creation is a separate sample. Do not attach its observation metadata
	// to this peer's earlier inventory receipt.
	value.Session.TerminalUsage = nil
	value.Session.TerminalFooter = nil
	m.endSearch()
	if m.view.kind == viewNeedsInput || m.view.kind == viewGroup && m.view.label != value.Session.Group {
		m.view = selectedView{kind: viewGroup, label: value.Session.Group}
	}
	created := value.Session.Ref.Reference
	isCreated := func(session fleetclient.Session) bool { return session.Ref.SessionEqual(created) }
	if row := slices.IndexFunc(m.peers[index].Sessions, isCreated); row >= 0 {
		m.peers[index].Sessions[row] = value.Session
	} else {
		m.peers[index].Sessions = append(m.peers[index].Sessions, value.Session)
		slices.SortStableFunc(m.peers[index].Sessions, fleetclient.CompareSessions)
	}
	for id := value.Session.Parent; id != nil; {
		if m.expanded == nil {
			m.expanded = make(map[api.SessionRef]bool)
		}
		m.expanded[*id] = true
		parent := m.tree[*id]
		if parent == nil {
			break
		}
		id = parent.row.Session.Parent
	}
	m.rebuild()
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
	if m.fold.kind != foldDraft || m.form.machine.Handle != message.machine || m.searchRevision != message.revision || m.blurred || !m.directoryAvailable() || m.ctx.Err() != nil {
		return nil
	}
	if m.searchCancel != nil {
		m.searchCancel()
		m.searchCancel = nil
	}
	if !message.result.OK {
		failure := message.result.Error
		m.searchState, m.searchDirectories, m.directorySelection.choice = directorySearchFailed, nil, nil
		problem := "directory search unavailable on " + m.form.machine.Label
		switch {
		case failure != nil && failure.Code == "DirectorySearchTooLarge":
			problem = "too many results; narrow your search"
		case accessRejected(failure):
			problem = fleetview.ErrorMessage(*failure, fleetclient.Request{})
		}
		m.searchProblem = problem
		m.invalidateAccess(message.machine, failure)
		m.fail(problem)
		return nil
	}
	value := message.result.Value.(workdir.SearchResult)
	m.searchState, m.searchDirectories, m.searchOmitted = directorySearchReady, value.Directories, value.Omitted
	if len(value.Directories) > 0 {
		m.directorySelection.choice = &value.Directories[0]
	}
	m.inform("")
	if len(value.Directories) == 0 {
		m.inform("no matching directories")
	} else if value.Omitted {
		m.inform("some directories are not shown")
	}
	return nil
}

// A notice's tone travels with its text: failures read as ember, all else plain.
func (m *model) inform(text string) {
	m.notice, m.noticeFailure, m.fold.ownsNotice = text, false, false
}
func (m *model) fail(text string) { m.notice, m.noticeFailure, m.fold.ownsNotice = text, true, false }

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
	m.fenceInventory(index)
	m.forgetContext(index)
	m.inventoryLanes[index].trailing = true
	m.inventoryLanes[index].ready = nil
	m.peers[index].OK, m.peers[index].Error = false, failure
	m.rebuildFromPeers()
}
func (m *model) selectedRow() *fleetclient.Row {
	if m.cursor < 0 || m.cursor >= len(m.rows) {
		return nil
	}
	return &m.rows[m.cursor]
}

func (m *model) selectedRef() fleetclient.Reference {
	if row := m.selectedRow(); row != nil {
		return row.Session.Ref.Reference
	}
	return fleetclient.Reference{}
}
