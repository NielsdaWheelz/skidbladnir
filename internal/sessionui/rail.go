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
	client        *compositor.Client
	state         compositor.State
	visit         *visit
	rawSelections map[api.SessionRef]fleetclient.RawTerminalTarget
	closing       *closingVisit
	moving        bool
	mutations     sync.WaitGroup
	err           error
}

type visit struct {
	ref            fleetclient.Reference
	generation     string
	id, name, host string
	returnTo       *passageView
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

func (m *model) enter(ref fleetclient.Reference) tea.Cmd {
	row := m.rowForReference(ref)
	if row == nil || row.Session.Ref.Reference != ref {
		m.fail("session no longer listed at that pane; nothing was sent.")
		return nil
	}
	m.endSearch()
	m.fold, m.reveal = fold{}, time.Time{}
	m.revealGeneration++
	if row.Session.Open.Kind == "unsupported" {
		m.fail("unsupported session")
		return nil
	}
	if row.Session.Open.Kind == "external" {
		m.fail("external terminal · open on " + row.Label)
		return nil
	}
	if row.Session.Open.Kind == "direct" {
		return m.openTerminalTarget(row, fleetclient.RawTerminalTarget{Reference: ref, Direct: true})
	}
	if row.Session.Open.Kind == "terminal" {
		for _, pane := range row.Session.RawPanes {
			if pane.PaneID == row.Session.Open.PaneID && pane.Generation == row.Session.Open.Generation {
				return m.openRawPane(row, pane)
			}
		}
		m.fail("terminal changed · refresh sessions")
		return nil
	}
	if selected, ok := m.rail.rawSelections[ref.SessionRef()]; ok {
		for _, pane := range row.Session.RawPanes {
			if row.Session.RawTerminal(pane) == selected {
				return m.openRawPane(row, pane)
			}
		}
		return m.chooseRawPane(row)
	}
	if managedSession(row.Session) {
		if m.rail.visit != nil {
			m.rail.visit.returnTo = nil
		}
		return m.openManaged(row)
	}

	return m.chooseRawPane(row)
}

func (m *model) chooseRawPane(row *fleetclient.Row) tea.Cmd {
	if len(row.Session.RawPanes) == 0 {
		m.fail("no skid-owned shell pane is available. use ssh or mosh for unmanaged shells.")
		return nil
	}
	chooser := fold{kind: foldRawPane, request: fleetclient.Request{Ref: row.Session.Ref.Reference}, rawPanes: row.Session.RawPanes}
	if refusal := m.foldRoom(chooser); refusal != "" {
		m.fail(refusal)
		return nil
	}
	m.fold = chooser
	return nil
}

func (m *model) openRawPane(row *fleetclient.Row, pane api.RawPane) tea.Cmd {
	return m.openTerminalTarget(row, row.Session.RawTerminal(pane))
}

func (m *model) openTerminalTarget(row *fleetclient.Row, target fleetclient.RawTerminalTarget) tea.Cmd {
	if current := m.rail.visit; current != nil {
		if current.ref == target.Reference && current.generation == target.Generation {
			return m.returnStageKeys(current.id)
		}
		current.returnTo = nil // An onward visit supersedes the reader that opened this stage.
	}
	if m.rail.rawSelections == nil {
		m.rail.rawSelections = make(map[api.SessionRef]fleetclient.RawTerminalTarget)
	}
	if !target.Direct {
		m.rail.rawSelections[target.SessionRef()] = target
	}
	if m.rail.client == nil {
		return m.directTerminal(target)
	}
	candidate := visit{
		ref: target.Reference, generation: target.Generation, name: displaytext.SingleLine(row.Session.Name), host: displaytext.SingleLine(row.Label),
	}
	if m.managed != nil {
		candidate.returnTo = m.managed
		m.managed.cancelDictation()
		m.managed.retireCheckout()
		m.managed.sendAfterEdit = nil
		m.managed = nil
	}
	client := m.rail.client
	return m.moveKeys(func() movementResult {
		// The returned id is the attempted start, even if tmux reported an error.
		candidate.id, _ = client.Visit(target.Encode())
		return movementResult{attempt: &candidate}
	})
}

func (m *model) stageFits() bool {
	s := m.rail.state
	return terminal.ValidSize(compositor.StageSize(s.Columns, s.Rows))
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
		m.touch.hovered = pointerTarget{}
	}
	m.rail.state = state
	m.width, m.height = state.Columns, state.Rows
	if state.Live {
		m.width = compositor.RailColumns
	}
	var resized tea.Cmd
	if p := m.managed; p != nil && (p.width != state.Columns || p.height != state.Rows) {
		_, resized = p.Update(tea.WindowSizeMsg{Width: state.Columns, Height: state.Rows})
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
	// A fold with a write in flight stays open for its result.
	if returned && current != nil && !m.busy && m.quotaDetails.pending == nil {
		m.closeFold()
		m.inform("")
		m.endSearch()
		m.selectVisit(current.ref)
	}
	if current == nil || state.Live {
		if attempt != nil && state.Visit != attempt.id {
			m.fail("attach failed for " + attempt.subject() + ".")
			if p := attempt.returnTo; p != nil {
				p.notice = m.notice
				return m.resumeReader(p)
			}
		}
		return resized
	}
	m.rail.visit = nil
	subject := current.subject()
	switch state.End {
	case "rail":
	case "narrow":
		m.inform(fmt.Sprintf("detached from %s; the window was under %d columns.", subject, compositor.SplitColumns))
	case "exit":
		outcome, err := m.rail.client.Outcome(current.id)
		if err != nil && outcome.Kind == "" {
			outcome = compositor.StageOutcome{Kind: compositor.StageOther, Summary: "attachment ended; its outcome could not be read"}
		} else if err != nil {
			outcome.Diagnostics = append(outcome.Diagnostics, "visit outcome could not be retired")
		}
		m.finishVisit(current, outcome)
	}
	if match := m.rail.closing; match != nil && match.visit == current && state.End != "exit" {
		m.rail.closing = nil
	}
	if attempt != nil && state.Visit != attempt.id {
		m.fail(m.notice + " attach failed for " + attempt.subject() + ".")
	}
	refresh := tea.Batch(resized, m.refresh(true))
	p := current.returnTo
	if attempt != nil && state.Visit != attempt.id && attempt.returnTo != nil {
		p = attempt.returnTo
	}
	if p != nil {
		if m.noticeFailure {
			p.notice = m.notice
		}
		return tea.Batch(refresh, m.resumeReader(p))
	}
	return refresh
}

func (m *model) browserInput(message tea.Msg, painted pointerHit) tea.Cmd {
	if m.rail.moving {
		return nil
	}
	var ended, action tea.Cmd
	if m.rail.visit != nil {
		ended = m.readRail(nil)
		if m.rail.err != nil || m.managed != nil || m.rail.visit != nil && m.rail.state.StageKeys {
			return ended
		}
	}
	switch message := message.(type) {
	case tea.KeyPressMsg:
		if p := m.form.send; p != nil && p.plainPaste {
			p.plainPaste = false
			if p.notice == "next paste stays inline" {
				p.notice = ""
			}
		}
		action = m.onKey(message)
	case tea.PasteMsg:
		action = m.editText(message.Content, insertPaste)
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

func (m *model) paintGround() tea.Cmd {
	gold, quiet, dim := "brightyellow", "", m.ground.raise != nil
	if dim {
		hex := func(c color.Color) string {
			rgb := color.NRGBAModel.Convert(c).(color.NRGBA)
			return fmt.Sprintf("#%02x%02x%02x", rgb.R, rgb.G, rgb.B)
		}
		gold = hex(m.ground.pigments[goldRole])
		quiet = hex(m.ground.pigments[quietRole])
	}
	if err := m.rail.client.Paint(gold, quiet, dim); err != nil {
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
