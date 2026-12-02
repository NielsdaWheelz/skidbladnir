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
	// recent is the session a visit or a view last showed, earlier the one before.
	tabs            [9]api.SessionRef
	recent, earlier api.SessionRef
}

type visit struct {
	ref            fleetclient.Reference
	id, name, host string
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
	// A tab key closes the view on screen as ctrl-] pressed back to the table
	// would: back through the views it was opened from, cancelling all but the
	// first, which enter keeps to reuse.
	for p := m.managed; p != nil; p = p.previous {
		p.sendAfterEdit = nil
		if p.previous != nil {
			p.cancel()
		}
	}
	m.managed = nil
	if row.Session.Agent != nil && row.Session.Agent.Interface == api.InterfaceManaged {
		if m.managedViews == nil {
			m.managedViews = make(map[fleetclient.Reference]*passageView)
		}
		p := m.managedViews[ref]
		if p == nil {
			p = openPassageView(m.ctx, m.client, ref, row.Session.Name)
			m.managedViews[ref] = p
		}
		p.width, p.height = m.rail.state.Columns, m.rail.state.Rows
		p.leave = func() tea.Msg { return passageLeave{} }
		p.cwd, p.profile, p.parent = row.Session.CWD, row.Session.Agent.Profile, row.Session.Parent
		m.managed = p
		m.remember(ref.SessionRef())
		if current := m.rail.visit; current != nil && m.rail.state.Live {
			return tea.Batch(p.Init(), m.moveKeys(func() movementResult {
				return movementResult{err: m.rail.client.Table(current.id)}
			}))
		}
		return p.Init()
	}
	candidate := visit{
		ref: ref, name: displaytext.SingleLine(row.Session.Name), host: displaytext.SingleLine(row.Label),
	}
	client := m.rail.client
	return m.moveKeys(func() movementResult {
		// The returned id is the attempted start, even if tmux reported an error.
		candidate.id, _ = client.Visit(ref.Encode())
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
	if attempt != nil && state.Visit == attempt.id {
		if match := m.rail.closing; match != nil && match.visit.id != attempt.id && match.closed {
			m.rail.closing = nil
		}
		m.rail.visit = attempt
		m.remember(attempt.ref.SessionRef())
	}
	current := m.rail.visit
	if current != nil && state.Visit != current.id {
		m.rail.err = errors.New("the compositor reported an unrequested visit")
		return tea.Quit
	}
	// A fold with a write in flight stays open for its result.
	if returned && current != nil && !m.busy && !m.quotaDetails.pending {
		m.closeFold()
		m.inform("")
		m.endSearch()
		m.selectVisit(current.ref)
	}
	if current == nil || state.Live {
		if attempt != nil && state.Visit != attempt.id {
			m.fail("attach failed for " + attempt.subject() + ".")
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
	}
	if match := m.rail.closing; match != nil && match.visit == current && state.End != "exit" {
		m.rail.closing = nil
	}
	if attempt != nil && state.Visit != attempt.id {
		m.fail(m.notice + " attach failed for " + attempt.subject() + ".")
	}
	return m.refresh(true)
}

// remember makes ref the session shown last when a visit or a view brings it
// on screen. Showing the last one again changes neither.
func (m *model) remember(ref api.SessionRef) {
	if ref != m.rail.recent {
		m.rail.recent, m.rail.earlier = ref, m.rail.recent
	}
}

// optionKey is whether message is one of the table's option keys, which the
// browser takes from inside a session or a view.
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
		// The compositor sends the browser the table's option keys whoever has
		// the keys. Other input it hears while the session has them was typed
		// before a handoff or pressed over the list.
		if m.rail.err != nil || m.rail.visit != nil && m.rail.state.StageKeys && !m.optionKey(message) {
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

func (m *model) settleGround(answered bool) tea.Cmd {
	m.ground.settle(answered)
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
