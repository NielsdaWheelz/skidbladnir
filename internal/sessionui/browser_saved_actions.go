package sessionui

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

func (m *model) savedBrowserInput(msg tea.KeyPressMsg) (tea.Cmd, bool) {
	b := &m.savedBrowser
	if m.view.kind != viewResume || m.fold.kind != foldNone || m.busy {
		return nil, false
	}
	k := msg.String()
	if b.typing {
		switch k {
		case "esc":
			return m.leaveSavedBrowser(), true
		case "enter":
			m.finishSavedSearch()
			return nil, true
		}
		return nil, true
	}
	if m.activationDisarmed && enterKey(k) {
		return nil, true
	}
	row := m.selectedEntry()
	if k == "up" || k == "down" || k == "j" || k == "k" {
		b.focusing = false
		b.landAfter = nil
	}
	if k == "tab" && row != nil && row.saved != nil {
		b.focusing = !b.focusing || b.actionFocus != row.key
		b.actionFocus = row.key
		m.rebuild()
		return nil, true
	}
	if (k == "down" || k == "j") && row != nil && row.key.kind == browserSource && row.key.id == "more" {
		return m.moreSaved(), true
	}
	return nil, false
}

func (m *model) finishSavedSearch() {
	b := &m.savedBrowser
	b.typing = false
	m.selectField(nil)
	b.landAfter = &browserRowKey{}
	m.rebuild()
	m.landSavedRows(false)
}

func (m *model) savedSearchChanged() tea.Cmd {
	m.savedBrowser.limit = savedPageSize
	return m.refreshSavedBrowser()
}

func (m *model) moreSaved() tea.Cmd {
	for _, r := range slices.Backward(m.rows) {
		if r.saved != nil {
			anchor := r.key
			m.savedBrowser.landAfter = &anchor
			break
		}
	}
	m.savedBrowser.limit += savedPageSize
	m.rebuild()
	m.landSavedRows(false)
	return m.fetchSavedPages()
}

func (m *model) savedBrowserKeys() []key {
	b := &m.savedBrowser
	var keys []key
	keys = append(keys, key{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh catalog", group: "browser", rank: 3, act: func(m *model) tea.Cmd { return tea.Batch(m.refreshSavedCatalog(true), m.readSavedReminders()) }})
	full := m.view.kind == viewResume
	if full {
		keys = append(keys, key{keys: []string{"esc"}, show: "esc", label: "back", group: "browser", keep: true, act: (*model).leaveSavedBrowser},
			key{keys: []string{"/"}, show: "/", label: "search", group: "browser", rank: 1, act: func(m *model) tea.Cmd {
				b.typing, b.focusing, m.activationDisarmed = true, false, false
				m.rebuild()
				return nil
			}},
			key{keys: []string{"f"}, show: "f", label: "filters", group: "browser", rank: 2, act: func(m *model) tea.Cmd { m.openSavedDetail(m.selectedEntry(), "filters"); return nil }})
	}
	r := m.selectedEntry()
	if r == nil {
		return keys
	}
	row := *r
	switch row.key.kind {
	case browserRecovery:
		i := m.peerIndex(row.key.scope.machine)
		if i < 0 || !m.peers[i].OK || m.peers[i].LifecycleAuthority == nil {
			break
		}
		if row.recovery.State.Kind == "choose" && row.recovery.Scope != nil {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "choose a conversation", rank: 1, act: func(m *model) tea.Cmd { return m.openRecoveryChoice(row) }})
		}
		if row.recovery.State.Kind == "choose" || row.recovery.State.Kind == "blocked" {
			keys = append(keys, key{keys: []string{"d"}, show: "d", label: "discard slot…", rank: 2, act: func(m *model) tea.Cmd {
				p := m.openSavedDetail(&row, "discard recovery")
				p.recovery = &recoveryChoice{slot: row.recovery.Slot, scope: row.key.scope, authority: m.peers[i].LifecycleAuthority.HostIdentity}
				return nil
			}})
		}
	case browserSaved:
		if b.recovery != nil {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "reopen this conversation", rank: 1, act: func(m *model) tea.Cmd { return m.actSavedBrowser(row, false) }},
				key{keys: []string{"space", " "}, show: "space", label: "preview", rank: 2, act: func(m *model) tea.Cmd { return m.actSavedBrowser(row, true) }})
			break
		}
		choose := "resume"
		if row.saved.row.Archived {
			choose = "offer restore"
		}
		if full && b.focusing && b.actionFocus == row.key {
			choose = "row actions"
		}
		keys = append(keys, key{keys: []string{"space", " "}, show: "space", label: "preview", group: "session", rank: 1, act: func(m *model) tea.Cmd { return m.actSavedBrowser(row, true) }},
			key{keys: []string{"enter"}, show: "enter", label: choose, group: "session", rank: 1, act: func(m *model) tea.Cmd { return m.actSavedBrowser(row, false) }})
		if full {
			keys = append(keys, key{keys: []string{"ctrl+l"}, show: "ctrl-l", label: "visibility", group: "session", rank: 2, act: func(m *model) tea.Cmd { return m.savedVisibility(&row) }},
				key{keys: []string{"tab"}, keepsResult: true, show: "tab", label: "row actions", group: "session", rank: 1, act: func(m *model) tea.Cmd { return m.openSavedActions(row) }})
		}
	case browserPending, browserSource:
		label := row.title
		if row.key.kind == browserPending {
			label = "check again"
		} else {
			switch row.key.id {
			case "settled":
				label = "expand"
				if b.settledExpanded {
					label = "collapse"
				}
			case "empty":
				label = "refresh catalog"
			}
		}
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: label, group: "browser", rank: 1, act: func(m *model) tea.Cmd { return m.actSavedBrowser(row, false) }})
	}
	return keys
}

