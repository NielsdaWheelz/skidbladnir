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

var errCloseAmbiguous = errors.New("select one exact session")

func (m *model) rowForClose(ref fleetclient.Reference, pane *fleetclient.RawTerminalTarget) *fleetclient.Row {
	if i := m.peerIndex(ref.Machine); i >= 0 {
		peer := &m.peers[i]
		for _, s := range peer.Sessions {
			if pane == nil && s.Ref.Reference == ref || pane != nil && s.BindRawTerminal(*pane).Live != nil {
				row := peer.Row(s)
				return &row
			}
		}
	}
	if pane == nil {
		return m.rowForReference(ref)
	}
	return nil
}

func (m *model) onlyClosePane(pane *fleetclient.RawTerminalTarget) bool {
	i := m.peerIndex(pane.Machine)
	if i < 0 {
		return false
	}
	for _, s := range m.peers[i].Sessions {
		if !s.Ref.SessionEqual(pane.Reference) {
			continue
		}
		for _, raw := range s.RawPanes {
			if raw.PaneID != pane.PaneID || raw.Generation != pane.Generation {
				return false
			}
		}
		for _, live := range s.LiveTargets {
			if target, native := fleetclient.RawTerminalForLive(live); native && !target.RefersTo(*pane) {
				return false
			}
		}
	}
	return true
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
		if origin, ok := d.origin.(navNative); ok && origin.visit.live != nil && *origin.visit.live != target {
			continue
		}
		match := false
		if b, ok := target.Binding.(api.ManagedBinding); ok {
			match = d.terminal == nil && d.request.Ref.ConversationID == b.Conversation
			if origin, ok := d.origin.(navManaged); match && ok && origin.drawer == nil {
				match = origin.reader.live != nil && *origin.reader.live == target && (origin.reader.latest.Epoch == "" || origin.reader.latest.Epoch == b.Epoch)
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
			return api.LiveTarget{}, "", errCloseAmbiguous
		}
		selected = &target
	}
	if selected == nil || authority.Enrollment != selected.Address.Enrollment || authority.Host != selected.Address.Host {
		return api.LiveTarget{}, "", errors.New("session changed · reopen")
	}
	return *selected, authority.StoreIncarnation, nil
}

func (m *model) bindCloseSelection(d *branchDialog) error {
	target, store, err := m.exactTarget(d, m.rowForClose(d.request.Ref, d.terminal))
	if err != nil {
		return err
	}
	d.lifecycle = &lifecycleCloseDialog{target: target, key: api.OperationKey{Incarnation: store, ID: api.NewUUID()}}
	return nil
}

func (m *model) closeReadPending(root api.SessionAddress) bool {
	i := m.peerIndex(root.Host)
	if i < 0 || i >= len(m.inventoryLanes) {
		return false
	}
	_, waiting := m.inventoryLanes[i].closeRefresh[root]
	return waiting
}

