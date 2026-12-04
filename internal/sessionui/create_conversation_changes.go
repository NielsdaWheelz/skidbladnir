package sessionui

import (
	"errors"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type savedChangeMenu struct {
	rows     []fleetclient.SavedConversationChange
	cursor   int
	checking string
	problem  string
}

type savedChangeResult struct {
	change fleetclient.SavedConversationChange
	menu   *savedChangeMenu
	status string
}

type savedConversationActionMsg struct {
	picker  *conversationPicker
	menu    *savedChangeMenu
	change  fleetclient.SavedConversationChange
	receipt api.AgentConversationActionReceipt
	err     error
	retire  *savedChangeResult
}

func (m *model) changeSavedConversation(row api.AgentConversationRow, operation string, confirm bool) tea.Cmd {
	p := m.fold.conversations
	if p.sendingChange {
		return nil
	}
	if operation == "thread.delete_archived" {
		if !confirm || p.cursor < 0 || p.cursor >= len(p.page.Conversations) {
			return nil
		}
		current := p.page.Conversations[p.cursor]
		if current.Conversation != row.Conversation || current.CWD != row.CWD || !current.Archived || !current.DeleteArchived {
			m.inform("archive selection changed · choose it again")
			return nil
		}
	}
	input := api.AgentConversationAction{Profile: p.scope.profile, CWD: row.CWD, Conversation: row.Conversation, Operation: operation, Confirm: confirm}
	change, err := m.client.RememberConversationChange(m.ctx, p.scope.machine, input, retainedLabel(row))
	if err != nil {
		m.fail("could not save local reminder · change not sent")
		return nil
	}
	p.sendingChange, p.changeResult = true, nil
	return func() tea.Msg {
		receipt, err := m.client.ChangeConversation(m.ctx, change.Machine, change.ID, change.Request)
		return savedConversationActionMsg{picker: p, change: change, receipt: receipt, err: err}
	}
}

func savedChangeOutcome(msg savedConversationActionMsg) (status string, terminal bool) {
	if msg.err != nil {
		var f *fleetclient.Failure
		if msg.menu != nil && errors.As(msg.err, &f) {
			switch f.Code {
			case "ConversationActionNotFound":
				return "no record on host", false
			case "ConversationObservationUnsupported":
				return "host does not support checking changes", false
			}
		}
		return "change unconfirmed · host unavailable", false
	}
	r, change := msg.receipt, msg.change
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
		if r.Conversation != nil && *r.Conversation == target ||
			r.NativeID == target.Thread && (r.Conversation == nil || r.Conversation.MatchesAccount(target.Provider, target.Account)) {
			if r.State == "observed" {
				return "requested state observed", true
			}
			return "change applied", true
		}
		return "change unconfirmed · receipt mismatch", false
	default:
		return "change unknown", false
	}
}

func (m *model) settleSavedConversationAction(msg savedConversationActionMsg) tea.Cmd {
	p := msg.picker
	if r := msg.retire; r != nil {
		if m.fold.conversations != p || p.changeResult != r || p.changes != r.menu {
			return nil
		}
		// This update follows the result's View. Check the composed, clipped
		// fold on the active screen. Layout probes must never acknowledge it.
		if !m.blurred && !m.terminalLent && m.managed == nil && m.readerTTY == nil && !m.rail.state.StageKeys {
			rows := m.frame().fold
			if len(rows) > 0 && slices.ContainsFunc(rows[0], func(s span) bool { return s.text == r.status }) {
				if err := m.client.DismissConversationChange(m.ctx, r.change.Machine, r.change.ID); err != nil {
					m.fail("could not clear local reminder")
				}
				return nil
			}
		}
		return tea.Tick(time.Second, func(time.Time) tea.Msg { return msg })
	}
	if msg.menu == nil {
		p.sendingChange = false
	} else {
		msg.menu.checking = ""
	}
	status, terminal := savedChangeOutcome(msg)
	change := msg.change
	input := change.Request
	applied := terminal && (msg.receipt.State == "applied" || msg.receipt.State == "observed")
	if selected := m.form.retained; applied && input.Confirm && selected != nil && selected.scope.machine == change.Machine && selected.row.Conversation == input.Conversation {
		m.form.retained = nil
	}
	if p != m.fold.conversations || p.changes != msg.menu {
		return nil
	}
	if v := msg.menu; v != nil && (v.cursor >= len(v.rows) || v.rows[v.cursor].ID != msg.change.ID) {
		return nil
	}
	if msg.menu == nil && !terminal {
		status += " · ctrl-g to check"
	}
	result := &savedChangeResult{change: change, menu: msg.menu, status: status}
	p.changeResult = result
	if !terminal {
		return nil
	}
	if op, ok := strings.CutPrefix(input.Operation, "app."); ok && applied && msg.menu == nil {
		m.triage.remember(triageAction{change.Machine, input.Conversation.Thread, change.ID, api.AppLifecycleChange{Operation: op, Selection: &api.SavedConversationScope{Profile: input.Profile, Account: input.Conversation.Account, CWD: input.CWD}}, nil})
	}
	retire := func() tea.Msg { return savedConversationActionMsg{picker: p, retire: result} }
	if msg.menu != nil {
		return retire
	}
	p.keepThread = input.Conversation.Thread
	return tea.Batch(retire, m.searchConversations(p.query))
}

