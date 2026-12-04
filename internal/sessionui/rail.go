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
	"github.com/NielsdaWheelz/skidbladnir/internal/terminal"
)

type rail struct {
	client    *compositor.Client
	state     compositor.State
	visit     *visit
	closing   *closingVisit
	moving    bool
	mutations sync.WaitGroup
	err       error
	// tabs[n] is the session of tab n+1, zero while that number is free.
	tabs              [9]api.SessionRef
	waitingReader     *readerOpen
	unlistedReaderTab int // a newly created child may appear in the inventory after its reader opens
	activeTab         int // 1-based, retained when the list has the keys; zero when empty.
}

type visit struct {
	ref            fleetclient.Reference
	id, name, host string
	returnTo       *passageView
	tab            int
	presented      bool
	// Until the first output, a rejected replacement can return to its source.
	previous          *visit
	previousReader    *passageView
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

func (m *model) settleClosingVisit(proposal *branchDialog, report fleetclient.CloseReport) {
	match := m.rail.closing
	if match == nil || match.proposal != proposal {
		return
	}
	match.closed = slices.ContainsFunc(report.Targets, func(t fleetclient.CloseOutcome) bool {
		return t.Terminal == "closed" && t.Ref.SessionEqual(match.visit.ref)
	})
	if match.disconnect != "" && !match.closed {
		m.showVisitFailure(match.disconnect)
	}
	if !match.closed || match.disconnect != "" || m.rail.visit != match.visit {
		m.rail.closing = nil
	}
}

func (m *model) showVisitFailure(text string) {
	if (m.busy || m.rail.closing != nil) && m.noticeFailure && m.notice != "" {
		text = m.notice + " · " + text
	}
	m.fail(text)
}

func (m *model) finishVisit(current *visit, outcome compositor.StageOutcome) {
	subject := current.subject() + " · "
	summary := outcome.Summary
	if outcome.Kind == "" {
		summary = "attachment ended; its outcome is unknown"
	}
	match := m.rail.closing
	if match != nil && match.visit.id == current.id && match.visit.ref.SessionEqual(current.ref) {
		if outcome.Kind == compositor.PostReadyDisconnect {
			if !match.closed {
				match.disconnect = subject + summary
			} else {
				m.rail.closing = nil
			}
			summary = ""
		} else {
			m.rail.closing = nil
		}
	}
	parts := outcome.Diagnostics
	if summary != "" {
		parts = append([]string{summary}, parts...)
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
	if result.err != nil && m.rail.err == nil && m.rail.visit != nil && returns == m.rail.state.Returns {
		m.fail("could not return the keys to " + m.rail.visit.subject() + ".")
	}
	return command
}

func (m *model) enter(ref fleetclient.Reference) tea.Cmd { return m.openTab(ref, 0) }

func (m *model) freeTab() int {
	return slices.Index(m.rail.tabs[:], api.SessionRef{}) + 1
}

func (m *model) currentTab() int {
	if m.rail.activeTab != 0 {
		return m.rail.activeTab
	}
	return m.freeTab()
}

func (m *model) selectRemainingTab() {
	if n := m.rail.activeTab; n != 0 && m.rail.tabs[n-1] != (api.SessionRef{}) {
		return
	}
	m.rail.activeTab = slices.IndexFunc(m.rail.tabs[:], func(ref api.SessionRef) bool {
		return ref != (api.SessionRef{})
	}) + 1
}

func (m *model) setTab(number int, ref api.SessionRef) {
	if number != 0 && m.tree[ref] != nil {
		m.rail.tabs[number-1], m.rail.activeTab = ref, number
	}
}

func (m *model) closeTab() tea.Cmd {
	m.cancelReaderOpen()
	n := m.rail.activeTab
	if n == 0 {
		return nil
	}
	// Detaching a visit can fail. Retire the tab only after the visit ends.
	if v := m.rail.visit; v != nil {
		if err := m.rail.client.Table(v.id); err != nil {
			m.fail("could not detach from " + v.subject() + ".")
			return nil
		}
		v.returnTo, v.previous, v.previousReader, v.tab = nil, nil, nil, 0
	}
	m.hideReader()
	m.rail.tabs[n-1] = api.SessionRef{}
	m.selectRemainingTab()
	if m.rail.visit != nil {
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
	tab := number
	if tab == 0 {
		tab = m.currentTab()
	}
	if m.managed != nil && m.managed.ref.SessionEqual(ref) {
		if m.rail.client != nil {
			m.setTab(tab, ref.SessionRef())
		}
		return nil
	}
	if v := m.rail.visit; m.managed == nil && v != nil && ref.SessionEqual(v.ref) {
		if number != 0 && v.tab != tab {
			v.returnTo = nil
		}
		v.tab = tab
		if v.presented {
			m.setTab(tab, ref.SessionRef())
		}
		if m.rail.state.StageKeys {
			return nil
		}
		return m.returnStageKeys(v.id)
	}
	if managedSession(row.Session) {
		s := row.Session
		p := m.reader(ref, s.Name, s.CWD, s.Agent.Profile)
		return m.requestReader(readerOpen{reader: p, number: number, tab: tab})
	}
	m.prepareOpen(row, number)
	if m.rail.client == nil {
		return m.directTerminal(ref)
	}
	candidate := &visit{
		ref: ref, name: displaytext.SingleLine(row.Session.Name), host: displaytext.SingleLine(row.Label),
		tab: tab, previousReader: m.managed,
	}
	if number == 0 {
		candidate.returnTo = m.managed
	}
	if v := m.rail.visit; v != nil && m.managed == nil {
		if v.presented {
			candidate.previous, candidate.previousStageKeys = v, m.rail.state.StageKeys
		} else {
			candidate.previous, candidate.previousReader = v.previous, v.previousReader
			candidate.previousStageKeys = v.previousStageKeys
		}
	}
	m.hideReader()
	return m.startVisit(candidate, true)
}

func (m *model) prepareOpen(row *fleetclient.Row, number int) {
	if number != 0 {
		m.feedback, m.activationDisarmed = actionCaption{}, false
		m.selectLinkedRow(row)
	}
	m.endSearch()
	m.fold, m.reveal = fold{}, time.Time{}
	m.revealGeneration++
}

func (m *model) startVisit(candidate *visit, stageKeys bool) tea.Cmd {
	client := m.rail.client
	return m.moveKeys(func() movementResult {
		// Reserve the bar row for the first visit too. Its slot is recorded
		// only once the stage presents output.
		candidate.id, _ = client.Visit(candidate.ref.Encode(), 1, stageKeys)
		return movementResult{attempt: candidate}
	})
}

// tabbed is whether a tab exists, which the tab bar shows.
func (m *model) tabbed() bool { return m.rail.tabs != ([9]api.SessionRef{}) }

// stageTop is the first row the tab bar asks of a visit's session: 1 while a
// tab exists. StageSize grants it where the session keeps its least height.
func (m *model) stageTop() int {
	if m.tabbed() || m.rail.visit != nil {
		return 1
	}
	return 0
}

func (m *model) stage() (left, top, width, height int) {
	return compositor.StageSize(m.rail.state.Columns, m.rail.state.Rows, m.stageTop())
}

func (m *model) stageFits() bool {
	_, _, width, height := compositor.StageSize(m.rail.state.Columns, m.rail.state.Rows, 1)
	return terminal.ValidSize(width, height)
}

// onBar is whether cell x, y is on the tab bar over a visit's session.
func (m *model) onBar(x, y int) bool {
	left, top, width, _ := m.stage()
	return m.rail.visit != nil && y < top && x >= left && x < left+width
}

// placeStage moves a live visit's session to the row the tab bar asks once the
// first tab is made or the last one gone. Across the window's 6th row tmux
// places it alone, by the same rule.
func (m *model) placeStage() tea.Cmd {
	current, top := m.rail.visit, m.stageTop()
	if current == nil || m.rail.moving || m.rail.err != nil || m.rail.state.Top == top {
		return nil
	}
	if err := m.rail.client.Top(current.id, top); err != nil {
		m.rail.err = err
		return tea.Quit
	}
	return m.readRail(nil)
}

// The command result is not a layout or input verdict. An acknowledged or
// uncertain start is adopted only when the compositor reports its exact id.
func (m *model) readRail(attempt *visit) tea.Cmd {
	state, err := m.rail.client.State()
	if err != nil {
		m.rail.err = err
		return tea.Quit
	}
	returned := state.Returns != m.rail.state.Returns
	if old := m.rail.state; state.Columns != old.Columns || state.Rows != old.Rows ||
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
	m.rail.state = state
	m.width, m.height = state.Columns, state.Rows
	if state.Live {
		m.width = compositor.RailColumns
	}
	if attempt != nil && state.Visit == attempt.id {
		if match := m.rail.closing; match != nil && match.visit.id != attempt.id && match.closed {
			m.rail.closing = nil
		}
		m.rail.visit = attempt
	}
	current := m.rail.visit
	if current != nil && state.Visit != current.id {
		m.rail.err = errors.New("the compositor reported an unrequested visit")
		return tea.Quit
	}
	if current != nil && !current.presented && state.Presented && m.managed == nil {
		current.presented = true
		m.setTab(current.tab, current.ref.SessionRef())
		current.previous, current.previousReader = nil, nil
	}
	// A fold with a write in flight stays open for its result.
	if returned && current != nil && !m.busy && m.quotaDetails.pending == nil {
		m.closeFold()
		m.inform("")
		m.endSearch()
		m.selectVisit(current.ref)
		if attempt != nil && current.restoreNotice != "" {
			m.fail(current.restoreNotice)
		}
	}
	if current == nil || state.Live {
		if attempt != nil && state.Visit != attempt.id {
			text := "attach failed for " + attempt.subject() + "."
			if attempt.restoreNotice != "" {
				text = attempt.restoreNotice + " · " + text
			}
			m.fail(text)
			if m.managed == nil && (current == nil || !state.Live) {
				return m.restoreAfterFailure(attempt)
			}
			if current != nil {
				m.selectVisit(current.ref)
			}
		}
		return nil
	}
	m.rail.visit = nil
	subject := current.subject()
	switch state.End {
	case "rail":
	case "narrow":
		// A standing failure stays beside it: a visit under 110 covered the list.
		text := fmt.Sprintf("detached from %s; the window was under %d columns.", subject, compositor.SplitColumns)
		if m.noticeFailure && m.notice != "" {
			m.fail(m.notice + " · " + text)
		} else {
			m.inform(text)
		}
	case "exit":
		outcome, err := m.rail.client.Outcome(current.id)
		if err != nil && outcome.Kind == "" {
			outcome = compositor.StageOutcome{Kind: compositor.StageOther, Summary: "attachment ended; its outcome could not be read"}
		} else if err != nil {
			outcome.Diagnostics = append(outcome.Diagnostics, "visit outcome could not be retired")
		}
		m.finishVisit(current, outcome)
		if !current.presented && current.restoreNotice != "" {
			m.fail(current.restoreNotice + " · " + m.notice)
		}
	}
	if match := m.rail.closing; match != nil && match.visit == current && state.End != "exit" {
		m.rail.closing = nil
	}
	if attempt != nil && state.Visit != attempt.id {
		m.fail(m.notice + " attach failed for " + attempt.subject() + ".")
	}
	refresh := m.refresh(true)
	p := current.returnTo
	if m.managed != nil {
		return refresh
	}
	if attempt != nil && state.Visit != attempt.id {
		return tea.Batch(refresh, m.restoreAfterFailure(attempt))
	}
	if state.End == "exit" && !current.presented {
		return tea.Batch(refresh, m.restoreAfterFailure(current))
	}
	if p != nil {
		if m.noticeFailure {
			p.notice = m.notice
		}
		return tea.Batch(refresh, m.resumeReader(p))
	}
	return refresh
}

// A replacement respawns the pane, so returning to the preceding terminal
// means attaching again. A restore has no previous visit of its own.
func (m *model) restoreAfterFailure(failed *visit) tea.Cmd {
	if p := failed.previousReader; p != nil {
		p.notice = m.notice
		return m.resumeReader(p)
	}
	return m.restoreVisit(failed.previous, failed.previousStageKeys)
}

func (m *model) restoreVisit(old *visit, stageKeys bool) tea.Cmd {
	if old == nil {
		return nil
	}
	row := m.rowForReference(old.ref)
	if row == nil || !m.rowAttachable(*row) || m.rail.activeTab != old.tab ||
		m.rail.tabs[old.tab-1] != old.ref.SessionRef() {
		return nil
	}
	return m.startVisit(&visit{ref: row.Session.Ref.Reference, name: old.name, host: old.host,
		returnTo: old.returnTo, tab: old.tab, restoreNotice: m.notice}, stageKeys)
}

// optionKey is whether message is one of the table's option keys, which the
// browser takes from inside a session or a reader.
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
	if m.rail.visit != nil {
		ended = m.readRail(nil)
		// The compositor sends the browser the table's option keys and every
		// press and release on its pane, whoever has the keys. While the session
		// has them the browser takes those keys and the pointer on the sidebar
		// and the tab bar; other input was typed before a handoff or pointed
		// elsewhere on its pane.
		mouse, pointer := message.(tea.MouseMsg)
		if m.rail.moving || m.rail.err != nil || m.managed != nil || m.rail.visit != nil && m.rail.state.StageKeys &&
			!m.optionKey(message) && !(pointer && (m.onSide(mouse.Mouse().X) || m.onBar(mouse.Mouse().X, mouse.Mouse().Y))) {
			return ended
		}
	}
	switch message := message.(type) {
	case tea.KeyPressMsg:
		action = m.onKey(message)
	case tea.PasteMsg:
		action = m.editText(message.Content, false)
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
	current := m.rail.visit
	if current == nil || !current.ref.SessionEqual(ref) || !m.showFamily(ref) {
		m.answerSide(listingChanged)
		return nil
	}
	m.scrollToFirstChild()
	if !m.rail.state.StageKeys {
		return nil
	}
	client := m.rail.client
	return m.moveKeys(func() movementResult {
		return movementResult{err: client.Keys(current.id, false)}
	})
}
