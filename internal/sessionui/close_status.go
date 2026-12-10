package sessionui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// Retain the attempt and its exact target after the originating reader closes.
type unresolvedClose struct {
	dialog  *branchDialog
	summary string
	members []string
}

func (m *model) closeIssues() []statusCondition {
	var issues []statusCondition
	for _, issue := range m.unresolvedCloses {
		d := issue.dialog
		summary := issue.summary
		if d.lifecycle.checkFailed {
			summary = "check failed · " + summary
		}
		item := statusIssue{
			kind: "close", machine: d.lifecycle.target.Address.Host, source: d.lifecycle.key.String(),
			subject: d.request.Ref.Encode(), text: d.name + " · " + summary + " · f3 checks close",
		}
		if len(issue.members) > 1 {
			issues = append(issues, statusCatalog{issue: item, detail: strings.Join(issue.members, " / ")})
		} else {
			issues = append(issues, item)
		}
	}
	return issues
}

// Inventory absence does not settle an unresolved close.
func (m *model) reconcileCloses(peer fleetclient.Peer) {
	if peer.OK && !peer.TerminalUnavailable {
		m.uncertainInterrupts = slices.DeleteFunc(m.uncertainInterrupts, func(issue statusIssue) bool {
			return issue.machine == peer.Machine && !slices.ContainsFunc(peer.Sessions, func(session fleetclient.Session) bool {
				return session.Ref.Reference.Encode() == issue.subject
			})
		})
	}
}

// Losing the answering view retires its question. A submitted leaf still
// owns its receipt and any resulting uncertainty.
func (m *model) leaveClose() {
	d := m.fold.branch
	if d == nil {
		return
	}
	m.fold = fold{}
	if d.phase == closeLoading {
		if d.cancel != nil {
			d.cancel()
		}
		d.phase = closeSettled
		m.status.finish(d.operation, nil)
	}
	if m.closing == d {
		m.busy = false
	}
}

func (m *model) leaveStatusQuestion() {
	m.leaveClose()
	if m.fold.kind == foldConfirm {
		m.fold = fold{}
	}
	if _, asking := m.quotaDetails.review.(reviewAsking); asking {
		m.quotaDetails.review = reviewNone{}
	}
	if p := m.fold.conversations; p != nil {
		if p.lifecycle != nil {
			p.lifecycle.confirmDelete = false
		}
		p.confirmRemoval = nil
		if p.bulkConfirm {
			p.bulkConfirm = false
			p.choice = ""
		}
		if p.screen == "delete" && !p.sendingChange {
			p.confirmDelete = nil
			p.screen, p.choice = "actions", ""
		}
	}
}

func (m *model) actionStatus() statusForeground {
	if d := m.fold.branch; d != nil && d.here(m) {
		switch d.phase {
		case closeLoading:
			return statusWorking{"checking sessions under " + d.name + "…"}
		case closeSending:
			return statusWorking{"closing " + d.name + "…"}
		}
	}
	if d := m.closing; d != nil && d.operation == m.status.operation {
		return statusWorking{"closing " + d.name + "…"}
	}
	if open := m.rail.waitingReader; open != nil && m.navOpening == nil {
		return statusWorking{"opening " + open.reader.name + "… · esc cancel"}
	}
	if m.chat() != nil {
		return nil
	}
	if m.fold.kind == foldConfirm {
		return statusQuestion{text: "interrupt " + m.fold.name + " on " + m.fold.machine + "?", yes: "y", bodyFits: true}
	}
	if p := m.fold.conversations; p != nil {
		switch {
		case p.sendingChange:
			return statusWorking{"updating saved conversation…"}
		case p.lifecycle != nil && p.lifecycle.confirmDelete:
			return p.lifecycle.deleteQuestion()
		case p.confirmRemoval != nil:
			chrome := m.chrome()
			q := statusQuestion{text: "permanently remove " + p.confirmRemoval.Root + "?", yes: "enter", bodyFits: len(m.worktreeConfirmationLines(p, *p.confirmRemoval, max(1, chrome.rowWidth-rowNameStart))) <= m.fold.capacity(chrome.body)}
			if p.confirmRemoval.ConfirmHoldersOf != "" {
				q.text = "remove " + p.confirmRemoval.Root + " despite live sessions?"
			}
			return q
		case p.confirmDelete != nil && p.screen == "delete" && p.changes == nil:
			return statusQuestion{text: "permanently delete native history for " + cmp.Or(p.confirmDelete.Name, p.confirmDelete.Conversation.Thread) + "?", yes: "enter", bodyFits: true}
		case p.bulkConfirm:
			return statusQuestion{text: fmt.Sprintf("permanently delete %d selected app histories?", len(p.selected)), yes: "enter", bodyFits: true}
		}
	}
	if a, p := m.worktreeRemoval, m.fold.conversations; a != nil && a.running && p != nil && p.worktrees != nil && p.scope == a.scope {
		return statusWorking{"removing " + a.input.Root + "…"}
	}
	if m.fold.kind == foldUsage {
		switch q := m.quotaDetails.review.(type) {
		case reviewAsking:
			capacity, width := m.usageSize()
			content, start, top, end := m.usageView(capacity, width)
			_, shown := usageShownRange(start, len(content), capacity-1)
			return statusQuestion{text: "use this reset for " + q.account + "?", yes: "y", bodyFits: start <= top && shown >= end}
		case reviewSending:
			return statusWorking{"using reset for " + q.account + "…"}
		}
	}
	return nil
}