func (m *model) openSavedDetail(row *browserRow, screen string) *conversationPicker {
	p := &conversationPicker{screen: screen, opening: newUUID()}
	m.savedBrowser.landAfter = nil
	if row != nil {
		p.anchor, p.target, p.scope = row.key, row.saved, row.key.scope
	}
	m.savedBrowser.focusing = false
	m.fold = fold{kind: foldConversations, conversations: p}
	return p
}

func (m *model) closeSavedDetail(p *conversationPicker) tea.Cmd {
	p.stop()
	m.fold = fold{}
	m.rebuild()
	if i := m.browserKeyIndex(p.anchor); i >= 0 {
		m.navigateRow(i)
	}
	return nil
}

func (m *model) openSavedActions(row browserRow) tea.Cmd {
	if m.savedBrowser.recovery != nil || row.saved == nil {
		return nil
	}
	m.openSavedDetail(&row, "actions")
	return nil
}

func (m *model) actSavedBrowser(row browserRow, preview bool) tea.Cmd {
	if row.key.kind == browserPending {
		for _, change := range m.savedBrowser.pending {
			if change.ID == row.key.id && change.Machine == row.key.scope.machine {
				p := m.openSavedDetail(&row, "pending")
				return m.openSavedReminder(p, change, !preview)
			}
		}
		return m.readSavedReminders()
	}
	if row.key.kind == browserSource {
		switch row.key.id {
		case "settled":
			return m.toggleDisclosure()
		case "history":
			return m.openAgentHistory("settled", true)
		case "more":
			return m.moreSaved()
		case "filters":
			m.openSavedDetail(&row, "filters")
		case "search":
			m.savedBrowser.typing = true
		case "empty":
			return m.refreshSavedCatalog(true)
		}
		return nil
	}
	if row.saved == nil {
		return nil
	}
	r := *row.saved
	if problem := m.savedScopeProblem(r.scope); problem != "" {
		m.fail(problem)
		return nil
	}
	if !preview && m.savedBrowser.recovery != nil {
		if r.row.Archived {
			m.fail("select an active conversation")
			return nil
		}
		p := m.openSavedDetail(&row, "reopen recovery")
		p.recovery = m.savedBrowser.recovery
		return nil
	}
	if !preview && m.savedBrowser.focusing && m.savedBrowser.actionFocus == row.key {
		return m.openSavedActions(row)
	}
	if preview {
		p := m.openSavedDetail(&row, "preview")
		p.history = &savedHistoryView{machine: r.scope.machine, thread: r.row.Conversation.Thread, title: r.title(), selection: &api.SavedConversationScope{Profile: r.scope.profile, Account: r.scope.account, CWD: r.row.CWD}}
		return p.history.read(m, "")
	}
	p := m.openSavedDetail(&row, "open")
	if r.row.Archived {
		p.screen = "restore"
		return nil
	}
	return m.checkSavedWriter(p)
}

