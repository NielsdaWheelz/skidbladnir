package sessionui

import (
	"errors"
	"fmt"
	"image/color"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type rail struct {
	client    *compositor.Client
	state     compositor.State
	closing   *closingVisit
	moving    bool
	mutations sync.WaitGroup
	err       error
	title     string
	titleBusy bool
	queued    int
	// tabs[n] is the session of tab n+1, zero while that number is free.
	tabs              [9]browserRowKey
	tabRevision       [9]uint64
	waitingReader     *readerOpen
	unlistedReaderTab int // a newly created child may appear in the inventory after its reader opens
	activeTab         int // 1-based, retained when the list has the keys; zero when empty.
}

type visit struct {
	ref              fleetclient.Reference
	generation       string
	live             *api.LiveTarget
	store            api.StoreIncarnation
	observedStore    api.StoreIncarnation
	route            string
	id, name, host   string
	returnTo         *passageView
	tab              int
	presented        bool
	ignoredPaneInput bool
	// Until the first output, a rejected replacement can return to its source.
	previous          tenant
	previousStageKeys bool
	restoreNotice     string
}

// One terminal visit can end on either side of its close receipt.
type closingVisit struct {
	visit      *visit
	proposal   *branchDialog
	closed     bool
	disconnect string
}

func (m *model) settleClosingVisit(proposal *branchDialog, retired []api.LiveTarget) {
	match := m.rail.closing
	if match == nil || match.proposal != proposal {
		return
	}
	match.closed = match.visit.live != nil && slices.Contains(retired, *match.visit.live)
	if match.disconnect != "" && !match.closed && m.status.operation == proposal.operation {
		m.showVisitFailure(match.disconnect)
	}
	if !match.closed || match.disconnect != "" || m.nativeVisit() != match.visit {
		m.rail.closing = nil
	}
}

func (m *model) showVisitFailure(text string) {
	if current, ok := m.status.result().(statusFailure); (m.busy || m.rail.closing != nil) && ok {
		text = current.text + " · " + text
	}
	m.fail(text)
}

func (m *model) finishVisit(current *visit, outcome compositor.StageOutcome) {
	subject := current.subject() + " · "
	summary := outcome.Summary
	if outcome.Kind == "" {
		summary = "attachment ended; its outcome is unknown"
	}
	parts := outcome.Diagnostics
	if current.ignoredPaneInput {
		parts = append(parts, "early input ignored")
	}
	if summary != "" && outcome.Kind != compositor.StageDetached {
		parts = append([]string{summary}, parts...)
	}
	if match := m.rail.closing; match != nil && match.visit == current {
		if outcome.Kind == compositor.PostReadyDisconnect {
			if match.closed {
				m.rail.closing = nil
			} else {
				match.disconnect = subject + strings.Join(parts, " · ")
			}
			return
		}
		m.rail.closing = nil
	}
	if len(parts) != 0 {
		m.showVisitFailure(subject + strings.Join(parts, " · "))
	}
}

func (v *visit) subject() string { return v.name + " on " + v.host }

type compositorWake struct{}
type movementResult struct {
	attempt *visit
	err     error
}

type titleSet struct {
	title string
	err   error
}

func (m *model) updateTitle() tea.Cmd {
	r := &m.rail
	if r.client == nil || r.titleBusy {
		return nil
	}
	var parts []string
	switch r.queued {
	case 0:
	case 1:
		parts = append(parts, "1 needs input")
	default:
		parts = append(parts, fmt.Sprintf("%d need input", r.queued))
	}
	var name string
	if p := m.chat(); p != nil {
		name = p.name
	} else if v := m.nativeVisit(); v != nil && v.presented && r.state.Live {
		name = v.name
	}
	if name != "" {
		if node := m.tree[m.shown().ref.SessionRef()]; node != nil {
			name = node.row.Session.Name
		}
		parts = append(parts, displaytext.SingleLine(name))
	}
	title := strings.Join(append(parts, "skid"), " · ")
	if title == r.title {
		return nil
	}
	r.titleBusy = true
	client, done := r.client, make(chan titleSet, 1)
	r.mutations.Go(func() { done <- titleSet{title, client.SetTitle(title)} })
	return func() tea.Msg { return <-done }
}

func (m *model) waitForCompositor() tea.Cmd {
	ctx, woken := m.ctx, m.rail.client.Woken()
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case <-woken:
			return compositorWake{}
		}
	}
}

