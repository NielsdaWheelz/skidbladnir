package sessionui

import (
	"cmp"

	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
)

func (m *model) statusWidth() int {
	if m.managed != nil {
		return m.managed.width
	}
	if m.rail.visit != nil {
		return max(m.width, m.rail.state.Columns)
	}
	return m.width
}

func (m *model) statusForeground() statusForeground {
	action := m.actionStatus()
	if q, asking := action.(statusQuestion); asking {
		return q
	}
	if notice := m.rail.state.Notice; notice != "" {
		return statusResize{notice}
	}
	if action != nil {
		return action
	}
	if tty := m.readerTTY; tty != nil && tty.loan != nil {
		return statusWorking{tty.loan.progress}
	}
	if phase := m.paneForeground(); phase != nil {
		return phase
	}
	if p := m.managed; p != nil {
		if phase := p.statusForeground(); phase != nil {
			return phase
		}
	}
	if m.fold.kind == foldDraft {
		if v := m.form.defaults; v != nil && v.editor == nil {
			return statusWorking{"reading new-thread settings…"}
		}
		if p := m.form.send; p != nil && p.waiting && p.notice == "starting…" {
			return statusWorking{p.notice}
		}
	}
	if m.busy {
		if m.pending.Operation == "start" && m.fold.kind == foldDraft {
			return statusWorking{"starting…"}
		}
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
	width, height := m.inspectionSize()
	return m.statusFrame(m.statusWidth(), width, height)
}

func (m *model) statusFrame(width, bodyWidth, bodyHeight int) statusPresentation {
	return m.status.frame(m.statusAtFooter(), m.statusConditions(), width, bodyWidth, bodyHeight)
}

func (m *model) statusConditions() []statusCondition {
	conditions := m.closeIssues()
	if t := m.relaunch.selected; t != nil && !m.browserNavigated {
		conditions = append(conditions, statusFirstLoad{text: "waiting to reconnect to the previous session…"})
	}
	if upgrade := m.relaunch; upgrade.available() {
		conditions = append(conditions, statusIssue{kind: "browser", source: "release",
			text: "browser " + upgrade.current.Running + " · installed " + upgrade.installed.version + " · f4 relaunch · f5 stay"})
	}
	for _, issue := range m.uncertainInterrupts {
		conditions = append(conditions, issue)
	}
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
		}
		if text, failed := fleetview.RecoveryNotice(peer); failed {
			conditions = append(conditions, statusIssue{"recovery", peer.Machine, "inventory", subject, text})
		}
	}
	if m.usageFailed {
		conditions = append(conditions, statusIssue{kind: "read", source: "usage", text: "usage unavailable"})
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
	left, _, _, _ := m.stage()
	if m.rail.visit == nil || left > 0 || !m.rail.state.Live {
		if len(m.rows) == 0 && m.inventoryUnobserved() {
			conditions = append(conditions, statusFirstLoad{"loading sessions…"})
		}
		if m.view.kind != viewNeedsInput {
			conditions = append(conditions, m.catalogStatus()...)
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

func (m *model) statusPainted() bool {
	return m.navOutput == nil || m.navOutput.statusFrame.Load() == m.status.version
}

func (m *model) statusAtFooter() statusForeground {
	foreground := m.statusForeground()
	q, ok := foreground.(statusQuestion)
	if !ok {
		return foreground
	}
	footer := m.footer()
	q.bodyFits = q.bodyFits && footer.status >= 0 && footer.hints > footer.status
	if m.managed == nil && m.rail.visit != nil && m.rail.state.Live && m.rail.state.Stage.Left == 0 {
		q.bodyFits = q.bodyFits && (m.fold.kind == foldConfirm || m.fold.branch != nil && m.fold.branch.phase == closeAskOne)
	}
	return q
}

func (m *model) statusCanConfirm() bool {
	q, ok := m.statusAtFooter().(statusQuestion)
	return ok && m.ownsStatusKeys() && !m.blurred && !m.rail.moving &&
		(m.managed == nil || !m.managed.blurred) && q.fits(m.statusWidth()) &&
		(m.navOutput == nil || q == m.status.question && m.statusPainted())
}

type statusSurface struct {
	reader *passageView
	view   selectedView
	fold   foldKind
}

func (m *model) statusSurface() statusSurface {
	return statusSurface{m.managed, m.view, m.fold.kind}
}
