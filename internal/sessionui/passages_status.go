package sessionui

import (
	"cmp"
	"fmt"
)

// Embedded in asynchronous replies whose outcome belongs to a deliberate command.
func (s statusOperation) receiptOperation() statusOperation { return s }

func (p *passageView) leaveStatusQuestion() {
	if p.stashPicker != nil {
		p.stashPicker.confirmation = ""
	}
	if d := p.terminalDrawer; d != nil && d.mode == "listener-confirm" {
		d.mode = "listeners"
	}
	if l := p.lifecycle; l != nil {
		l.confirmDelete = false
	}
}

func (p *passageView) statusForeground() statusForeground {
	if l := p.lifecycle; l != nil && l.confirmDelete {
		return l.deleteQuestion()
	}
	if d := p.terminalDrawer; d != nil {
		switch d.mode {
		case "listener-confirm":
			s := d.servers[d.row]
			return statusQuestion{text: fmt.Sprintf("stop %s (pid %d)?", s.Command, s.PID), yes: "y", bodyFits: p.height >= readerRows}
		case "listener-wait":
			return statusWorking{"checking terminal listeners…"}
		}
	}
	if s := p.stashPicker; s != nil && s.confirmation != "" {
		if s.confirmation == "review" {
			return statusQuestion{text: "restore this stash here?", yes: "enter", bodyFits: p.height >= 10}
		}
		return statusQuestion{text: fmt.Sprintf("delete stash %d?", s.row+1), yes: "enter", bodyFits: p.height >= readerRows}
	}
	if p.diff != nil {
		return p.diff.statusForeground()
	}
	if p.reading != nil {
		switch seam := p.reading.seam.(type) {
		case scrollWaiting:
			return statusProgress{"loading " + seam.pending().dir.label() + " messages…"}
		case failedScroll:
			return statusProgress{seam.label()}
		}
	}
	if p.workBusy && p.workOperation == p.browser.status.operation && p.workNotice != "" {
		return statusWorking{p.workNotice}
	}
	if p.sending && p.deliveryOperation == p.browser.status.operation {
		return statusWorking{"sending…"}
	}
	if p.sendAfterEdit != nil {
		return statusWorking{"saving draft before send…"}
	}

	return nil
}

func (p *passageView) statusConditions() []statusCondition {
	if d := p.diff; d != nil {
		return d.statusConditions()
	}
	var out []statusCondition
	add := func(source, text string) {
		if text != "" {
			out = append(out, statusIssue{"reader", p.ref.Machine, source, p.ref.Encode(), text})
		}
	}
	if v := p.linkedFile; v != nil {
		add("linked file", v.problem)
	}
	if v := p.attachmentPreview; v != nil {
		add("attachment", v.problem)
	}
	if l := p.lifecycle; l != nil {
		add("lifecycle", l.problemText())
	}
	if p.detail != nil {
		add("detail", p.detailProblem())
	}
	if t := p.threadPicker; t != nil && t.history != nil {
		add("comment history", t.history.notice)
	}
	if h := p.inputHistory; h != nil && h.row >= 0 && h.row < len(h.list.Entries) {
		add("input history", h.list.Entries[h.row].Unavailable)
	}
	if p.answerForm != nil {
		add("answer", p.answerForm.problem)
	}
	if w := p.work; w != nil && p.threadPicker == nil && p.answer == nil {
		if c := w.confirm; c != nil {
			add("control form", c.form.problem)
		}
		if !p.workScope(w.target, w.epoch) {
			add("work", "live work unavailable")
		}
	}
	if d := p.terminalDrawer; d != nil && d.project != nil {
		add("project action", d.project.problem)
		add("project actions", d.project.view.Problem)
	}
	if k := p.modelPicker; p.commandsMenu == nil && p.modelOpen() && (k.statusFailed || k.stale) {
		add("model", k.status)
	} else if panel := p.bottomPanel(); panel != nil && panel.statusFailed {
		add("controls", panel.status)
	}
	if p.localUnavailable {
		add("draft storage", "local draft storage unavailable")
	}
	if p.reading != nil {
		if failed, ok := p.reading.seam.(failedScroll); ok {
			add("history", failed.label())
		}
	}
	add("recovery", p.recoveryNotice())
	if p.latestFailure != "" && p.latestFailure != "refreshing" {
		add("conversation", cmp.Or(p.sourceProblem, p.latestFailure))
	} else if p.latest.Activity == "offline" && p.latest.Target != nil {
		add("conversation", "conversation unavailable")
	}
	return out
}

func (s failedScroll) label() string {
	if s.reason == scrollUpgrade {
		return s.reason
	}
	return s.dir.label() + " messages unavailable · " + s.reason + " · scroll " + s.dir.retry() + " to retry"
}