type savedOption struct {
	key
	id string
}

func (m *model) savedOptions(p *conversationPicker) []savedOption {
	option := func(k, label string, act func(*model) tea.Cmd) savedOption {
		return savedOption{key{keys: []string{k}, show: k, label: label, rank: 2, act: act}, k}
	}
	var options []savedOption
	switch p.screen {
	case "reopen recovery":
		if p.recovery == nil || p.target == nil {
			return nil
		}
		selected := p.target.row.Conversation
		peer := m.currentRecoveryPeer(*p.recovery, false)
		if peer == nil || p.target.scope != p.recovery.scope || !selected.MatchesAccount(p.recovery.scope.provider, p.recovery.scope.account) {
			return nil
		}
		for _, session := range peer.Sessions {
			raw, ok := recoveryTerminal(session, selected)
			if !ok {
				continue
			}
			live, slot := *raw.Live, *session.Slot
			visit := option("", "visit "+displaytext.SingleLine(session.Name)+" · "+raw.PaneID, func(m *model) tea.Cmd {
				return m.visitRecovery(*p.recovery, selected, slot, live)
			})
			// The same ordinal may belong to a different pane after a refresh.
			visit.keys = nil
			visit.id = fmt.Sprintf("visit/%s/%d/%s/%v", slot.SessionID, slot.Revision, live.Address.Instance, live.Binding)
			options = append(options, visit)
		}
		if len(options) == 0 {
			label := "reopen with original settings"
			if p.recovery.useProfileSettings {
				label = "use " + p.scope.profile + " current permissions and defaults"
			}
			options = append(options, option("y", label, func(m *model) tea.Cmd { return m.submitRecovery(*p.recovery, &selected) }))
		}
	case "discard recovery":
		if p.recovery != nil && m.currentRecoveryPeer(*p.recovery, true) != nil {
			options = append(options, option("y", "discard this recovery slot", func(m *model) tea.Cmd { return m.submitRecovery(*p.recovery, nil) }))
		}
	case "filters":
		options = append(options, option("c", "closed only", func(m *model) tea.Cmd {
			m.closeSavedDetail(p)
			return m.setHistoryFilter(m.savedBrowser.shelf, !m.savedBrowser.closedOnly)
		}))
		for i, s := range []string{"recent", "snoozed", "archived", "settled"} {
			options = append(options, option(fmt.Sprint(i+1), savedShelfLabel(s), func(m *model) tea.Cmd {
				m.closeSavedDetail(p)
				return m.setHistoryFilter(s, m.savedBrowser.closedOnly)
			}))
		}
	case "restore":
		options = append(options, option("r", "restore and resume", func(m *model) tea.Cmd { return m.checkSavedWriter(p) }))
	case "bulk":
		for _, k := range m.bulkConversationKeys(p) {
			if !slices.Contains(k.keys, "esc") {
				options = append(options, savedOption{k, k.keys[0]})
			}
		}
	case "order":
		return m.savedOrderOptions(p)
	case "actions", "visibility":
		if p.target == nil {
			return nil
		}
		s := *p.target
		r := s.row
		if p.screen == "actions" {
			options = append(options, option("v", "visibility", func(m *model) tea.Cmd { return m.openSavedVisibility(p) }))
			if r.PinOperation != "" {
				options = append(options, option("p", strings.TrimPrefix(strings.TrimPrefix(r.PinOperation, "thread."), "app."), func(m *model) tea.Cmd { return m.changeSavedConversation(r, r.PinOperation, false) }))
			}
			if !r.Archived && r.Lifecycle != nil {
				if r.Lifecycle.State == "active" {
					options = append(options, option("o", "reorder", func(m *model) tea.Cmd { return m.readSavedOrder(p) }))
				}
				label := "select for bulk actions"
				i := slices.IndexFunc(m.savedBrowser.selected, func(v retainedSelection) bool { return v.identity() == s.identity() })
				if i >= 0 {
					label = "remove from selection"
				}
				options = append(options, option("s", label, func(m *model) tea.Cmd {
					b := &m.savedBrowser
					if i < 0 {
						b.selected = append(b.selected, s)
					} else {
						b.selected = slices.Delete(b.selected, i, i+1)
					}
					return m.closeSavedDetail(p)
				}))
			}
			if n := len(m.savedBrowser.selected); n > 0 {
				options = append(options, option("b", fmt.Sprintf("manage %d selected", n), func(m *model) tea.Cmd {
					p.selected = slices.Clone(m.savedBrowser.selected)
					p.bulk, p.screen, p.choice = true, "bulk", ""
					return nil
				}))
			}
		}
		if p.screen == "visibility" && r.Archived {
			options = append(options, option("r", "restore and resume…", func(m *model) tea.Cmd { p.screen, p.choice = "restore", ""; return nil }))
		}
		if p.screen == "visibility" && r.Lifecycle == nil && !r.Archived {
			options = append(options, option("a", "archive conversation", func(m *model) tea.Cmd { return m.changeSavedConversation(r, "app.archive", false) }))
		}
		if r.Archived && r.DeleteArchived {
			options = append(options, option("d", "delete native archive…", func(*model) tea.Cmd { p.screen, p.confirmDelete, p.choice = "delete", &r, ""; return nil }))
		}
		for _, change := range m.savedBrowser.pending {
			if q := change.Request.Conversation; change.Machine == s.scope.machine && q.Thread == r.Conversation.Thread && q.MatchesAccount(s.scope.provider, s.scope.account) {
				options = append(options, savedOption{key: key{label: "check again · " + savedChangeLabel(change), act: func(m *model) tea.Cmd {
					return m.openSavedReminder(p, change, true)
				}}, id: change.ID})
			}
		}
		if label := m.triage.caption(); label != "" {
			options = append(options, option("u", label, func(m *model) tea.Cmd { return m.triage.reverse(m.ctx, m.client) }))
			options[len(options)-1].id = m.triage.lastGroup()[0].id
		}
	}
	return options
}