func (m *model) endBrowserFocus() {
	m.status.disarmCancel()
	if p := m.savedBrowser.detail; p != nil {
		p.stop()
	}
	m.clearDirectorySearchCommand()
}

// Only a key handoff can be in flight. Read and discard any queued rail input
// until its result has been reconciled against the compositor.
func (m *model) moveKeys(change func() movementResult) tea.Cmd {
	m.touch = touch{}
	m.rail.moving = true
	done := make(chan movementResult, 1)
	m.rail.mutations.Go(func() { done <- change() })
	return func() tea.Msg { return <-done }
}

func (m *model) finishMovement(result movementResult) tea.Cmd {
	m.rail.moving = false
	returns := m.rail.state.Returns
	command := m.readRail(result.attempt)
	if o := m.navOpening; o != nil && o.ready != nil {
		ready := *o.ready
		o.ready = nil
		m.readyPaneNative(ready)
	}
	if q := m.bar; q != nil && result.err != nil {
		if origin, native := q.origin.(navNative); native {
			m.bar, m.home = nil, homePending{origin}
			m.fail("could not take the keys for close · press ctrl+] x again")
			return command
		}
	}
	if v := m.nativeVisit(); result.err != nil && m.rail.err == nil && v != nil && returns == m.rail.state.Returns {
		m.fail("could not return the keys to " + v.subject() + ".")
	}
	return command
}

func (m *model) enter(ref fleetclient.Reference) tea.Cmd { return m.openTab(ref, 0) }

func (m *model) freeTab() int {
	return slices.Index(m.rail.tabs[:], browserRowKey{}) + 1
}

func (m *model) currentTab() int {
	if m.rail.activeTab != 0 {
		return m.rail.activeTab
	}
	return m.freeTab()
}

func (m *model) selectRemainingTab() {
	if n := m.rail.activeTab; n != 0 && m.rail.tabs[n-1] != (browserRowKey{}) {
		return
	}
	m.rail.activeTab = slices.IndexFunc(m.rail.tabs[:], func(key browserRowKey) bool {
		return key != (browserRowKey{})
	}) + 1
}

func (m *model) setTab(number int, key browserRowKey) {
	if number != 0 && m.tabRow(key) != nil {
		m.writeTab(number, key)
		m.rail.activeTab = number
	}
}

func (m *model) writeTab(number int, occupant browserRowKey) {
	slot := &m.rail.tabs[number-1]
	if *slot != occupant {
		*slot = occupant
		m.rail.tabRevision[number-1]++
	}
}

// A browser row has room for one number. Prefer the active tab when several
// slots hold the same target. A shell's session row and pane row open it alike.
func (m *model) tabNumber(key browserRowKey) int {
	if key.kind == browserSession && key.actor.PID == 0 {
		key.kind = browserRaw
	}
	if n := m.rail.activeTab; n != 0 && m.rail.tabs[n-1] == key {
		return n
	}
	return slices.Index(m.rail.tabs[:], key) + 1
}

func rawTabKey(target fleetclient.RawTerminalTarget) browserRowKey {
	return browserRowKey{kind: browserRaw, ref: target.Reference, id: target.Generation}
}

// Managed tabs reopen the app conversation. Terminal tabs retain their exact
// writer or owned shell, even when another pane gains focus.
func (m *model) tabRow(key browserRowKey) *fleetclient.Row {
	node := m.tree[key.ref.SessionRef()]
	if node == nil {
		return nil
	}
	row := &node.row
	switch key.kind {
	case browserSession:
		if key.ref.ConversationID != "" && key.ref == row.Session.Ref.Reference && canVisitManagedSession(row.Session) ||
			key.actor.PID != 0 && sessionBrowserRow(row).key == key {
			return row
		}
	case browserRaw:
		if row.Session.HasTerminal(fleetclient.RawTerminalTarget{Reference: key.ref, Generation: key.id}) {
			return row
		}
	}
	return nil
}