func (m *model) refreshCloseRead(d *branchDialog) tea.Cmd {
	if i := m.peerIndex(d.session.Host); i >= 0 && i < len(m.inventoryLanes) {
		lane := m.inventoryLanes[i]
		if lane.closeRefresh == nil {
			lane.closeRefresh = make(map[api.SessionAddress]uint64)
		}
		lane.closeRefresh[d.session] = lane.generation
		return m.refreshInventory(i, true)
	}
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
		return nil
	}
	reason, _ := msg.receipt.Refusal(w.target)
	if r.Phase == api.CloseNeedsConfirmation || len(d.predicted) == 0 && r.Attempt == nil && (r.Reason == "family_unverifiable" || reason == "family_unverifiable") {
		m.unresolvedCloses = slices.DeleteFunc(m.unresolvedCloses, func(prior unresolvedClose) bool { return prior.dialog == d })
		m.finishClose(d, statusFailure{d.name + " has sessions under it · " + m.closeFix(d.origin, d.request.Ref)}, nil)
		return m.refreshCloseRead(d)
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
			if change := closeScopeDelta(d.predicted, w.plan); change != "" {
				message += " · scope changed · " + change
			}
		}
		issue := unresolvedClose{dialog: d, summary: message}
		if w.plan != nil && len(w.plan.Members) > 1 {
			hosts := make(map[string]string, len(m.peers))
			for _, peer := range m.peers {
				hosts[peer.Machine] = peer.Label
			}
			issue.members = closeProgress(w.plan, msg.receipt, hosts)
		}
		m.unresolvedCloses = append(m.unresolvedCloses, issue)
	}
	var notice statusResult
	if msg.err == nil && msg.receipt.Closed() && len(d.predicted) != 0 {
		// Proved closure settles the scope receipt even if parent cleanup
		// remains open. The pending issue survives independently.
		if change := closeScopeDelta(d.predicted, w.plan); change != "" {
			notice = statusReceipt{"close scope changed for " + d.name + " · " + change}
		}
		d.predicted = nil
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
		fix := m.closeFix(d.origin, d.request.Ref)
		switch reason {
		case "plan_aborted", "family_changed":
			notice = statusFailure{"sessions under " + d.name + " changed · " + fix}
		case "target_changed":
			notice = statusFailure{d.name + " changed · " + fix}
		case "pending_family":
			notice = statusFailure{d.name + "'s family is still settling · try again in a moment"}
		case "runtime_unavailable":
			notice = statusFailure{d.label + " can't close sessions now · try again later"}
		case "family_unverifiable":
			notice = statusFailure{"could not verify sessions under " + d.name + " · " + fix}
		default:
			notice = statusFailure{"can't close " + d.name + " · " + strings.ReplaceAll(cmp.Or(reason, "refused"), "_", " ")}
		}
	}
	selectSuccessor := m.closing == d && !msg.observation && msg.receipt.Closed()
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
		for j := range peer.Sessions {
			row := &peer.Sessions[j]
			row.RawPanes = slices.DeleteFunc(row.RawPanes, func(p api.RawPane) bool {
				return slices.ContainsFunc(retired, func(t api.LiveTarget) bool {
					raw, native := fleetclient.RawTerminalForLive(t)
					return native && row.Ref.SessionEqual(raw.Reference) && p.PaneID == raw.PaneID && p.Generation == raw.Generation
				})
			})
		}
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
		if source, ok := d.origin.(navManaged); ok && source.drawer != nil && source.reader.terminalDrawer == source.drawer && source.drawer.stage == source.shell && slices.Contains(retired, w.target) {
			source.reader.closeHostTerminal()
		}
		if p := m.chat(); p != nil && p.live != nil && slices.Contains(w.confirmed, *p.live) {
			m.hideReader()
			if m.standalone {
				return tea.Quit
			}
		}
		m.rebuild()
		if selectSuccessor && (d.origin == nil || m.chat() == nil) {
			for _, next := range d.returnRows {
				if i := slices.IndexFunc(m.rows, func(row browserRow) bool {
					return row.key == next || next.kind == browserSession && next.slot.Valid() &&
						row.key.kind == next.kind && row.key.slot == next.slot && row.key.ref.Machine == next.ref.Machine
				}); i >= 0 {
					m.selectRow(i)
					m.activationDisarmed = true
					break
				}
			}
		}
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
	return nil
}

func closeScopeDelta(predicted []api.SessionAddress, plan *api.ClosePlan) string {
	if plan == nil {
		return ""
	}
	var omitted, added, absent int
	for _, item := range plan.Omitted {
		if item.Reason == api.UnverifiedFamily {
			omitted += item.Count
		}
	}
	if len(predicted) > 0 && !slices.ContainsFunc(plan.Members, func(member api.CloseMember) bool { return member.Membership == nil }) {
		for _, member := range plan.Members {
			if !slices.Contains(predicted, member.Membership.Session) {
				added++
			}
		}
		absent = len(predicted) - len(plan.Members) + added
	}
	var details []string
	if added != 0 {
		details = append(details, fmt.Sprintf("%d added", added))
	}
	if absent != 0 {
		details = append(details, fmt.Sprintf("%d left out", absent))
	}
	if omitted != 0 {
		details = append(details, fmt.Sprintf("%d unverified links skipped", omitted))
	}
	return strings.Join(details, " · ")
}

func (m *model) finishClose(d *branchDialog, notice statusResult, retired []api.LiveTarget) {
	d.phase = closeSettled
	if m.closing == d {
		m.closing, m.busy = nil, false
		if _, refused := notice.(statusFailure); refused && d.origin != nil {
			m.home = homePending{d.origin}
		}
	}
	// A closing receipt releases the view while its original status operation
	// waits for the observation that settles the effect.
	if !d.lifecycle.closing {
		if d.operation != 0 {
			if receipt, relevant := notice.(statusReceipt); relevant {
				if _, pending := m.status.slot.(statusPending); d.operation != m.status.operation || !pending {
					m.status.late = append(m.status.late, statusLateNotice{d.operation, receipt.text})
				}
			}
			m.status.finish(d.operation, notice)
		} else if notice != nil {
			// A relaunch restores the key and prediction, not its status slot.
			m.status.publish(notice)
		}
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
	selection := fleetclient.CloseSelection{Target: w.target, Key: w.key, Plan: w.plan, RecoverPlan: true}
	return func() tea.Msg {
		receipt, err := client.ObserveLifecycleClose(ctx, selection)
		return exactCloseMsg{dialog: d, receipt: receipt, err: err, observation: true}
	}
}