func (m *model) savedDetailKeys(p *conversationPicker) []key {
	back := key{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd {
		if p.screen == "bulk" && (p.bulkCustom || p.bulkConfirm) {
			p.bulkCustom, p.bulkConfirm, p.choice = false, false, ""
			return nil
		}
		return m.closeSavedDetail(p)
	}}
	if p.screen == "delete" && p.confirmDelete != nil || p.bulkConfirm {
		if p.sendingChange || m.triage.busy {
			return nil
		}
		back.keys = []string{"n", "esc"}
		back.show, back.label = "n", "cancel"
		return []key{back, {keys: []string{"enter"}, show: "enter", label: "delete", act: func(m *model) tea.Cmd {
			if !m.statusCanConfirm() {
				return nil
			}
			if p.bulkConfirm {
				return m.runSelected(p, "delete", "")
			}
			return m.changeSavedConversation(*p.confirmDelete, "thread.delete_archived", true)
		}}}
	}
	options := m.savedOptions(p)
	keys := []key{back}
	if p.sendingChange || p.planning || p.search != nil || p.lifecycle != nil || len(options) == 0 {
		return keys
	}
	pick := p.savedChoice(options)
	keys = append(keys, key{keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "choose", rank: 2, act: func(*model) tea.Cmd { p.choice = options[max(0, pick-1)].id; return nil }},
		key{keys: []string{"down"}, keepsResult: true, act: func(*model) tea.Cmd { p.choice = options[min(len(options)-1, pick+1)].id; return nil }})
	if pick >= 0 {
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: options[pick].label, rank: 1, can: options[pick].can, act: options[pick].act})
	}
	for _, o := range options {
		if len(o.keys) != 0 {
			keys = append(keys, o.key)
		}
	}
	return keys
}