func (m *model) savedChangeKeys(p *conversationPicker) []key {
	v := p.changes
	move := func(by int) tea.Cmd {
		next := min(max(0, v.cursor+by), max(0, len(v.rows)-1))
		if next != v.cursor {
			v.cursor, v.problem, p.changeResult = next, "", nil
		}
		return nil
	}
	keys := []key{
		{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd {
			p.changes, p.changeResult = nil, nil
			return m.searchConversations(p.query)
		}},
		{keys: []string{"up"}, show: "↑↓", label: "move", rank: 2, act: func(*model) tea.Cmd { return move(-1) }},
		{keys: []string{"down"}, act: func(*model) tea.Cmd { return move(1) }},
	}
	if len(v.rows) == 0 {
		return keys
	}
	change := v.rows[v.cursor]
	keys = append(keys, key{keys: []string{"x"}, show: "x", label: "dismiss locally", rank: 2, act: func(m *model) tea.Cmd {
		if err := m.client.DismissConversationChange(m.ctx, change.Machine, change.ID); err != nil {
			v.problem = "could not dismiss local reminder"
			return nil
		}
		v.rows = slices.Delete(v.rows, v.cursor, v.cursor+1)
		v.cursor = min(v.cursor, max(0, len(v.rows)-1))
		p.changeResult = nil
		v.problem = "local reminder dismissed"
		return nil
	}})
	if v.checking == "" {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "check change", rank: 1, act: func(m *model) tea.Cmd {
			p.changeResult = nil
			v.problem = ""
			if p.oldChangeHost && change.Machine == p.scope.machine {
				v.problem = "host does not support checking changes"
				return nil
			}
			v.checking = change.ID
			return func() tea.Msg {
				r, err := m.client.ObserveConversationChange(m.ctx, change.Machine, change.ID)
				return savedConversationActionMsg{picker: p, menu: v, change: change, receipt: r, err: err}
			}
		}})
	}
	return keys
}

func savedChangeLabel(change fleetclient.SavedConversationChange) string {
	op := strings.TrimPrefix(strings.TrimPrefix(change.Request.Operation, "thread."), "app.")
	if op == "delete_archived" {
		op = "delete archive"
	}
	return op + " · " + change.Label
}

func (r *savedChangeResult) line() line {
	return line{{text: r.status, bold: true}, {text: " · " + savedChangeLabel(r.change)}}
}

func (m *model) savedChangeLines(p *conversationPicker, capacity int) []line {
	v := p.changes
	lines := []line{}
	if r := p.changeResult; r != nil && r.menu == v {
		lines = append(lines, r.line())
	}
	if v.problem != "" {
		lines = append(lines, line{{text: v.problem}})
	}
	lines = append(lines, line{{text: "saved changes · local reminders", bold: true}})
	if len(v.rows) == 0 {
		if v.problem == "" {
			lines = append(lines, line{{text: "no local reminders"}})
		}
		return lines
	}
	room := max(1, capacity-len(lines))
	start := max(0, v.cursor-room+1)
	for i := start; i < min(len(v.rows), start+room); i++ {
		change := v.rows[i]
		host := change.Machine
		if idx := m.peerIndex(host); idx >= 0 {
			host = m.peers[idx].Label
		}
		label := savedChangeLabel(change) + " · " + change.Request.Profile + " on " + host
		if change.CheckOnly {
			label = "earlier " + label
		}
		if i == v.cursor {
			if v.checking == change.ID {
				label = "checking… · " + label
			}
			lines = append(lines, line{{text: "› " + label, role: goldRole, bold: true}})
		} else {
			lines = append(lines, line{{text: "  " + label}})
		}
	}
	return lines
}