func (m *model) goToTab(number int) tea.Cmd {
	m.cancelReaderOpen()
	key := m.rail.tabs[number-1]
	if v := m.nativeVisit(); v != nil && v.presented && key == rawTabKey(fleetclient.RawTerminalTarget{Reference: v.ref, Generation: v.generation}) {
		return m.returnStageKeys(v.id)
	}
	row := m.tabRow(key)
	if row == nil || !m.rowVisitAllowed(*row) {
		m.refuse("this tab's session is no longer available")
		return nil
	}
	if key.kind == browserRaw {
		return m.openShellTarget(row, fleetclient.RawTerminalTarget{Reference: key.ref, Generation: key.id}, number)
	}
	return m.openManagedTab(row, number, nil)
}

func (m *model) closeTab(n int) tea.Cmd {
	if n == 0 {
		return nil
	}
	if n != m.rail.activeTab {
		m.writeTab(n, browserRowKey{})
		return nil
	}
	m.cancelReaderOpen()
	// Detaching a visit can fail. Retire the tab only after the visit ends.
	if v := m.nativeVisit(); v != nil {
		if err := m.rail.client.Table(v.id); err != nil {
			m.fail("could not detach from " + v.subject() + ".")
			return nil
		}
		v.returnTo, v.previous, v.tab = nil, nil, 0
	}
	m.hideReader()
	m.writeTab(n, browserRowKey{})
	m.selectRemainingTab()
	if m.nativeVisit() != nil {
		return m.readRail(nil)
	}
	return nil
}

// A zero number opens in the current slot. An explicit number crosses tabs
// without adding a step to the reader's Back history.
func (m *model) openTab(ref fleetclient.Reference, number int) tea.Cmd {
	m.cancelReaderOpen()
	row := m.rowForReference(ref)
	if row == nil || row.Session.Ref.Reference != ref {
		m.fail("session no longer listed at that pane; nothing was sent.")
		return nil
	}
	switch open := row.Session.Open; open.Kind {
	case "managed":
		if canVisitManagedSession(row.Session) {
			return m.openManagedTab(row, number, nil)
		}
		m.fail("the host did not offer a supported conversation")
	case "direct":
		return m.openShellTarget(row, fleetclient.RawTerminalTarget{Reference: ref}, number)
	case "terminal":
		for _, pane := range row.Session.RawPanes {
			if pane.PaneID == open.PaneID && pane.Generation == open.Generation {
				return m.openShellTab(row, pane, number)
			}
		}
		m.fail("the selected terminal changed. refresh sessions.")
	case "choosePane":
		m.setExpanded(ref.SessionRef(), true)
	case "external", "unsupported":
		m.fail(sessionSurfaceRefusal(row))
	default:
		m.fail("unsupported session")
	}
	return nil
}

func (m *model) openShellTab(row *fleetclient.Row, pane api.RawPane, number int) tea.Cmd {
	return m.openShellTarget(row, row.Session.RawTerminal(pane), number)
}

func (m *model) openShellTarget(row *fleetclient.Row, target fleetclient.RawTerminalTarget, number int) tea.Cmd {
	if !m.rowVisitAllowed(*row) {
		m.fail("terminal changed · reopen from sessions")
		return nil
	}
	target = row.Session.BindRawTerminal(target)
	var route string
	var observedStore api.StoreIncarnation
	if i := m.peerIndex(row.Machine); i >= 0 && i < len(m.inventoryLanes) && m.inventoryLanes[i] != nil && m.peers[i].LifecycleAuthority != nil {
		route = m.inventoryLanes[i].route
		observedStore = m.peers[i].LifecycleAuthority.StoreIncarnation
	}
	if caps := m.retainedAuthority(row.Machine); caps != nil {
		target.Store = caps.StoreIncarnation
	}
	if target.Live == nil {
		m.fail("terminal changed · reopen from sessions")
		return nil
	}
	m.cancelReaderOpen()
	tab := number
	if tab == 0 {
		tab = m.currentTab()
	}
	m.prepareOpen(row, number)
	if v := m.nativeVisit(); v != nil && v.ref == target.Reference && v.generation == target.Generation &&
		v.route == route && v.observedStore == observedStore && v.store == target.Store &&
		(v.live == nil && target.Live == nil || v.live != nil && target.Live != nil && *v.live == *target.Live) {
		if number != 0 && v.tab != tab {
			v.returnTo = nil
		}
		v.tab = tab
		if v.presented {
			m.setTab(tab, rawTabKey(target))
		}
		if m.nav != nil && m.nav.origin == (navNative{v}) {
			return m.resumePane(m.nav.origin)
		}
		if m.rail.state.StageKeys {
			return nil
		}
		return m.returnStageKeys(v.id)
	}
	candidate := &visit{ref: target.Reference, generation: target.Generation, live: target.Live, store: target.Store, route: route, observedStore: observedStore, name: displaytext.SingleLine(row.Session.Name),
		host: displaytext.SingleLine(row.Label), tab: tab, previous: m.tenant}

	if number == 0 {
		candidate.returnTo = m.chat()
	}
	if v := m.nativeVisit(); v != nil {
		if v.presented {
			candidate.previous, candidate.previousStageKeys = v, m.rail.state.StageKeys
		} else {
			candidate.previous, candidate.previousStageKeys = v.previous, v.previousStageKeys
		}
	}
	m.hideReader()
	return m.startVisit(candidate, true)
}

