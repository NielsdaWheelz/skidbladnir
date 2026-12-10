package sessionui

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// Captured with the selected row. A newer incarnation must never receive a
// retry under a freshly minted key.
type lifecycleCloseDialog struct {
	target      api.LiveTarget
	key         api.OperationKey
	plan        *api.ClosePlan
	confirmed   []api.LiveTarget
	checkFailed bool
	closing     bool // last checked receipt says this attempt is still running
}

type exactCloseMsg struct {
	dialog      *branchDialog
	receipt     fleetclient.CloseReceipt
	err         error
	observation bool
}

func (m *model) exactTarget(d *branchDialog, row *fleetclient.Row) (api.LiveTarget, api.StoreIncarnation, error) {
	i := m.peerIndex(d.request.Ref.Machine)
	if row == nil || i < 0 || m.peers[i].LifecycleAuthority == nil {
		return api.LiveTarget{}, "", errors.New("session changed · reopen")
	}
	authority := m.peers[i].LifecycleAuthority
	var selected *api.LiveTarget
	for _, target := range row.Session.LiveTargets {
		if d.terminal != nil && d.terminal.Live != nil && *d.terminal.Live != target {
			continue
		}
		if current := m.nativeVisit(); current != nil && current.live != nil && current.ref.SessionEqual(d.request.Ref) && m.rail.state.StageKeys && *current.live != target {
			continue
		}
		match := false
		if b, ok := target.Binding.(api.ManagedBinding); ok {
			match = d.terminal == nil && d.request.Ref.ConversationID == b.Conversation
			if match && d.reader != nil {
				match = d.reader.live != nil && *d.reader.live == target && (d.reader.latest.Epoch == "" || d.reader.latest.Epoch == b.Epoch)
			}
		} else if native, ok := fleetclient.RawTerminalForLive(target); ok {
			if d.terminal != nil {
				match = native.RefersTo(*d.terminal)
			} else {
				match = native.Reference.SessionEqual(d.request.Ref) && native.PaneID == d.request.Ref.PaneID && native.Root == d.request.Ref.Root && (d.request.Ref.Generation == "" || native.Generation == d.request.Ref.Generation)
			}
		}
		if !match {
			continue
		}
		if selected != nil {
			return api.LiveTarget{}, "", errors.New("select one exact session")
		}
		selected = &target
	}
	if selected == nil || authority.Enrollment != selected.Address.Enrollment || authority.Host != selected.Address.Host {
		return api.LiveTarget{}, "", errors.New("session changed · reopen")
	}
	return *selected, authority.StoreIncarnation, nil
}

func (m *model) bindCloseSelection(d *branchDialog) error {
	target, store, err := m.exactTarget(d, m.rowForReference(d.request.Ref))
	if err != nil {
		return err
	}
	d.lifecycle = &lifecycleCloseDialog{target: target, key: api.OperationKey{Incarnation: store, ID: api.NewUUID()}}
	return nil
}

