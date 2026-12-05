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
	problem  string
}

type savedChangeResult struct {
	change   fleetclient.SavedConversationChange
	status   string
	terminal bool
}

type savedConversationActionMsg struct {
	picker     *conversationPicker
	menu       *savedChangeMenu
	change     fleetclient.SavedConversationChange
	receipt    api.AgentConversationActionReceipt
	visibility *api.AppLifecycleReceipt
	err        error
}

func (m *model) changeSavedConversation(row api.AgentConversationRow, operation string, confirm bool) tea.Cmd {
	p := m.fold.conversations
	if p == nil || p.target == nil || p.sendingChange || m.conversationScopeProblem() != "" {
		return nil
	}
	selected := p.target.row
	if selected.Conversation != row.Conversation || selected.CWD != row.CWD {
		return nil
	}
	if operation == "thread.delete_archived" && (!confirm || p.screen != "delete" || !selected.Archived || !selected.DeleteArchived) {
		return nil
	}
	input := api.AgentConversationAction{Profile: p.scope.profile, CWD: row.CWD, Conversation: row.Conversation, Operation: operation, Confirm: confirm}
	for _, change := range m.savedBrowser.pending {
		if change.Machine == p.scope.machine && !change.CheckOnly && change.Request == input {
			return m.openSavedReminder(p, change, true)
		}
	}
	change, err := m.client.RememberConversationChange(m.ctx, p.scope.machine, input, retainedLabel(row))
	if err != nil {
		m.fail("could not save local reminder · change not sent")
		return nil
	}
	p.sendingChange, p.changeResult = true, nil
	client, ctx := m.client, m.ctx
	return tea.Batch(m.readSavedReminders(), func() tea.Msg {
		receipt, err := client.ChangeConversation(ctx, change.Machine, change.ID, change.Request)
		return savedConversationActionMsg{picker: p, change: change, receipt: receipt, err: err}
	})
}

func savedChangeOutcome(msg savedConversationActionMsg) (status string, terminal bool) {
	if msg.err != nil {
		var f *fleetclient.Failure
		if errors.As(msg.err, &f) {
			switch f.Code {
			case "unavailable", "machine_unknown":
				return "change unconfirmed · machine unavailable", false
			case "ConversationActionNotFound", "LifecycleNotFound":
				return "no record on the original machine", false
			case "ConversationObservationUnsupported":
				return "host does not support checking changes", false
			}
		}
		return "change unconfirmed · no valid receipt", false
	}
	change := msg.change
	if v := msg.visibility; v != nil {
		if v.ID != change.ID || v.Thread != change.Request.Conversation.Thread {
			return "change unconfirmed · receipt mismatch", false
		}
		switch v.State {
		case "applied":
			return "change applied", true
		case "refused":
			return "change refused", true
		default:
			return "change pending", false
		}
	}
	r := msg.receipt
	if r.ActionID != change.ID {
		return "change unconfirmed · receipt mismatch", false
	}
	switch r.State {
	case "refused":
		return "change refused", true
	case "conflict":
		return "change conflict", true
	case "applied", "observed":
		target := change.Request.Conversation
		if r.Conversation != nil && *r.Conversation == target || r.NativeID == target.Thread && (r.Conversation == nil || r.Conversation.MatchesAccount(target.Provider, target.Account)) {
			if r.State == "observed" {
				return "requested state observed", true
			}
			return "change applied", true
		}
		return "change unconfirmed · receipt mismatch", false
	}
	return "change unknown", false
}