func (m *model) savedDetailLines(p *conversationPicker, capacity, width int) []line {
	title := map[string]string{"reopen recovery": "reopen conversation?", "discard recovery": "discard this recovery slot?", "filters": "filters", "actions": "row actions", "visibility": "visibility", "restore": "restore this archived chat?", "open": "open chat", "order": "reorder in this profile", "delete": "native history", "bulk": "selected chats"}[p.screen]
	var out []line
	if p.bulk {
		if text := m.triage.status(); text != "" {
			out = append(out, line{{text: text}})
		}
		if p.bulkConfirm {
			for _, selected := range p.selected {
				out = append(out, line{{text: selected.title() + " on " + selected.scope.machine}})
			}
			return out[:min(capacity, len(out))]
		}
		if p.bulkCustom {
			label := "wake at · local yyyy-mm-dd hh:mm  "
			if len(label)+1 > width {
				label = "wake at  "
			}
			row := line{{text: label, bold: true}}
			row = p.bulkWake.appendRow(row, width-row.width(), !m.triage.busy, nil)
			return append([]line{row}, out...)
		}
	}
	if p.screen == "open" && p.search == nil {
		title = "resume"
	}
	if p.target != nil {
		title += " · " + cmp.Or(displaytext.SingleLine(p.target.row.Name), "untitled")
	}
	out = append(out, line{{text: title, bold: true}})
	if p.screen == "reopen recovery" && p.target != nil && len(out) < capacity {
		out = append(out, line{{text: p.target.row.Conversation.Thread}})
	}
	if p.sendingChange || p.planning || p.search != nil {
		return out
	}
	options := m.savedOptions(p)
	if (p.screen == "reopen recovery" || p.screen == "discard recovery") && len(options) == 0 && len(out) < capacity {
		return append(out, line{{text: "recovery changed · select the session again", role: quietRole}})
	}
	room := max(0, capacity-len(out))
	pick := p.savedChoice(options)
	if pick < 0 && p.choice != "" {
		out = append(out, line{{text: "that action changed · ↑↓ choose again", role: quietRole}})
		room = max(0, room-1)
	}
	start := max(0, pick-room+1)
	for i := start; i < min(start+room, len(options)); i++ {
		label := strings.TrimSpace(options[i].show + "  " + options[i].label)
		if i == pick {
			out = append(out, line{{text: "› " + label, role: goldRole, bold: true}})
		} else {
			out = append(out, line{{text: "  " + label}})
		}
		out[len(out)-1].mark(pointerTarget{kind: pointerLiveAction, section: "saved", browser: p.anchor, value: p.optionToken(options[i])})
	}
	return out
}

func (p *conversationPicker) savedChoice(options []savedOption) int {
	if p.choice == "" && len(options) != 0 {
		p.choice = options[0].id
	}
	return slices.IndexFunc(options, func(o savedOption) bool { return o.id == p.choice })
}

func (p *conversationPicker) optionToken(o savedOption) string {
	return fmt.Sprintf("%s/%s/%t/%t/%s", p.opening, p.screen, p.bulkConfirm, p.bulkCustom, o.id)
}

func (m *model) clickSavedOption(target pointerTarget) tea.Cmd {
	p := m.fold.conversations
	if p == nil || p.worktrees != nil || target.browser != p.anchor || p.sendingChange || p.planning || p.search != nil || p.lifecycle != nil || p.changes != nil {
		return nil
	}
	for _, o := range m.savedOptions(p) {
		if p.optionToken(o) != target.value {
			continue
		}
		if refusal := o.refusal(m); refusal != "" {
			m.fail(refusal)
			return nil
		}
		return o.act(m)
	}
	return nil
}

func (m *model) setHistoryFilter(shelf string, closedOnly bool) tea.Cmd {
	b := &m.savedBrowser
	b.shelf, b.closedOnly, b.limit = shelf, closedOnly, savedPageSize
	b.selected, b.focusing, b.landAfter = nil, false, &browserRowKey{}
	return m.refreshSavedBrowser()
}
