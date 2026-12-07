package sessionui

import (
	"cmp"
	"fmt"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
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
			return statusQuestion{fmt.Sprintf("stop %s (pid %d)?", s.Command, s.PID), "y", p.height >= readerRows}
		case "listener-wait":
			return statusWorking{"checking terminal listeners…"}
		}
	}
	if s := p.stashPicker; s != nil && s.confirmation != "" {
		if s.confirmation == "review" {
			return statusQuestion{"restore this stash here?", "enter", p.height >= 10}
		}
		return statusQuestion{fmt.Sprintf("delete stash %d?", s.row+1), "enter", p.height >= readerRows}
	}
	if p.diff != nil {
		return p.diff.statusForeground()
	}
	if p.workBusy && p.workOperation == p.browser.status.operation && p.workNotice != "" {
		return statusWorking{p.workNotice}
	}
	if p.sending && p.deliveryOperation == p.browser.status.operation {
		return statusWorking{"sending…"}
	}
	return nil
}

func (p *passageView) statusConditions() []statusCondition {
	var out []statusCondition
	add := func(source, text string, failed bool) {
		if text == "" {
			return
		}
		if failed {
			out = append(out, statusIssue{"reader", p.ref.Machine, source, p.ref.Encode(), text})
		} else {
			out = append(out, statusInfo{source, text})
		}
	}
	if d := p.diff; d != nil {
		out = append(out, d.statusConditions()...)
		if p.local.WorkReceipt != nil {
			add("host editor", p.editorStatus(), false)
		}
		return out
	}
	if v := p.linkedFile; v != nil {
		add("linked file", v.problem, true)
	}
	if v := p.attachmentPreview; v != nil {
		add("attachment", v.problem, true)
	}
	if l := p.lifecycle; l != nil {
		add("lifecycle", l.problemText(), true)
	}
	if d := p.detail; d != nil {
		add("detail", p.detailProblem(), true)
	}
	if t := p.threadPicker; t != nil {
		if h := t.history; h != nil {
			add("comment history", h.notice, true)
			if h.loading {
				add("comment history", "reading…", false)
			}
		}
		if t.loading {
			add("threads", "reading…", false)
		}
	}
	if w := p.workspacePicker; w != nil && w.loading {
		add("workspace", "reading workspace…", false)
	}
	if h := p.inputHistory; h != nil {
		if h.saving {
			add("input history", "restoring draft…", false)
		}
		if h.row >= 0 && h.row < len(h.list.Entries) {
			add("input history", h.list.Entries[h.row].Unavailable, true)
		}
	}
	if p.answerForm != nil {
		add("answer", p.answerForm.problem, true)
	}
	if w := p.work; w != nil && p.threadPicker == nil && p.answer == nil {
		if c := w.confirm; c != nil {
			add("control form", c.form.problem, true)
		}
		if !p.workScope(w.target, w.epoch) {
			add("work", "live work unavailable", true)
		}
	}
	if d := p.terminalDrawer; d != nil && d.project != nil {
		add("project action", d.project.problem, true)
		add("project actions", d.project.view.Problem, true)
	}
	if panel := p.bottomPanel(); panel != nil {
		add("controls", panel.status, panel.statusFailed)
	}
	add("checkout", p.gitError, true)
	if p.localUnavailable {
		add("draft storage", "local draft storage unavailable", true)
	}
	add("recovery", p.recoveryNotice(), false)
	if p.appViewer != nil {
		add("app viewer", "app viewer open", false)
	}
	if chord := p.detachKey; chord != nil {
		hint := "d detach · x close session"
		if chord.drawer != nil && chord.drawer.mode != "live" {
			hint = "d detach · any other key cancels"
		}
		add("session keys", hint, false)
	}
	if p.latestFailure != "" {
		add("conversation", cmp.Or(p.sourceProblem, displaytext.SingleLine(p.latestFailure)), true)
	}
	return out
}
