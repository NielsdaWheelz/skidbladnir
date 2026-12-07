package sessionui

import (
	"cmp"

	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
)

func (m *model) statusWidth() int {
	if m.managed != nil && m.managed.height >= 2 {
		return m.managed.width
	}
	if m.rail.visit != nil && m.rail.state.Rows >= 2 {
		return m.rail.state.Columns
	}
	if m.height < 2 {
		return 0
	}
	return m.width
}

func (m *model) statusForeground() statusForeground {
	if phase := m.actionStatus(); phase != nil {
		return phase
	}
	if tty := m.readerTTY; tty != nil && tty.loan != nil {
		return statusWorking{tty.loan.progress}
	}
	if phase := m.paneForeground(); phase != nil {
		return phase
	}
	if m.managed != nil {
		return m.managed.statusForeground()
	}
	if m.busy {
		switch m.pending.Operation {
		case "stop":
			return statusWorking{"sending interrupt…"}
		case "start":
			return statusWorking{"starting session…"}
		case "shell":
			return statusWorking{"opening terminal…"}
		default:
			return statusWorking{"saving…"}
		}
	}
	return m.sideForeground()
}

func (m *model) statusPresentation() statusPresentation {
	return presentStatus(m.statusForeground(), m.status.result, m.statusConditions(), m.statusWidth())
}

func (m *model) statusConditions() []statusCondition {
	conditions := m.closeIssues()
	for _, peer := range m.peers {
		host := cmp.Or(peer.Label, peer.Machine)
		subject := cmp.Or(peer.Machine, host)
		switch {
		case !peer.OK && peer.Error != nil:
			text := host + " unavailable"
			switch peer.Error.Code {
			case "Unauthenticated":
				text += " · check pairing"
			case "MachineIdentityMismatch":
				text += " · machine identity changed"
			}
			conditions = append(conditions, statusIssue{"inventory", peer.Machine, "inventory", subject, text})
		case peer.OK && peer.TerminalUnavailable:
			conditions = append(conditions, statusIssue{"terminal", peer.Machine, "inventory", subject, host + " terminal list unavailable"})
		case checking(peer) && len(peer.Sessions) == 0:
			conditions = append(conditions, statusInfo{"inventory", host + " · checking inventory…"})
		}
		if text, failed := fleetview.RecoveryNotice(peer); failed {
			conditions = append(conditions, statusIssue{"recovery", peer.Machine, "inventory", subject, text})
		} else if text != "" {
			conditions = append(conditions, statusInfo{"recovery", text})
		}
	}
	if v, stage := m.rail.visit, m.rail.state; v != nil && stage.Live && v.id == stage.Visit && stage.Notice != "" {
		conditions = append(conditions, statusIssue{"resize", v.ref.Machine, "terminal", v.ref.Encode(), stage.Notice})
	}

	if m.usageFailed {
		conditions = append(conditions, statusIssue{kind: "read", source: "usage", text: "usage unavailable"})
	} else if m.usageLane.flight != 0 && m.usage == nil {
		conditions = append(conditions, statusInfo{"usage", "checking usage…"})
	}
	if m.notificationFailed {
		conditions = append(conditions, statusIssue{kind: "read", source: "notifications", text: "notifications unavailable"})
	}
	if p := m.managed; p != nil {
		return orderedStatus(append(conditions, p.statusConditions()...), statusFocus{p.ref.Machine, p.ref.Encode()})
	}
	var focused statusFocus
	if row := m.selectedRow(); row != nil {
		focused = statusFocus{row.Machine, row.Session.Ref.Reference.Encode()}
	}
	return orderedStatus(append(conditions, m.browserStatus()...), focused)
}

func (m *model) browserStatus() []statusCondition {
	var conditions []statusCondition
	if condition := m.formCondition(); condition != nil {
		conditions = append(conditions, condition)
	}
	if r := m.selectedEntry(); r != nil && r.owner != nil && m.rowDisclosed(*r) {
		if page := m.workCatalog[r.key]; page != nil && page.err != nil {
			conditions = append(conditions, statusIssue{"read", r.owner.Machine, "child work", r.key.ref.Encode(), r.owner.Session.Name + " · child work unavailable"})
		}
	}
	if v := m.fold.usageHistory; v != nil {
		for _, machine := range v.selected {
			if v.picking == nil && (v.account.ID == "" || v.account.machine.Handle == machine.Handle) {
				if failure := v.sources[machine.Handle].err; failure != nil {
					conditions = append(conditions, statusIssue{"read", machine.Handle, "usage history", machine.Handle, machine.Label + " · usage history unavailable · " + reviewError(failure)})
				}
			}
		}
		if v.priceScreen == "results" {
			for _, machine := range v.save.draft.targets {
				if failure := v.save.failure(machine); failure != "" {
					conditions = append(conditions, statusIssue{"write", machine.Handle, "usage prices", machine.Handle, failure})
				}
			}
		}
	}
	if m.fold.kind == foldQuota {
		d := &m.quotaDetails
		if d.unavailable {
			conditions = append(conditions, statusIssue{kind: "read", source: "quota", text: "reset details unavailable"})
		}
	}
	if text := m.sideError(); text != "" {
		ref := m.side.visit.ref
		conditions = append(conditions, statusIssue{"read", ref.Machine, "checkout", ref.Encode(), text})
	}
	if m.view.kind != viewNeedsInput {
		for _, issue := range m.savedBrowser.problems {
			conditions = append(conditions, issue)
		}
	}
	if text := m.savedBrowser.pendingProblem; text != "" {
		conditions = append(conditions, statusIssue{kind: "read", source: "reminders", text: text})
	}
	return conditions
}

func (m *model) ownsStatusKeys() bool {
	return !m.terminalLent && !m.rail.state.StageKeys &&
		(m.managed == nil || m.managed.terminalDrawer == nil || m.managed.terminalDrawer.mode != "live")
}