func (m *model) prepareOpen(row *fleetclient.Row, number int) {
	if number != 0 {
		m.activationDisarmed = false
		m.selectLinkedRow(row)
	}
	m.endSearch()
	m.reveal = time.Time{}
	m.revealGeneration++
}

func (m *model) startVisit(candidate *visit, stageKeys bool) tea.Cmd {
	opening := m.beginPaneOpening(paneNativeOpening{candidate})
	if opening {
		candidate.previous = nil
	}
	client := m.rail.client
	target := fleetclient.RawTerminalTarget{Reference: candidate.ref, Generation: candidate.generation, Live: candidate.live, Store: candidate.store}
	return m.schedulePaneOpening(func() tea.Cmd {
		candidate.id = client.ReserveVisit()
		return m.moveKeys(func() movementResult {
			// Record the tab only after the native stage has presented output.
			_ = client.Visit(candidate.id, target.Encode(), stageKeys, opening)
			return movementResult{attempt: candidate}
		})
	})
}

// tabbed is whether a tab exists, which the tab bar shows.
func (m *model) tabbed() bool { return m.rail.tabs != ([9]browserRowKey{}) }

func (m *model) stage() (left, top, width, height int) {
	if m.standalone || m.rail.client == nil && m.rail.state.Stage == (compositor.Stage{}) {
		return 0, 0, m.width, m.footer().body()
	}
	r := m.rail.state.Stage
	return r.Left, r.Top, r.Width, r.Height
}

func (m *model) stageFits() bool { return m.rail.state.Stage.Fits() }

