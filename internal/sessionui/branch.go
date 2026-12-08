package sessionui

import (
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
)

type closePhase uint8

const (
	closeLoading closePhase = iota
	closeSending
	closeSettled
)

// A dialog retains the exact origin while its tty is lent to close review.
type branchDialog struct {
	lifecycle   *lifecycleCloseDialog
	phase       closePhase
	operation   statusOperation
	source      browserRowKey
	request     fleetclient.Request
	name, label string
	actor       api.PeerForeground
	terminal    *fleetclient.RawTerminalTarget
	drawer      navManaged
	native      *visit
	input       *terminalclient.ReviewInput
	released    bool
	resumeLoan  func() tea.Cmd
	cancel      context.CancelFunc
	onCancel    func() tea.Cmd
	reader      *passageView
}

func (m *model) openClose() tea.Cmd {
	row := m.selectedEntry()
	var terminal *fleetclient.RawTerminalTarget
	if row.key.id != "" && row.key.ref.Generation == "" {
		terminal = &fleetclient.RawTerminalTarget{Reference: row.key.ref, Generation: row.key.id}
	}
	d := m.openCloseTarget(row.key.ref, row.owner.Session.Name, row.owner.Label, row.key.actor, terminal, nil)
	if d == nil {
		return nil
	}
	d.source = row.key
	return m.previewClose(d)
}

func (m *model) openCloseTarget(ref fleetclient.Reference, name, label string, actor api.PeerForeground, terminal *fleetclient.RawTerminalTarget, reader *passageView) *branchDialog {
	if m.closing != nil {
		m.fail("a close is still pending")
		return nil
	}
	if m.busy || m.fold.branch != nil {
		return nil
	}
	d := &branchDialog{operation: m.status.begin(), request: fleetclient.Request{Operation: "close", Ref: ref}, name: name, label: label, actor: actor, terminal: terminal, reader: reader}
	if err := m.bindCloseSelection(d); err != nil {
		m.fail(err.Error())
		return nil
	}
	m.fold = fold{kind: foldBranch, branch: d}
	return d
}

func (d *branchDialog) here(m *model) bool {
	if m.fold.branch != d || m.blurred || d.reader != nil && d.reader != m.managed {
		return false
	}
	if d.drawer.reader != nil {
		return !m.rail.state.StageKeys && m.samePaneReader(d.drawer)
	}
	if !m.ownsStatusKeys() {
		return false
	}
	if d.source == (browserRowKey{}) {
		return true
	}
	row := m.selectedEntry()
	return row != nil && row.key == d.source
}

type closeReviewAccepted struct {
	dialog   *branchDialog
	plan     *api.ClosePlan
	key      api.OperationKey
	origin   navBinding
	reply    chan<- bool
	canceled <-chan struct{}
}

func (m *model) acceptCloseReview(review closeReviewAccepted) {
	d := review.dialog
	current := m.closeInput == d && d.phase == closeLoading && d.here(m)
	switch origin := review.origin.(type) {
	case navNative:
		current = current && m.currentPaneBinding() == origin
	case navManaged:
		current = current && m.samePaneReader(origin)
	}
	// The sender and the tty owner must both accept this handoff. Once they
	// rendezvous, later view loss cannot revoke the admitted effect.
	select {
	case review.reply <- current:
		if !current {
			return
		}
	case <-review.canceled:
		return
	}
	d.lifecycle.plan, d.lifecycle.key, d.phase = review.plan, review.key, closeSending
	d.operation = m.status.beginEffect()
	m.closing = d
	if v := d.native; v != nil && m.rail.visit == v {
		m.rail.closing = &closingVisit{visit: v, proposal: d}
	}
}

type closeReviewFinished struct {
	dialog *branchDialog
	result CloseReviewResult
}

func (m *model) previewClose(d *branchDialog) tea.Cmd {
	if d == nil || !d.here(m) || m.closeInput != nil {
		return nil
	}
	tty := m.inputTTY
	if tty == nil {
		return m.cancelBranch()
	}
	if err := tty.Close(); err != nil {
		m.fail(err.Error())
		return m.cancelBranch()
	}
	if d.input == nil {
		d.input = tty.reviewInput
		d.input.LeaveWork()
	}
	ctx, cancel := context.WithCancel(m.ctx)
	d.cancel, m.closeInput = cancel, d
	hosts := make(map[string]string, len(m.peers))
	for _, peer := range m.peers {
		hosts[peer.Machine] = peer.Label
	}
	client, target, key, name, input, released := m.client, d.lifecycle.target, d.lifecycle.key, d.name, d.input, d.released
	var origin navBinding
	if d.reader != nil || d.native != nil {
		origin = m.currentPaneBinding()
	}
	done := make(chan closeReviewFinished, 1)
	m.navOutput.lendingFocus.Store(true)
	tty.done.Go(func() {
		defer cancel()
		var err error
		if !released {
			err = tty.program.ReleaseTerminal()
		}
		m.navOutput.lendingFocus.Store(false)
		result := CloseReviewResult{Err: err}
		if err == nil {
			result = reviewTerminalClose(ctx, client, target, key, name, hosts, tty.input, tty.output, input, func(plan *api.ClosePlan, effect api.OperationKey) bool {
				decision := make(chan bool)
				tty.program.Send(closeReviewAccepted{dialog: d, plan: plan, key: effect, origin: origin, reply: decision, canceled: ctx.Done()})
				select {
				case admitted := <-decision:
					return admitted
				case <-ctx.Done():
					return false
				}
			})
		}
		done <- closeReviewFinished{dialog: d, result: result}
	})
	return func() tea.Msg { return <-done }
}

func (m *model) finishCloseReview(msg closeReviewFinished) tea.Cmd {
	d, result := msg.dialog, msg.result
	if m.closeInput != d {
		return nil
	}
	m.closeInput, d.cancel = nil, nil
	if d.resumeLoan != nil && m.fold.branch == d && !result.Effect.Valid() {
		m.leaveClose()
		if result.Err != nil && !errors.Is(result.Err, context.Canceled) {
			m.fail(result.Err.Error())
		}
		if resume := d.resumeLoan(); resume != nil {
			return resume
		}
	}

	m.inputTTY.reviewInput = d.input
	if err := errors.Join(m.inputTTY.restore(), result.RestoreErr); err != nil {
		if result.Effect.Valid() {
			state := "close receipt available"
			if ProvedCloseReview(result) {
				state = "close proved"
			}
			fmt.Fprintf(m.inputTTY.output, "\r\n%s · check %s\r\n", state, result.Effect)
		}
		m.inputTTY.err, m.rail.err = err, err
		return tea.Quit
	}
	if !result.Effect.Valid() {
		if m.fold.branch != d {
			return nil
		}
		cmd := m.cancelBranch()
		if result.Err != nil && !errors.Is(result.Err, context.Canceled) {
			m.fail(result.Err.Error())
		}
		return cmd
	}
	return m.onExactClose(exactCloseMsg{dialog: d, result: result.Receipt, err: result.Err})
}

func (m *model) cancelBranch() tea.Cmd {
	d := m.fold.branch
	m.leaveClose()
	if d.onCancel != nil {
		return d.onCancel()
	}
	return nil
}
