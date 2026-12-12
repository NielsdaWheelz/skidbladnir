package sessionui

import (
	"errors"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type savedRemindersRead struct {
	revision uint64
	rows     []fleetclient.SavedConversationChange
	err      error
}

func (m *model) readSavedReminders() tea.Cmd {
	if m.client == nil {
		return nil
	}
	b := &m.savedBrowser
	b.pendingRevision++
	b.pendingRead = true
	revision, client, ctx := b.pendingRevision, m.client, m.ctx
	return func() tea.Msg {
		rows, err := client.SavedConversationChanges(ctx)
		return savedRemindersRead{revision, rows, err}
	}
}

type savedChangeMenu struct {
	change   fleetclient.SavedConversationChange
	checking bool
}

type savedConversationActionMsg struct {
	operation  statusOperation
	picker     *conversationPicker
	menu       *savedChangeMenu
	change     fleetclient.SavedConversationChange
	receipt    api.AgentConversationActionReceipt
	visibility *api.AppLifecycleReceipt
	err        error
	notSent    bool
}

func (m *model) changeSavedConversation(row api.AgentConversationRow, operation string, confirm bool) tea.Cmd {
	p := m.savedBrowser.detail
	if p == nil || p.target == nil || p.sendingChange || m.conversationScopeProblem() != "" {
		return nil
	}
	host, why := m.currentSavedHost(p.scope.machine)
	if why != "" {
		m.fail(why)
		return nil
	}
	return m.sendSavedConversation(p, host, row, operation, confirm)
}

func (m *model) sendSavedConversation(p *conversationPicker, host savedHost, row api.AgentConversationRow, operation string, confirm bool) tea.Cmd {
	if p.target == nil || p.sendingChange || host.refusal(m) != "" ||
		p.target.row.Conversation != row.Conversation || p.target.row.CWD != row.CWD ||
		confirm && p.target.row.ArchivedDeleteRoot != row.ArchivedDeleteRoot {
		return nil
	}
	input := api.AgentConversationAction{Profile: p.scope.profile, CWD: row.CWD, Conversation: row.Conversation, Operation: operation, Confirm: confirm}
	if confirm {
		input.ArchivedDeleteRoot = row.ArchivedDeleteRoot
	}
	for _, change := range m.savedBrowser.pending {
		if change.Machine == p.scope.machine && !change.CheckOnly && change.Request == input {
			return m.openSavedReminder(p, change, true)
		}
	}
	op := m.status.beginWork("updating saved conversation…")
	p.changeOperation, p.sendingChange = op, true
	client, ctx, machine, label := m.client, m.ctx, p.scope.machine, retainedLabel(row)
	return func() tea.Msg {
		change, err := client.RememberConversationChange(ctx, machine, input, label)
		if err != nil {
			return savedConversationActionMsg{operation: op, picker: p, notSent: true, err: err}
		}
		receipt, err := client.ChangeConversationAt(ctx, host.authority, host.route, change.ID, change.Request)
		return savedConversationActionMsg{operation: op, picker: p, change: change, receipt: receipt, err: err}
	}
}

func savedChangeOutcome(msg savedConversationActionMsg) (status string, terminal, failed bool) {
	if msg.err != nil {
		var f *fleetclient.Failure
		if errors.As(msg.err, &f) {
			switch f.Code {
			case "unavailable", "machine_unknown":
				return "change unconfirmed · machine unavailable", false, true
			case "ConversationActionNotFound", "LifecycleNotFound":
				return "no record on the original machine", false, true
			case "ConversationObservationUnsupported":
				return "host does not support checking changes", false, true
			}
		}
		return "change unconfirmed · no valid receipt", false, true
	}
	change := msg.change
	if v := msg.visibility; v != nil {
		if v.ID != change.ID || v.Thread != change.Request.Conversation.Thread {
			return "change unconfirmed · receipt mismatch", false, true
		}
		switch v.State {
		case "applied":
			return "change applied", true, false
		case "refused":
			return "change refused", true, true
		default:
			return "change pending", false, false
		}
	}
	r := msg.receipt
	if r.ActionID != change.ID {
		return "change unconfirmed · receipt mismatch", false, true
	}
	switch r.State {
	case "refused":
		return "change refused", true, true
	case "conflict":
		return "change conflict", true, true
	case "applied", "observed":
		target := change.Request.Conversation
		matches := r.Conversation != nil && *r.Conversation == target || r.NativeID == target.Thread && (r.Conversation == nil || r.Conversation.MatchesAccount(target.Provider, target.Account))
		if root := change.Request.ArchivedDeleteRoot; root != "" {
			matches = r.NativeID == root && r.Conversation != nil && *r.Conversation == target
		}
		if !matches {
			return "change unconfirmed · receipt mismatch", false, true
		}
		if r.State == "observed" {
			return "requested state observed", true, false
		}
		return "change applied", true, false
	}
	return "change unknown", false, true
}

func (m *model) settleSavedConversationAction(msg savedConversationActionMsg) tea.Cmd {
	p := msg.picker
	if p.changeOperation != msg.operation || msg.menu != nil && !msg.menu.checking || msg.menu == nil && !p.sendingChange {
		return nil
	}
	if msg.menu != nil {
		msg.menu.checking = false
	} else {
		p.sendingChange = false
	}
	if msg.notSent {
		m.status.finish(msg.operation, statusFailure{"could not save local reminder · change not sent"})
		if p == m.savedBrowser.detail {
			m.closeSavedDetail(p)
		}
		return m.readSavedReminders()
	}
	status, terminal, failed := savedChangeOutcome(msg)
	if failed {
		m.status.finish(msg.operation, statusFailure{savedChangeLabel(msg.change) + " · " + status})
	} else {
		m.status.finish(msg.operation, statusReceipt{savedChangeLabel(msg.change) + " · " + status})
	}
	q := msg.change.Request
	if terminal && (msg.receipt.State == "applied" || msg.receipt.State == "observed") {
		if q.Confirm {
			for _, question := range []*question{m.bar, m.parked} {
				if question != nil && question.create != nil {
					if s := question.create.retained; s != nil && s.scope.machine == msg.change.Machine && s.row.Conversation == q.Conversation {
						question.create.retained = nil
					}
				}
			}
			m.savedBrowser.selected = slices.DeleteFunc(m.savedBrowser.selected, func(s retainedSelection) bool {
				return s.scope.machine == msg.change.Machine && s.row.Conversation == q.Conversation
			})
		}
		if op, ok := strings.CutPrefix(q.Operation, "app."); ok && msg.menu == nil {
			m.triage.remember(triageAction{msg.change.Machine, q.Conversation.Thread, msg.change.ID, api.AppLifecycleChange{Operation: op, Selection: &api.SavedConversationScope{Profile: q.Profile, Account: q.Conversation.Account, CWD: q.CWD}}, nil, q.Conversation.Provider, savedHost{}})
		}
	}
	if p == m.savedBrowser.detail {
		m.closeSavedDetail(p)
	}
	return tea.Batch(m.readSavedReminders(), m.invalidateSavedCatalog())
}

func (m *model) openSavedReminder(p *conversationPicker, change fleetclient.SavedConversationChange, check bool) tea.Cmd {
	p.changes = &savedChangeMenu{change: change}
	if check {
		return m.checkSavedReminder(p)
	}
	return nil
}

func (m *model) checkSavedReminder(p *conversationPicker) tea.Cmd {
	v := p.changes
	if v == nil || v.checking {
		return nil
	}
	v.checking = true
	change, ctx, client := v.change, m.ctx, m.client
	op := m.status.begin()
	p.changeOperation = op
	return func() tea.Msg {
		msg := savedConversationActionMsg{operation: op, picker: p, menu: v, change: change}
		if strings.HasPrefix(change.Request.Operation, "visibility.") {
			r, err := client.ConversationLifecycle(ctx, change.Machine, change.Request.Conversation.Thread, change.ID, nil)
			msg.visibility, msg.err = &r, err
		} else {
			msg.receipt, msg.err = client.ObserveConversationChange(ctx, change.Machine, change.ID)
		}
		return msg
	}
}

func (m *model) askDismissSavedReminder(row browserRow) tea.Cmd {
	changeIndex := slices.IndexFunc(m.savedBrowser.pending, func(c fleetclient.SavedConversationChange) bool {
		return c.Machine == row.key.scope.machine && c.ID == row.key.id
	})
	if changeIndex < 0 {
		return nil
	}
	change := m.savedBrowser.pending[changeIndex]
	q := &question{verb: "dismiss"}
	q.check = func(m *model) barFacts {
		if !slices.Contains(m.savedBrowser.pending, change) {
			return barFacts{ended: statusFailure{"reminder is gone"}}
		}
		return barFacts{subject: change.Label, evidence: []string{"local reminder only · does not cancel the host action"}}
	}
	q.perform = func(m *model) tea.Cmd {
		if err := m.client.DismissConversationChange(m.ctx, change.Machine, change.ID); err != nil {
			m.fail("could not dismiss local reminder")
			return nil
		}
		return m.readSavedReminders()
	}
	m.ask(q)
	return nil
}

func savedChangeLabel(change fleetclient.SavedConversationChange) string {
	op := change.Request.Operation
	if _, name, ok := strings.Cut(op, "."); ok {
		op = name
	}
	if op == "delete_archived_tree" {
		op = "delete native archive"
	}
	return op + " · " + change.Label
}