func (m *model) onExactClose(msg exactCloseMsg) tea.Cmd {
	d, r := msg.dialog, msg.receipt.Result()
	if d.phase != closeSending {
		return nil
	}
	w := d.lifecycle
	if msg.observation {
		w.checkFailed = msg.err != nil
		if w.checkFailed {
			// F3 is a read of an outstanding issue. A failed read supplies
			// no new disposition for its members or their terminal visits.
			w.closing = w.closing && fleetclient.RetryCloseObservation(msg.err)
			d.phase = closeSettled
			return nil
		}
	}
	w.closing = msg.receipt.Closing()
	if r.Historical {
		m.unresolvedCloses = slices.DeleteFunc(m.unresolvedCloses, func(prior unresolvedClose) bool { return prior.dialog == d })
		m.finishClose(d, statusFailure{"historical close · current session unchanged"}, nil)
		return m.resumeCloseVisit(d)
	}
	if r.Attempt != nil && r.Plan != nil {
		w.plan = r.Plan
	}
	for _, target := range msg.receipt.Ended() {
		if !slices.Contains(w.confirmed, target) {
			w.confirmed = append(w.confirmed, target)
		}
	}
	terminalOnly := msg.receipt.TerminalOnly()
	retired := append(terminalOnly, w.confirmed...)
	failure, refused := errors.AsType[*fleetclient.Failure](msg.err)
	notSent := !msg.observation && refused && failure.Dispatch == "not_sent"
	noEffect := msg.err == nil && msg.receipt.NotSent()
	outstanding := r.Phase == api.CloseClosing || r.Phase == api.CloseUnresolved && !noEffect || msg.err != nil && !notSent || r.ParentCleanup == "pending"
	m.unresolvedCloses = slices.DeleteFunc(m.unresolvedCloses, func(prior unresolvedClose) bool { return prior.dialog == d })
	if outstanding {
		message := "close unconfirmed"
		switch {
		case slices.Contains(terminalOnly, w.target):
			message = "terminal closed · conversation exit unconfirmed"
		case r.Phase == api.CloseClosing:
			message = "close in progress"
		case r.Phase == api.CloseClosed && msg.err == nil:
			message = "closed · parent link cleanup pending"
		}
		if w.plan != nil {
			message = fmt.Sprintf("%d of %d sessions closed · %s", len(w.confirmed), len(w.plan.Members), message)
		}
		issue := unresolvedClose{dialog: d, summary: message}
		if w.plan != nil && len(w.plan.Members) > 1 {
			hosts := make(map[string]string, len(m.peers))
			for _, peer := range m.peers {
				hosts[peer.Machine] = peer.Label
			}
			issue.members = CloseReviewProgress(CloseReviewResult{Plan: w.plan, Receipt: msg.receipt}, hosts)
		}
		m.unresolvedCloses = append(m.unresolvedCloses, issue)
	}
	var notice statusResult
	if !outstanding && msg.err == nil && msg.receipt.Closed() {
		text := "closed 1 session"
		if len(w.confirmed) > 1 {
			text = fmt.Sprintf("closed %d sessions", len(w.confirmed))
		}
		if omitted := w.plan.OmittedCount(); omitted != 0 {
			text += fmt.Sprintf(" · %d unresolved family links left alone", omitted)
		}
		notice = statusReceipt{text}
	}
	if !outstanding && (notSent || noEffect) {
		reason := r.Reason
		if notSent {
			reason = failure.Error()
		}
		if r.Effect != nil {
			reason = cmp.Or(r.Effect.Reason, reason)
		}
		if memberReason, ok := msg.receipt.Refusal(w.target); ok {
			reason = cmp.Or(memberReason, reason, "close not sent")
		}
		if reason == "plan_aborted" || reason == "family_changed" {
			reason = "session tree changed · review it again"
		}
		notice = statusFailure{"could not close " + d.name + " · " + strings.ReplaceAll(cmp.Or(reason, "refused"), "_", " ")}
	}
	m.finishClose(d, notice, retired)
	for i := range m.peers {
		peer := &m.peers[i]
		if !slices.ContainsFunc(retired, func(t api.LiveTarget) bool { return t.Address.Host == peer.Machine }) {
			continue
		}
		if i < len(m.inventoryLanes) {
			m.fenceInventory(i)
		}
		peer.Sessions = slices.DeleteFunc(peer.Sessions, func(row fleetclient.Session) bool {
			return slices.ContainsFunc(row.LiveTargets, func(t api.LiveTarget) bool { return slices.Contains(retired, t) })
		})
	}
	if len(retired) != 0 {
		for _, t := range retired {
			if raw, ok := fleetclient.RawTerminalForLive(t); ok {
				for i, tab := range m.rail.tabs {
					if tab == rawTabKey(raw) {
						m.writeTab(i+1, browserRowKey{})
					}
				}
			}
		}
		if target := m.relaunch.selected; target != nil && slices.Contains(retired, *target) {
			m.relaunch.selected = nil
		}
		if source := d.drawer; source.reader != nil && source.reader.terminalDrawer == source.drawer && source.drawer.stage == source.shell && slices.Contains(retired, w.target) {
			source.reader.closeHostTerminal()
		}
		if p := m.chat(); p != nil && p.live != nil && slices.Contains(w.confirmed, *p.live) {
			m.hideReader()
			if m.standalone {
				return tea.Quit
			}
		}
		m.rebuild()
	}
	if v := m.nativeVisit(); v != nil && v.live != nil && slices.Contains(terminalOnly, *v.live) {
		// Keep a returning attachment or its delayed disconnect associated
		// with the receipt, even when the original tab was already gone.
		m.rail.closing = &closingVisit{visit: v, proposal: d, closed: true}
		if err := m.rail.client.Table(v.id); err != nil {
			m.fail("terminal closed · could not return to browser")
		}
		if m.rail.moving {
			return nil // the in-flight local handoff owns the next compositor read
		}
		return m.readRail(nil)
	}
	if v := m.nativeVisit(); v != nil && v.live != nil && slices.Contains(w.confirmed, *v.live) && !m.rail.moving {
		client := m.rail.client
		return m.moveKeys(func() movementResult { return movementResult{err: client.Table(v.id)} })
	}
	return m.resumeCloseVisit(d)
}

func (m *model) resumeCloseVisit(d *branchDialog) tea.Cmd {
	if v := d.native; v != nil && m.nativeVisit() == v && !m.rail.state.StageKeys && !m.rail.moving && !slices.Contains(d.lifecycle.confirmed, d.lifecycle.target) {
		d.native = nil
		return m.returnStageKeys(v.id)
	}
	return nil
}

func (m *model) finishClose(d *branchDialog, notice statusResult, retired []api.LiveTarget) {
	d.phase = closeSettled
	if m.closing == d {
		m.closing = nil
		if m.fold.branch == d {
			m.busy = false
		}
	}
	if m.fold.branch == d {
		m.fold = fold{}
	}
	// A closing receipt releases the view while its original status operation
	// waits for the observation that settles the effect.
	if !d.lifecycle.closing {
		m.status.finish(d.operation, notice)
	}
	m.settleClosingVisit(d, retired)
}

func (m *model) checkClose(d *branchDialog) tea.Cmd {
	if d.phase == closeSending {
		return nil
	}
	d.phase = closeSending
	w := d.lifecycle
	ctx, client := m.ctx, m.client
	selection := fleetclient.CloseSelection{Target: w.target, Key: w.key, Plan: w.plan}
	return func() tea.Msg {
		receipt, err := client.ObserveLifecycleClose(ctx, selection)
		return exactCloseMsg{dialog: d, receipt: receipt, err: err, observation: true}
	}
}
