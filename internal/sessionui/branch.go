package sessionui

import (
	"context"
	"errors"
	"fmt"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type closePhase uint8

const (
	closeSettled closePhase = iota
	closeSending
)

// A close keeps its exact root, predicted scope, and operation key through the
// effect and observations. Its question never lends out the browser's tty.
type branchDialog struct {
	lifecycle   *lifecycleCloseDialog
	phase       closePhase
	operation   statusOperation
	request     fleetclient.Request
	name, label string
	terminal    *fleetclient.RawTerminalTarget
	origin      navBinding
	session     api.SessionAddress
	predicted   []api.SessionAddress
	returnRows  []browserRowKey
}

func (m *model) openClose() tea.Cmd {
	entry := m.selectedEntry()
	if entry == nil || entry.owner == nil {
		return nil
	}
	var pane *fleetclient.RawTerminalTarget
	if entry.key.kind == browserRaw {
		pane = &fleetclient.RawTerminalTarget{Reference: entry.key.ref, Generation: entry.key.id}
	}
	m.askClose(m.rowForClose(entry.owner.Session.Ref.Reference, pane), pane, nil)
	return nil
}

func (m *model) closeFix(origin navBinding, ref fleetclient.Reference) string {
	if origin != nil {
		return "press ctrl+] x again"
	}
	if row := m.selectedRow(); row != nil && row.Session.Ref.SessionEqual(ref) {
		return "press x again"
	}
	return "move to it and press x"
}

func (m *model) askClose(row *fleetclient.Row, pane *fleetclient.RawTerminalTarget, origin navBinding) bool {
	switch {
	case m.closing != nil:
		return false
	case m.busy || m.quotaDetails.pending != nil:
		m.fail("a change is in flight · wait for it")
		return false
	case m.bar != nil:
		return false
	case row == nil:
		m.fail("session changed · " + m.closeFix(origin, fleetclient.Reference{}))
		return false
	case !row.Available:
		m.fail(m.barSubject(*row) + " is unavailable · wait for its host to answer")
		return false
	}
	ref := row.Session.Ref.Reference
	name := m.barSubject(*row)
	if pane != nil {
		name = "pane " + pane.PaneID + " in " + name
	}
	d := &branchDialog{request: fleetclient.Request{Ref: ref}, name: name, label: row.Label, terminal: pane, origin: origin}
	if err := m.bindCloseSelection(d); err != nil {
		if errors.Is(err, errCloseAmbiguous) {
			m.fail("can't tell which " + name + " to close · open it and press ctrl+] x")
		} else {
			m.fail(name + " changed · " + m.closeFix(origin, ref))
		}
		return false
	}
	root := api.SessionAddress{Host: d.lifecycle.target.Address.Host, Enrollment: d.lifecycle.target.Address.Enrollment}
	if row.Session.Slot != nil {
		root.SessionID = row.Session.Slot.SessionID
	}
	d.session = root
	if m.closeReadPending(root) {
		m.fail("checking " + row.Label + " · try again in a moment")
		return false
	}
	_, managed := d.lifecycle.target.Binding.(api.ManagedBinding)
	var frozen []closeMember
	if pane == nil {
		frozen, _ = m.closeFamily(root)
		if managed && len(frozen) == 1 && frozen[0].family == nil {
			m.fail(name + "'s family isn't reported · close needs it")
			return false
		}
	}
	q := &question{verb: "close", origin: origin, destructive: true}
	if !managed && len(frozen) > 1 {
		q.slot = &slot{kind: pickSlot, stepped: true, selected: barOption{key: "only"}}
	}
	group := func() bool { return len(frozen) > 1 && (managed || q.slot.selected.key == "family") }
	q.check = func(m *model) barFacts {
		f := barFacts{subject: name}
		current := m.rowForClose(ref, pane)
		i := m.peerIndex(ref.Machine)
		if i >= 0 && !m.peers[i].OK || current != nil && !current.Available {
			f.why = row.Label + " is unavailable · wait for it to answer"
		} else if current == nil {
			f.ended = statusReceipt{name + " is gone"}
			return f
		} else if target, store, err := m.exactTarget(d, current); err != nil || target != d.lifecycle.target || store != d.lifecycle.key.Incarnation || current.Session.Name != row.Session.Name {
			f.ended = statusFailure{name + " changed · " + m.closeFix(origin, ref)}
			return f
		}
		members, rows := m.closeFamily(root)
		if pane == nil {
			var ok bool
			members, ok = m.currentCloseFamily(frozen, members, rows)
			if !ok {
				f.ended = statusFailure{"sessions under " + name + " changed · " + m.closeFix(origin, ref)}
				return f
			}
			if managed && len(members) == 1 && members[0].family == nil {
				f.ended = statusFailure{name + "'s family isn't reported · close needs it"}
				return f
			}
		}
		uncertain := slices.ContainsFunc(members[1:], func(member closeMember) bool { return !member.confirmed })
		family := fmt.Sprintf("%s and %d under it", name, len(members)-1)
		if uncertain {
			family = fmt.Sprintf("%s and about %d under it", name, len(members)-1)
		}
		if q.slot != nil {
			f.subject = ""
			f.options = []barOption{{key: "only", label: name + " only"}, {key: "family", label: family}}
		} else if group() {
			f.subject = family
		}
		if !group() {
			members = members[:1]
		}
		f.evidence, f.warning = closeEvidence(members, pane)
		f.warning = f.warning || group()
		f.lips = m.closeLips(members, pane)
		return f
	}
	q.perform = func(m *model) tea.Cmd {
		w := d.lifecycle
		anchor := m.cursor
		if origin != nil {
			anchor = m.browserKeyIndex(sessionBrowserRow(row).key)
			if pane != nil {
				if drawn := m.browserKeyIndex(rawTabKey(*pane)); drawn >= 0 {
					anchor = drawn
				}
			}
		}
		if anchor >= 0 && anchor < len(m.rows) {
			for _, row := range m.rows[anchor+1:] {
				if row.key.kind == browserSession || row.key.kind == browserRaw {
					d.returnRows = append(d.returnRows, row.key)
				}
			}
			for _, row := range slices.Backward(m.rows[:anchor]) {
				if row.key.kind == browserSession || row.key.kind == browserRaw {
					d.returnRows = append(d.returnRows, row.key)
				}
			}
		}
		selection := fleetclient.CloseSelection{Target: w.target, Key: w.key, Group: group()}
		mode := "terminal"
		if managed {
			mode = "managed"
		}
		if selection.Group {
			for _, member := range frozen {
				d.predicted = append(d.predicted, member.address)
			}
		}
		subject := m.barFrame.facts.subject
		if q.slot != nil {
			subject = m.barFrame.facts.options[q.slot.index(m.barFrame.facts.options)].label
		}
		d.phase, d.operation = closeSending, m.status.beginWork("closing "+subject+"…")
		m.closing, m.busy = d, true
		if v := m.nativeVisit(); v != nil && v.live != nil && *v.live == w.target {
			m.rail.closing = &closingVisit{visit: v, proposal: d}
		}
		ctx, client := context.WithoutCancel(m.ctx), m.client
		return func() tea.Msg {
			bounded, cancel := context.WithTimeout(ctx, fleetclient.Timeout)
			defer cancel()
			receipt, err := client.LifecycleClose(bounded, selection, mode, api.CloseSelectedLogin)
			return exactCloseMsg{dialog: d, receipt: receipt, err: err}
		}
	}
	m.ask(q)
	return true
}