// The command result is not a layout or input verdict. An acknowledged or
// uncertain start is adopted only when the compositor reports its exact id.
func (m *model) readRail(attempt *visit) tea.Cmd {
	// A concurrent reply cannot adopt a pending movement's pane.
	if m.rail.moving {
		return nil
	}
	state, err := m.rail.client.State()
	if err != nil {
		m.rail.err = err
		return tea.Quit
	}
	// A rail read can be followed by dispatch in the same input event.
	defer m.reconcileSavedRows()
	old := m.rail.state
	returned := state.Returns != old.Returns
	outerChanged := !state.Focused || state.FocusEvents != old.FocusEvents
	if state.Columns != old.Columns || state.Rows != old.Rows ||
		state.Live != old.Live || state.StageKeys != old.StageKeys || state.Visit != old.Visit || returned {
		m.touch = touch{}
	} else if state.Focused != old.Focused {
		// The click that focuses the terminal can be pressed before this read.
		// Losing focus ends a press too: the browser hears no blur without the keys.
		m.touch.hovered = pointerTarget{}
		if !state.Focused {
			m.touch.pressed = pointerTarget{}
		}
	}
	if state.StageKeys || outerChanged {
		m.savedBrowser.prefix = nil
	}
	// Pane selection changes physical delivery, not the question's place.
	// A captured stage press still counts when the rail is selected again
	// before this read.
	if state.StagePresses != old.StagePresses || returned && state.StageKeys {
		m.closeBar()
		m.home = nil
	} else if outerChanged {
		m.blurCloseBar()
	}
	m.blurred = !state.Focused
	if old.Focused && outerChanged {
		m.endBrowserFocus()
	}
	if state.End == "size" && !state.Stage.Fits() {
		state.Notice = attachSize
	}
	m.rail.state = state
	if old.Focused && outerChanged {
		m.revokePaneOpening()
	}
	m.width, m.height = state.Columns, state.Rows
	if state.Live || m.chat() != nil || m.page() != nil {
		m.width = compositor.RailColumns
	}
	resized := m.sizeReader()
	if attempt != nil && state.Visit == attempt.id {
		if match := m.rail.closing; match != nil && match.visit.id != attempt.id && match.closed {
			m.rail.closing = nil
		}
		m.tenant = attempt
	}
	current := m.nativeVisit()
	if current == nil && state.Live || current != nil && state.Visit != current.id {
		m.rail.err = errors.New("the compositor reported an unrequested visit")
		return tea.Quit
	}
	if current != nil && !current.presented && state.Presented {
		current.presented = true
		m.setTab(current.tab, rawTabKey(fleetclient.RawTerminalTarget{Reference: current.ref, Generation: current.generation}))
		current.previous = nil
	}
	if o := m.navOpening; o != nil && o.revoked && current != nil && state.Live &&
		o.destination == (paneNativeOpening{current}) && !m.rail.moving {
		m.failPaneNative(current)
		return tea.Batch(resized, m.moveKeys(func() movementResult {
			return movementResult{err: m.rail.client.Table(current.id)}
		}))
	}
	sending := m.quotaDetails.pending != nil
	if returned && current != nil && !m.busy && !sending {
		m.endSearch()
		m.selectVisit(current.ref)
		if attempt != nil && current.restoreNotice != "" {
			m.fail(current.restoreNotice)
		}
	}
	if current == nil || state.Live {
		if attempt != nil && state.Visit != attempt.id {
			m.failPaneNative(attempt)
			text := "attach failed for " + attempt.subject() + "."
			if attempt.ignoredPaneInput {
				text += " · early input ignored"
			}
			if attempt.restoreNotice != "" {
				text = attempt.restoreNotice + " · " + text
			}
			m.fail(text)
			if m.tenant == nil {
				return m.restoreAfterFailure(attempt)
			}
			if current != nil {
				m.selectVisit(current.ref)
			}
		}
		return resized
	}
	closing := m.rail.closing != nil && m.rail.closing.visit == current
	m.tenant = nil
	m.losePaneVisit(current)
	m.failPaneNative(current)
	switch state.End {
	case "rail":
	case "size":
		if v := m.rail.closing; v != nil && v.visit == current {
			m.rail.closing = nil
		}
		return tea.Batch(resized, m.refresh(true))
	case "exit":
		outcome, err := m.rail.client.Outcome(current.id)
		if err != nil && outcome.Kind == "" {
			outcome = compositor.StageOutcome{Kind: compositor.StageOther, Summary: "attachment ended; its outcome could not be read"}
		} else if err != nil {
			outcome.Diagnostics = append(outcome.Diagnostics, "visit outcome could not be retired")
		}
		m.finishVisit(current, outcome)
		if failure, ok := m.status.result().(statusFailure); ok && !current.presented && current.restoreNotice != "" {
			m.fail(current.restoreNotice + " · " + failure.text)
		}
	}
	if match := m.rail.closing; match != nil && match.visit == current && state.End != "exit" {
		m.rail.closing = nil
	}
	if attempt != nil && state.Visit != attempt.id {
		m.showVisitFailure("attach failed for " + attempt.subject())
	}
	refresh := resized
	if !closing {
		refresh = tea.Batch(resized, m.refresh(true))
	}
	if attempt != nil && state.Visit != attempt.id {
		return tea.Batch(refresh, m.restoreAfterFailure(attempt))
	}
	if state.End == "exit" && !current.presented {
		return tea.Batch(refresh, m.restoreAfterFailure(current))
	}
	if p := current.returnTo; p != nil {
		return tea.Batch(refresh, m.resumeReader(p))
	}
	return refresh
}

