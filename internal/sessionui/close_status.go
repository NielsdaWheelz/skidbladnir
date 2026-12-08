package sessionui

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// Retain the attempt and its exact target after the originating reader closes.
type unresolvedClose struct {
	operation  api.OperationKey
	attempt    statusOperation
	raw        *fleetclient.RawTerminalTarget
	target     fleetclient.CloseTarget
	writerExit bool
	summary    string
}

func (m *model) closeIssues() []statusCondition {
	var issues []statusCondition
	for _, issue := range m.unresolvedCloses {
		t := issue.target
		kind, message := "close", "close unconfirmed for "+t.Name
		if issue.writerExit {
			kind, message = "writer-exit", "writer exit unconfirmed for "+t.Name
		}
		if issue.summary != "" {
			message = issue.summary + " · " + message
		}
		source := fmt.Sprintf("session/%s/%d/%s", t.Managed.Provider, t.Managed.PID, t.Managed.StartIdentity)
		if issue.operation.Valid() {
			message += " · check " + issue.operation.String()
			source = issue.operation.String()
		}
		if issue.raw != nil {
			source += "/" + issue.raw.Encode()
		}
		issues = append(issues, statusIssue{kind: kind, machine: t.Ref.Machine, source: source, subject: t.Ref.Encode(), text: message})
	}
	return issues
}

// The caller accepts only replies from current inventory reads. A close receipt
// fences each affected machine before scheduling its first subsequent read.
func (m *model) reconcileCloses(peer fleetclient.Peer) {
	if !peer.OK || peer.TerminalUnavailable {
		return
	}
	m.uncertainInterrupts = slices.DeleteFunc(m.uncertainInterrupts, func(issue statusIssue) bool {
		return issue.machine == peer.Machine && !slices.ContainsFunc(peer.Sessions, func(session fleetclient.Session) bool {
			return session.Ref.Reference.Encode() == issue.subject
		})
	})
	m.unresolvedCloses = slices.DeleteFunc(m.unresolvedCloses, func(issue unresolvedClose) bool {
		t := issue.target
		if t.Ref.Machine != peer.Machine || issue.writerExit || issue.operation.Valid() {
			return false
		}
		// A live target can still disappear after this inventory. A replacement
		// writer in the same tmux lifetime is likewise no proof of the terminal's
		// fate. Only absence of the lifetime settles a possibly late close.
		return !slices.ContainsFunc(peer.Sessions, func(s fleetclient.Session) bool { return s.Ref.SessionEqual(t.Ref) })
	})
}

// Losing the answering view retires its question. A submitted leaf still
// owns its receipt and any resulting uncertainty.
func (m *model) leaveClose() {
	d := m.fold.branch
	if d == nil {
		return
	}
	m.fold = fold{}
	if d.phase == closeAskOne || d.phase == closeAskAll {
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
	if q := &m.quotaDetails; q.confirmation != nil {
		q.confirmation = nil
		q.offset = 0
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
		case closeAskOne:
			return statusQuestion{text: "close " + d.name + " on " + d.label + "?", yes: "y", bodyFits: true}
		case closeAskAll:
			_, fit, _ := d.body(m.branchSpace(d))
			return statusQuestion{text: fmt.Sprintf("close all %d sessions?", len(d.plan.Targets)), yes: "enter", bodyFits: fit}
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
	if m.managed != nil {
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
			q := statusQuestion{text: "permanently remove " + p.confirmRemoval.Root + "?", yes: "enter", bodyFits: len(p.worktreeConfirmationLines(*p.confirmRemoval, max(1, chrome.rowWidth-rowNameStart))) <= m.fold.capacity(chrome.body)}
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
	if m.fold.kind == foldQuota {
		if q := m.quotaDetails.confirmation; q != nil {
			f := m.chrome()
			return statusQuestion{text: "use this reset for " + q.account + "?", yes: "y", bodyFits: m.fold.capacity(f.body) >= 2}
		}
		if q := m.quotaDetails.pending; q != nil {
			return statusWorking{"using reset for " + q.account + "…"}
		}
	}
	return nil
}