func (m *model) settleSavedConversationAction(msg savedConversationActionMsg) tea.Cmd {
	p := msg.picker
	if msg.menu != nil {
		msg.menu.checking = false
	} else {
		p.sendingChange = false
	}
	status, terminal := savedChangeOutcome(msg)
	q := msg.change.Request
	if terminal && (msg.receipt.State == "applied" || msg.receipt.State == "observed") {
		if q.Confirm {
			if s := m.form.retained; s != nil && s.scope.machine == msg.change.Machine && s.row.Conversation == q.Conversation {
				m.form.retained = nil
			}
			m.savedBrowser.selected = slices.DeleteFunc(m.savedBrowser.selected, func(s retainedSelection) bool {
				return s.scope.machine == msg.change.Machine && s.row.Conversation == q.Conversation
			})
		}
		if op, ok := strings.CutPrefix(q.Operation, "app."); ok && msg.menu == nil {
			m.triage.remember(triageAction{msg.change.Machine, q.Conversation.Thread, msg.change.ID, api.AppLifecycleChange{Operation: op, Selection: &api.SavedConversationScope{Profile: q.Profile, Account: q.Conversation.Account, CWD: q.CWD}}, nil, q.Conversation.Provider})
		}
	}
	if p == m.fold.conversations && (msg.menu == nil || msg.menu == p.changes) {
		p.changes = &savedChangeMenu{change: msg.change}
		p.changeResult = &savedChangeResult{msg.change, status, terminal}
	}
	return tea.Batch(m.readSavedReminders(), m.invalidateSavedCatalog())
}

func (m *model) openSavedReminder(p *conversationPicker, change fleetclient.SavedConversationChange, check bool) tea.Cmd {
	p.changes = &savedChangeMenu{change: change}
	p.changeResult = nil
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
	v.checking, v.problem, p.changeResult = true, "", nil
	change, ctx, client := v.change, m.ctx, m.client
	return func() tea.Msg {
		msg := savedConversationActionMsg{picker: p, menu: v, change: change}
		if strings.HasPrefix(change.Request.Operation, "visibility.") {
			r, err := client.ConversationLifecycle(ctx, change.Machine, change.Request.Conversation.Thread, change.ID, nil)
			msg.visibility, msg.err = &r, err
		} else {
			msg.receipt, msg.err = client.ObserveConversationChange(ctx, change.Machine, change.ID)
		}
		return msg
	}
}

func (m *model) savedChangeKeys(p *conversationPicker) []key {
	v := p.changes
	dismiss := func(m *model) tea.Cmd {
		if err := m.client.DismissConversationChange(m.ctx, v.change.Machine, v.change.ID); err != nil {
			v.problem = "could not dismiss local reminder"
			return nil
		}
		m.closeSavedDetail(p)
		return m.readSavedReminders()
	}
	back := key{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd {
		if r := p.changeResult; r != nil && r.terminal {
			return dismiss(m)
		}
		return m.closeSavedDetail(p)
	}}
	if v.checking {
		return []key{back}
	}
	if r := p.changeResult; r != nil && r.terminal {
		return []key{back, {keys: []string{"enter"}, show: "enter", label: "done", rank: 1, act: dismiss}}
	}
	return []key{back, {keys: []string{"enter"}, show: "enter", label: "check again", rank: 1, act: func(m *model) tea.Cmd { return m.checkSavedReminder(p) }},
		{keys: []string{"x"}, show: "x", label: "dismiss locally", rank: 2, act: dismiss}}
}

func savedChangeLabel(change fleetclient.SavedConversationChange) string {
	op := change.Request.Operation
	if _, name, ok := strings.Cut(op, "."); ok {
		op = name
	}
	if op == "delete_archived" {
		op = "delete native archive"
	}
	return op + " · " + change.Label
}

func (r *savedChangeResult) line() line {
	return line{{text: r.status, bold: true}, {text: " · " + savedChangeLabel(r.change)}}
}

func (m *model) savedChangeLines(p *conversationPicker, capacity int) []line {
	v := p.changes
	if v == nil {
		return nil
	}
	header := "pending change · check again"
	if v.checking {
		header = "checking original receipt…"
	}
	rows := []line{}
	if r := p.changeResult; r != nil {
		rows = append(rows, r.line())
	} else {
		rows = append(rows, line{{text: header, bold: true}})
	}
	if v.problem != "" {
		rows = append(rows, line{{text: v.problem}})
	}
	return append(rows, line{{text: savedChangeLabel(v.change)}}, line{{text: v.change.Request.Profile + " on " + v.change.Machine}}, line{{text: "action " + v.change.ID}})
}
