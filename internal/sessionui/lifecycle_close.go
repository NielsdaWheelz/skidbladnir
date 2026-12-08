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
	target    api.LiveTarget
	key       api.OperationKey
	plan      *api.ClosePlan
	confirmed []api.LiveTarget
}

type exactCloseMsg struct {
	dialog      *branchDialog
	result      api.LifecycleCloseResult
	err         error
	observation bool
}

func (m *model) bindCloseSelection(d *branchDialog) error {
	i := m.peerIndex(d.request.Ref.Machine)
	if i < 0 {
		return errors.New("session changed · reopen")
	}
	peer := m.peers[i]
	row := m.rowForReference(d.request.Ref)
	if row == nil || peer.LifecycleAuthority == nil {
		return errors.New("session changed · reopen")
	}
	var selected *api.LiveTarget
	for _, target := range row.Session.LiveTargets {
		if d.terminal != nil && d.terminal.Live != nil && *d.terminal.Live != target {
			continue
		}
		if current := m.rail.visit; current != nil && current.live != nil && current.ref.SessionEqual(d.request.Ref) && m.rail.state.StageKeys && *current.live != target {
			continue
		}
		match := false
		if b, ok := target.Binding.(api.ManagedBinding); ok {
			match = d.terminal == nil && d.request.Ref.ConversationID == b.Conversation
			if match && d.reader != nil {
				match = d.reader.live != nil && *d.reader.live == target && (d.reader.latest.Epoch == "" || d.reader.latest.Epoch == b.Epoch)
			}
			if match && d.actor != (api.PeerForeground{}) {
				match = sessionBrowserRow(row).key.actor == d.actor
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
			return errors.New("select one exact session")
		}
		selected = &target
	}
	if selected == nil || peer.LifecycleAuthority.Enrollment != selected.Address.Enrollment || peer.LifecycleAuthority.Host != selected.Address.Host {
		return errors.New("session changed · reopen")
	}
	d.lifecycle = &lifecycleCloseDialog{target: *selected, key: api.OperationKey{Incarnation: peer.LifecycleAuthority.StoreIncarnation, ID: api.NewUUID()}}
	return nil
}

func (m *model) onExactClose(msg exactCloseMsg) tea.Cmd {
	d, r := msg.dialog, msg.result
	if d.phase != closeSending {
		return nil
	}
	w := d.lifecycle
	if r.Historical {
		m.unresolvedCloses = slices.DeleteFunc(m.unresolvedCloses, func(prior unresolvedClose) bool { return prior.dialog == d })
		m.finishClose(d, closeSettled, statusFailure{"historical close · current session unchanged"})
		return m.resumeCloseVisit(d)
	}
	if msg.err == nil {
		if r.Root != w.target.Address {
			msg.err = errors.New("close receipt belongs to another session")
		} else {
			w.confirmed = (CloseReviewResult{Plan: w.plan, Effect: w.key, Receipt: r}).ClosedTargets()
		}
	}
	if r.Phase == api.CloseClosed && (len(w.confirmed) == 0 || w.plan != nil && len(w.confirmed) != len(w.plan.Members)) {
		msg.err = errors.New("close receipt lacks exact exit proof")
	}
	failure, refused := errors.AsType[*fleetclient.Failure](msg.err)
	notSent := !msg.observation && refused && failure.Dispatch == "not_sent"
	review := CloseReviewResult{Plan: w.plan, Effect: w.key, Receipt: r}
	noEffect := msg.err == nil && review.CloseNotSent()
	outstanding := r.Phase == api.CloseClosing || r.Phase == api.CloseUnresolved && !noEffect || msg.err != nil && !notSent || r.ParentCleanup == "pending"
	m.unresolvedCloses = slices.DeleteFunc(m.unresolvedCloses, func(prior unresolvedClose) bool { return prior.dialog == d })
	if outstanding {
		message := "close unconfirmed"
		switch {
		case slices.ContainsFunc(r.Members, func(member api.MemberReceipt) bool {
			return member.Participant.Instance == w.target.Address.Instance && member.Effect != nil && member.Effect.Terminal == "outer_closed"
		}):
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
			issue.members = CloseReviewProgress(CloseReviewResult{Plan: w.plan, Effect: w.key, Receipt: r}, hosts)
		}
		m.unresolvedCloses = append(m.unresolvedCloses, issue)
	}
	var notice statusResult
	if !outstanding && msg.err == nil && r.Phase == api.CloseClosed {
		text := "closed 1 session"
		if len(w.confirmed) > 1 {
			text = fmt.Sprintf("closed %d sessions", len(w.confirmed))
		}
		notice = statusReceipt{text}
	}
	if !outstanding && (r.Phase == api.CloseRefused || notSent || noEffect) {
		reason := r.Reason
		if notSent {
			reason = failure.Error()
		}
		if r.Effect != nil {
			reason = cmp.Or(r.Effect.Reason, reason)
		}
		if noEffect {
			proof := review.memberReceipt(w.plan.Members[0])
			reason = cmp.Or(proof.Effect.Reason, reason, "close not sent")
		}
		if reason == "plan_aborted" || reason == "family_changed" {
			reason = "session tree changed · review it again"
		}
		notice = statusFailure{"could not close " + d.name + " · " + strings.ReplaceAll(cmp.Or(reason, "refused"), "_", " ")}
	}
	m.finishClose(d, closeSettled, notice)
	for i := range m.peers {
		peer := &m.peers[i]
		if !slices.ContainsFunc(w.confirmed, func(t api.LiveTarget) bool { return t.Address.Host == peer.Machine }) {
			continue
		}
		if i < len(m.inventoryLanes) {
			m.fenceInventory(i)
		}
		rows := peer.Sessions[:0]
		for _, row := range peer.Sessions {
			if len(row.LiveTargets) != 0 && slices.ContainsFunc(row.LiveTargets, func(t api.LiveTarget) bool { return slices.Contains(w.confirmed, t) }) {
				row.LiveTargets = slices.DeleteFunc(slices.Clone(row.LiveTargets), func(t api.LiveTarget) bool { return slices.Contains(w.confirmed, t) })
				if len(row.LiveTargets) == 0 {
					continue
				}
			}
			rows = append(rows, row)
		}
		peer.Sessions = rows
	}
	if len(w.confirmed) != 0 {
		if target := m.relaunch.selected; target != nil && slices.Contains(w.confirmed, *target) {
			m.relaunch.selected = nil
		}
		if source := d.drawer; source.reader != nil && source.reader.terminalDrawer == source.drawer && source.drawer.stage == source.shell && slices.Contains(w.confirmed, w.target) {
			source.reader.closeHostTerminal()
		}
		if p := m.managed; p != nil && p.live != nil && slices.Contains(w.confirmed, *p.live) {
			m.hideReader()
			if m.readerTTY != nil {
				return tea.Quit
			}
		}
		m.rebuild()
	}
	if v := m.rail.visit; v != nil && v.live != nil && slices.Contains(w.confirmed, *v.live) && !m.rail.moving {
		// The exact exit receipt is stronger than a delayed attachment exit.
		client := m.rail.client
		return m.moveKeys(func() movementResult { return movementResult{err: client.Table(v.id)} })
	}
	return m.resumeCloseVisit(d)
}

func (m *model) resumeCloseVisit(d *branchDialog) tea.Cmd {
	if v := d.native; v != nil && m.rail.visit == v && !m.rail.state.StageKeys && !m.rail.moving && !slices.Contains(d.lifecycle.confirmed, d.lifecycle.target) {
		d.native = nil
		return m.returnStageKeys(v.id)
	}
	return nil
}

func isManagedClose(target api.LiveTarget) bool {
	_, ok := target.Binding.(api.ManagedBinding)
	return ok
}

func (m *model) finishClose(d *branchDialog, phase closePhase, notice statusResult) {
	d.phase = phase
	if m.closing == d {
		m.closing = nil
		if m.fold.branch == d {
			m.busy = false
		}
	}
	if phase == closeSettled && m.fold.branch == d {
		m.fold = fold{}
	}
	m.status.finish(d.operation, notice)
	m.settleClosingVisit(d)
}

func (m *model) checkClose(d *branchDialog) tea.Cmd {
	if d.phase == closeSending {
		return nil
	}
	d.phase = closeSending
	w := d.lifecycle
	ctx, client, dest, key := m.ctx, m.client, w.target.Address, w.key
	return func() tea.Msg {
		r, err := client.ObserveLifecycleClose(ctx, dest, key)
		return exactCloseMsg{dialog: d, result: r, err: err, observation: true}
	}
}