// A replacement respawns the pane, so returning to the preceding terminal
// means attaching again. A restore has no previous visit of its own.
func (m *model) restoreAfterFailure(failed *visit) tea.Cmd {
	return m.restoreTenant(failed.previous, failed.previousStageKeys)
}

func (m *model) restoreTenant(previous tenant, stageKeys bool) tea.Cmd {
	if p, ok := previous.(*passageView); ok {
		return m.resumeReader(p)
	}
	old, ok := previous.(*visit)
	if !ok {
		return nil
	}
	key := rawTabKey(fleetclient.RawTerminalTarget{Reference: old.ref, Generation: old.generation})
	row := m.tabRow(key)
	if row == nil || !row.Available || m.rail.activeTab != old.tab || old.tab != 0 && m.rail.tabs[old.tab-1] != key {
		return nil
	}
	if old.route != "" {
		i := m.peerIndex(old.ref.Machine)
		if i < 0 || m.client.CurrentRoute(old.ref.Machine) != old.route || m.peers[i].LifecycleAuthority == nil || m.peers[i].LifecycleAuthority.StoreIncarnation != old.observedStore {
			return nil
		}
	}
	prior, _ := m.status.result().(statusFailure)
	return m.startVisit(&visit{ref: old.ref, generation: old.generation, live: old.live, store: old.store, route: old.route, observedStore: old.observedStore, name: old.name, host: old.host,
		returnTo: old.returnTo, tab: old.tab, restoreNotice: prior.text}, stageKeys)
}

// optionKey reports a numbered tab shortcut in skid's chrome.
func (m *model) optionKey(message tea.Msg) bool {
	stroke, pressed := message.(tea.KeyPressMsg)
	return pressed && strings.HasPrefix(stroke.String(), "alt+") &&
		slices.ContainsFunc(m.tableKeys(), func(entry key) bool { return slices.Contains(entry.keys, stroke.String()) })
}

func (m *model) browserInput(message tea.Msg, painted pointerHit) tea.Cmd {
	if m.rail.moving {
		return nil
	}
	var ended, action tea.Cmd
	if m.nativeVisit() != nil {
		ended = m.readRail(nil)
		if m.height < minimumHeight || m.rail.moving || m.rail.err != nil || m.chat() != nil {
			return ended
		}
		if _, pointer := message.(tea.MouseMsg); !pointer && m.rail.state.StageKeys {
			return ended
		}
	}
	switch message := message.(type) {
	case tea.KeyPressMsg:
		action = m.onKey(message)
	case tea.PasteMsg:
		if field, changed := m.activeBrowserField(); field != nil {
			if field.paste(message.Content) {
				m.selectField(field)
				if changed != nil {
					action = changed()
				}
			}
		}
	case tea.MouseMsg:
		action = m.pointerInput(message, painted)
	}
	return tea.Batch(ended, action)
}

func (m *model) returnStageKeys(visitID string) tea.Cmd {
	client := m.rail.client
	return m.moveKeys(func() movementResult {
		return movementResult{err: client.Keys(visitID, true)}
	})
}

// paintGround has tmux quiet the session where the terminal's colours are
// known; the browser draws its dividers and quiets its list itself.
func (m *model) paintGround() tea.Cmd {
	if m.ground.raise == nil {
		return nil
	}
	quiet := color.NRGBAModel.Convert(m.ground.pigments[quietRole]).(color.NRGBA)
	if err := m.rail.client.Paint(fmt.Sprintf("#%02x%02x%02x", quiet.R, quiet.G, quiet.B)); err != nil {
		m.rail.err = err
		return tea.Quit
	}
	return nil
}

// Revealing the count gives the rail the keys without opening another session.
func (m *model) revealFamily(ref fleetclient.Reference) tea.Cmd {
	if !m.shown().ref.SessionEqual(ref) || !m.showFamily(ref) {
		m.fail(listingChanged)
		return nil
	}
	m.scrollToFirstChild()
	if m.chat() != nil {
		m.nav, m.listKeys = nil, true
		return nil
	}
	current := m.nativeVisit()
	if current == nil || m.nav != nil || !m.rail.state.StageKeys {
		return nil
	}
	client := m.rail.client
	return m.moveKeys(func() movementResult {
		return movementResult{err: client.Keys(current.id, false)}
	})
}
