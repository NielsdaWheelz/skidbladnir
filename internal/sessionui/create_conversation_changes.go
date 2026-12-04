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
		if errors.As(msg.err, &f) {
			switch {
			case f.Code == "unavailable" && f.HTTPStatus == 0 || f.Code == "machine_unknown":
				return "change unconfirmed · host unavailable", false
			case msg.menu != nil && f.Code == "ConversationActionNotFound":
				return "no record on host", false
			case msg.menu != nil && f.Code == "ConversationObservationUnsupported":
				return "host does not support checking changes", false
			case f.HTTPStatus != 0:
				return "host replied · change unconfirmed", false
			}
		}
		return "change unconfirmed · no valid receipt", false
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
				if err := m.dismissSavedChange(r.menu, r.change); err != nil {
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
	var refresh tea.Cmd
	if applied && input.Confirm {
		refresh = m.forgetDeletedConversation(change)
	}
	if p != m.fold.conversations || p.changes != msg.menu {
		return refresh
	}
	if v := msg.menu; v != nil && (v.cursor >= len(v.rows) || v.rows[v.cursor].ID != msg.change.ID) {
		return refresh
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
	if msg.menu == nil && refresh == nil {
		p.keepThread = input.Conversation.Thread
		refresh = m.searchConversations(p.query)
	}
	return tea.Batch(retire, refresh)
}

// A confirmed deletion also invalidates an open picker or restore selection
// created while its original sender was waiting for the receipt.
func (m *model) forgetDeletedConversation(change fleetclient.SavedConversationChange) tea.Cmd {
	target := change.Request.Conversation
	if selected := m.form.retained; selected != nil && selected.scope.machine == change.Machine && selected.row.Conversation == target {
		m.form.retained = nil
	}
	p := m.fold.conversations
	if p == nil || p.worktrees != nil || p.scope.machine != change.Machine || !target.MatchesAccount(p.scope.provider, p.scope.account) {
		return nil
	}
	matches := func(row api.AgentConversationRow) bool { return row.Conversation == target }
	for key, page := range p.cached {
		page.Conversations = slices.DeleteFunc(page.Conversations, matches)
		p.cached[key] = page
	}
	p.selected = slices.DeleteFunc(p.selected, matches)
	p.page.Conversations = slices.DeleteFunc(p.page.Conversations, matches)
	p.cursor = min(p.cursor, max(0, len(p.page.Conversations)-1))
	if p.confirmDelete != nil && matches(*p.confirmDelete) {
		p.confirmDelete = nil
	}
	if p.search != nil {
		return m.searchConversations(p.query)
	}
	return nil
}

func (m *model) dismissSavedChange(menu *savedChangeMenu, change fleetclient.SavedConversationChange) error {
	if err := m.client.DismissConversationChange(m.ctx, change.Machine, change.ID); err != nil {
		return err
	}
	if menu != nil {
		menu.rows = slices.DeleteFunc(menu.rows, func(row fleetclient.SavedConversationChange) bool {
			return row.Machine == change.Machine && row.ID == change.ID
		})
		menu.cursor = min(menu.cursor, max(0, len(menu.rows)-1))
	}
	return nil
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
		if err := m.dismissSavedChange(v, change); err != nil {
			v.problem = "could not dismiss local reminder"
			return nil
		}
		p.changeResult = nil
		v.problem = "local reminder dismissed"
		return nil
	}})
	if v.checking == "" {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "check change", rank: 1, act: func(m *model) tea.Cmd {
			p.changeResult = nil
			v.problem = ""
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
	if p.oldChangeHost && v.checking == "" && p.changeResult == nil && v.problem == "" {
		change := v.rows[v.cursor]
		scope, refusal := m.retainedScope()
		if refusal == "" && scope == p.scope && change.Machine == scope.machine && change.Request.Profile == scope.profile && change.Request.Conversation.MatchesAccount(scope.provider, scope.account) {
			lines = append(lines, line{{text: "last search · host did not advertise change checks", role: quietRole}})
		}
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
