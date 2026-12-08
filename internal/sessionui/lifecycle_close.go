package sessionui

import (
	"errors"
	"fmt"
	"slices"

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
	dialog *branchDialog
	result api.LifecycleCloseResult
	err    error
}

func (m *model) bindCloseSelection(d *branchDialog) error {
	pinned := d.terminal != nil && d.terminal.Live != nil || d.reader != nil && d.reader.live != nil
	if visit := m.rail.visit; visit != nil && visit.live != nil && visit.ref.SessionEqual(d.request.Ref) && m.rail.state.StageKeys {
		pinned = true
	}
	i := m.peerIndex(d.request.Ref.Machine)
	if i < 0 {
		if pinned {
			return errors.New("session changed · reopen")
		}
		return nil
	}
	peer := m.peers[i]
	row := m.rowForReference(d.request.Ref)
	if peer.Current == nil && peer.LifecycleAuthority == nil && (row == nil || len(row.Session.LiveTargets) == 0) && !pinned {
		return nil
	}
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

func (m *model) sendExactClose(d *branchDialog) tea.Cmd {
	work := d.lifecycle
	target, key, plan := work.target, work.key, work.plan
	command := api.CloseCommand{Kind: "leaf", Target: &target, Mode: "interrupt"}
	if _, ok := target.Binding.(api.ManagedBinding); ok {
		command.Mode = "managed"
	}
	if plan != nil {
		key.ID = api.NewUUID()
		work.key = key
		command = api.CloseCommand{Kind: "confirm", Plan: plan.ID, Digest: plan.Digest}
	}
	d.phase = closeSending
	if v := m.rail.visit; v != nil && v.live != nil && *v.live == target {
		m.rail.closing = &closingVisit{visit: v, proposal: d}
	}
	client, ctx := m.client, m.ctx
	return func() tea.Msg {
		r, err := client.LifecycleClose(ctx, target.Address, key, command)
		if err != nil {
			original := err
			r, err = client.ObserveLifecycleClose(ctx, target.Address, key)
			if err != nil {
				err = errors.Join(original, err)
			}
		}
		if err == nil && plan != nil && r.Attempt != nil && r.Phase != "closed" {
			r, err = client.RunLifecyclePlan(ctx, *r.Attempt, *plan)
		}
		return exactCloseMsg{d, r, err}
	}
}

func (m *model) presentCloseMember(d *branchDialog, t api.LiveTarget, name string) fleetclient.CloseTarget {
	ref := fleetclient.Reference{Machine: t.Address.Host}
	if native, ok := fleetclient.RawTerminalForLive(t); ok {
		ref = native.Reference
	} else if b, ok := t.Binding.(api.ManagedBinding); ok {
		ref.ConversationID = b.Conversation
	}
	reported := fleetclient.CloseTarget{Ref: ref, Name: name, Label: t.Address.Host}
	if reported.Name == "" {
		reported.Name = string(t.Address.Instance)
	}
	if i := m.peerIndex(t.Address.Host); i >= 0 {
		reported.Label = m.peers[i].Label
		for _, s := range m.peers[i].Sessions {
			if slices.Contains(s.LiveTargets, t) {
				row := m.peers[i].Row(s)
				reported.Managed = sessionBrowserRow(&row).key.actor
				reported.Ref = s.Ref.Reference
				if name == "" {
					reported.Name = s.Name
				}
				break
			}
		}
	}
	if t == d.lifecycle.target {
		reported.Ref, reported.Name, reported.Label, reported.Managed = d.request.Ref, d.name, d.label, d.actor
	}
	return reported
}

func (m *model) onExactClose(msg exactCloseMsg) tea.Cmd {
	d, r := msg.dialog, msg.result
	if d.phase != closeSending {
		return nil
	}
	if r.Phase == "needs_confirmation" && msg.err == nil {
		if r.Plan == nil || len(r.Plan.Members) < 2 || r.Plan.Members[0].Target != d.lifecycle.target || r.Plan.ID != d.lifecycle.key.ID {
			msg.err = errors.New("close plan changed · reopen")
		} else {
			d.lifecycle.plan = r.Plan
			d.plan = &fleetclient.ClosePlan{}
			for i := len(r.Plan.Members) - 1; i >= 0; i-- {
				member := r.Plan.Members[i]
				d.plan.Targets = append(d.plan.Targets, m.presentCloseMember(d, member.Target, member.Name))
			}
			m.settleClosingVisit(d, fleetclient.CloseReport{})
			if m.closing == d {
				m.closing = nil
			}
			if m.fold.branch == d {
				m.busy = false
			}
			if d.here(m) {
				d.phase = closeAskAll
			} else {
				d.phase = closeSettled
				if m.fold.branch == d {
					m.fold = fold{}
				}
			}
			return nil
		}
	}
	report := fleetclient.CloseReport{TerminalOnly: true} // v2 receipts already account for the exact requested interrupt
	add := func(t api.LiveTarget, name string, e *api.CloseEffect) {
		o := fleetclient.CloseOutcome{CloseTarget: m.presentCloseMember(d, t, name)}
		if e != nil {
			o.Terminal, o.Interrupt = e.Terminal, e.Interrupt
			if e.Phase == "closed" {
				o.Terminal = "closed"
				d.lifecycle.confirmed = append(d.lifecycle.confirmed, t)
			}
		}
		if o.Terminal == "" && (r.Phase == "refused" || e != nil && e.Phase == "refused") {
			o.Terminal = "not_sent"
		}
		if o.Terminal == "" {
			o.Terminal = "unknown"
		}
		report.Targets = append(report.Targets, o)
	}
	if d.lifecycle.plan == nil {
		add(d.lifecycle.target, d.name, r.Effect)
	} else {
		for _, member := range d.lifecycle.plan.Members {
			var effect *api.CloseEffect
			for _, receipt := range r.Members {
				if receipt.Participant.Instance == member.Target.Address.Instance && receipt.Participant.Incarnation == member.Incarnation {
					effect = receipt.Effect
					break
				}
			}
			add(member.Target, member.Name, effect)
		}
	}
	if msg.err != nil || r.Phase != "closed" {
		reason := r.Reason
		if r.Effect != nil && r.Effect.Reason != "" {
			reason = r.Effect.Reason
		}
		switch reason {
		case "writer_exit_unconfirmed":
			report.Failure = fleetclient.Failed("ManagedWriterExitUnconfirmed", "unknown").Error
		case "native_drain_unverified":
			report.Failure = fleetclient.Failed("ManagedCloseBlocked", "not_sent").Error
			report.Failure.Message = "provider retirement unverified"
		case "draining", "work_pending", "unsettled_input", "result_pending", "unacknowledged_result", "writer_unverified", "provider_refused":
			report.Failure = fleetclient.Failed("ManagedCloseBlocked", "not_sent").Error
		case "target_changed", "terminal_changed", "close_revoked_before_effect", "close_unarmed", "imported_close_guard_unavailable":
			report.Failure = fleetclient.Failed("TerminalTargetChanged", "not_sent").Error
		case "pending_family":
			report.Failure = fleetclient.Failed("BranchPending", "not_sent").Error
		default:
			report.Failure = fleetclient.Failed("unavailable", "unknown").Error
		}
	}
	if r.ParentCleanup == "pending" {
		report.CleanupFailure = fleetclient.Failed("unavailable", "unknown").Error
	}
	cmd := m.onBranchClosed(branchClosedMsg{d, report})
	if msg.err != nil || r.Phase == "unresolved" || r.Phase == "closing" {
		m.status.finish(d.operation, statusFailure{fmt.Sprintf("%d of %d sessions closed · check %s", len(d.lifecycle.confirmed), len(report.Targets), d.lifecycle.key.String())})
	}
	return cmd
}
