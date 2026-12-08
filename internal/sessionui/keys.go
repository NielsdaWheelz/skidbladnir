package sessionui

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

type fieldEdit int

const (
	insertTyped fieldEdit = iota
	insertPaste
	eraseLast
)

func (m *model) backspace() tea.Cmd {
	return m.editText("", eraseLast)
}

// editText changes the active field. Erasing is a key action, so an empty
// insertion leaves even an accepted parent and its candidate alone.
func (m *model) editText(text string, edit fieldEdit) tea.Cmd {
	erase := edit == eraseLast
	if !erase && text == "" {
		return nil
	}
	change := func(previous string) string {
		if erase {
			_, size := utf8.DecodeLastRuneInString(previous)
			return previous[:len(previous)-size]
		}
		return previous + text
	}
	switch {
	case m.fold.lost != nil:
		draft := m.fold.lost
		draft.text = change(draft.text)
	case m.fold.usageHistory != nil && m.fold.usageHistory.priceScreen == "edit":
		d := m.fold.usageHistory.draft
		if next := change(d.fields[d.field]); (d.field != 0 || !d.existing) && next != d.fields[d.field] {
			d.fields[d.field] = next
			d.touched[d.field] = true
			d.error = ""
		}
	case m.busy:
	case m.fold.kind == foldNone && m.sessionSearch.typing:
		if !erase {
			m.activationDisarmed = false
		}
		m.editSearch(change(m.view.words))
	case m.fold.metadata() && !m.metadata.checking && !m.metadata.saveFocused:
		m.editMetadataText(change(m.metadata.draft))
	case m.fold.kind == foldParent && !m.parentEditor.settling && m.parentEditor.choosing():
		m.editParentQuery(change(m.parentEditor.query))
	case m.fold.kind == foldConversations && m.fold.conversations.history != nil:
		return nil
	case m.fold.kind == foldConversations && m.fold.conversations.bulkCustom:
		p := m.fold.conversations
		value := change(p.bulkWake)
		if len(value) <= 16 {
			p.bulkWake = value
		}
	case m.fold.kind == foldConversations && !m.fold.conversations.bulk && m.fold.conversations.lifecycle == nil && m.fold.conversations.confirmDelete == nil && m.fold.conversations.confirmRemoval == nil && m.fold.conversations.layoutCommands == nil:
		query := m.fold.conversations.query
		if value := change(query); value != query {
			return m.searchConversations(value)
		}
	case m.fold.kind == foldDraft && m.form.defaults != nil && m.form.defaults.editor != nil:
		m.editDefaultsText(change)
	case m.fold.kind == foldDraft && m.form.send != nil && m.form.send.open && m.form.trust == nil:
		if edit == insertPaste && !m.form.send.waiting && m.form.send.field == "" {
			return m.pasteInitialPrompt(text)
		}
		return m.editInitialPrompt(change)
	case m.fold.kind == foldDraft && m.field >= formName && m.field < formCreate:
		draft := m.draftText()
		if value := change(draft); value != draft {
			return m.setDraftText(value)
		}
	}
	return nil
}

// onKey applies the same admission rule used by the hint and verdict.
func (m *model) onKey(message tea.KeyPressMsg) tea.Cmd {
	m.browserNavigated = true
	if m.view.kind == viewResume && m.fold.kind == foldNone {
		if cmd, handled := m.savedBrowserInput(message); handled {
			return cmd
		}
	}
	if p := m.fold.conversations; p != nil && p.lifecycle != nil {
		action, back := p.lifecycle.key(message, m.statusCanConfirm())
		if back {
			p.lifecycle = nil
			return m.searchConversations(p.query)
		}
		return action
	}
	pressed := message.String()
	if m.quotaDetails.pending != nil {
		return nil
	}
	if m.activationDisarmed && m.fold.kind == foldNone && (pressed == "enter" || pressed == "shift+enter" || !m.sessionSearch.typing && pressed == "y") {
		return nil
	}
	if !m.busy && pressed == "ctrl+c" {
		return tea.Quit
	}

	for _, entry := range m.keys() {
		if slices.Contains(entry.keys, pressed) {
			return m.press(entry)
		}
	}
	if m.busy && m.fold.lost == nil {
		return nil
	}
	if m.fold.lost == nil && m.fold.kind == foldParent && (m.parentEditor.locked() || m.parentEditor.settling) {
		return nil
	}
	if pressed == "ctrl+r" {
		m.status.begin()
		m.leaveClose()
		return m.refreshManually()
	}
	// Any other key closes a question, so stray typing cannot hold it open for a
	// later enter or y.
	if m.fold.kind == foldBranch {
		return m.cancelBranch()
	}
	if m.fold.kind == foldConfirm {
		m.closeFold()
		return nil
	}
	return m.editText(message.Text, insertTyped)
}

// press is an admitted key's entry pressed, by its key or by a click on a
// tab: its refusal said, or its action.
func (m *model) press(entry key) tea.Cmd {
	if _, asking := m.actionStatus().(statusQuestion); !asking && !entry.keepsResult {
		m.status.begin()
		m.leaveClose()
	}
	if refusal := entry.refusal(m); refusal != "" {
		if entry.onRefusal != nil {
			entry.onRefusal(m)
		}
		m.refuse(refusal)
		return nil
	}
	return entry.act(m)
}

// closeFold presses each open fold's escape until none is open, so every fold
// retires what it owns.
func (m *model) closeFold() {
	for m.fold.kind != foldNone {
		if m.fold.branch != nil {
			m.fold = fold{}
			return
		}
		entries := m.keys()
		escape := slices.IndexFunc(entries, func(entry key) bool { return slices.Contains(entry.keys, "esc") })
		entries[escape].act(m)
	}
}

type key struct {
	keys        []string
	show, label string
	group       string
	rank        int
	keep        bool
	keepsResult bool
	can         func(*model) string
	onRefusal   func(*model)
	act         func(*model) tea.Cmd
}

func (k key) refusal(m *model) string {
	if k.can != nil {
		return k.can(m)
	}
	return ""
}

func (m *model) keys() []key {
	if p := m.form.preparing; m.fold.kind == foldDraft && p != nil {
		return []key{{keys: []string{"esc"}, show: "esc", label: "cancel", keep: true, act: func(m *model) tea.Cmd {
			p.cancel()
			m.form.preparing, m.busy = nil, false
			return nil
		}}}
	}
	if m.busy {
		// The submitted request retains the writer. Its vanished draft can
		// still be edited, parked, inspected, copied, or discarded locally.
		switch {
		case m.fold.lost != nil:
			return m.lostKeys()
		case m.parkedWrite != nil && m.fold.kind == foldDetails:
			return m.detailKeys()
		case m.parkedWrite != nil && m.fold.kind == foldNone && len(m.history) > 0:
			return m.parkedDraftKeys()
		default:
			return nil
		}
	}
	var entries []key
	switch {
	case m.managed != nil:
		// A reader covers the table and hands it only the table's option keys,
		// which a fold or a search left open beneath must not take. closeFold
		// never meets this case: a visit is live under a reader only once enter
		// has closed the fold.
		entries = m.tableKeys()
	case m.fold.lost != nil:
		entries = m.lostKeys()
	case m.fold.kind == foldDetails:
		entries = m.detailKeys()
	case m.fold.kind == foldUsageHistory:
		entries = m.usageHistoryKeys()
	case m.fold.kind == foldQuota:
		entries = m.quotaDetailKeys()
	case m.fold.kind == foldBranch:
		entries = m.branchKeys()
	case m.fold.kind == foldConfirm:
		entries = []key{
			{keys: []string{"y"}, show: "y", label: "send", rank: 1,
				can: func(m *model) string {
					if !m.statusCanConfirm() {
						return "enlarge to confirm"
					}
					return m.confirmRefusal()
				},
				act: func(m *model) tea.Cmd {
					question := m.fold
					m.fold = fold{}
					subject := question.name + " on " + question.machine
					return m.execute(question.request, subject)
				}},
			{keys: []string{"esc", "n", "q"}, show: "esc", label: "cancel", keep: true,
				act: func(m *model) tea.Cmd { m.fold = fold{}; return nil }},
			m.usageKey(0),
		}
	case m.fold.kind == foldParent:
		entries = m.parentKeys()
	case m.fold.metadata():
		entries = m.metadataKeys()
	case m.fold.kind == foldDraft:
		entries = m.draftKeys()
	case m.fold.kind == foldConversations:
		entries = m.conversationKeys()
	case m.fold.kind == foldTerminal:
		entries = m.terminalKeys()
	case m.fold.kind == foldLiveActions:
		entries = m.liveActionKeys()
	case m.fold.kind == foldKeys:
		entries = []key{{keys: []string{"esc", "q", "?"}, show: "esc", label: "close", keep: true,
			act: func(m *model) tea.Cmd { m.fold = fold{}; return nil }}}
		// Any other table key closes the map before it acts; a detach keeps it,
		// as it keeps any fold.
		for _, entry := range m.tableKeys() {
			if entry.keys[0] != "q" && entry.keys[0] != "?" && entry.keys[0] != "esc" {

				act := entry.act
				entry.rank, entry.act = 0, func(m *model) tea.Cmd { m.fold = fold{}; return act(m) }
				entries = append(entries, entry)
			}
		}
	case m.sessionSearch.typing:
		// Leaving the box keeps a search; an empty box has none to keep.
		entries = []key{
			{keys: []string{"enter"}, show: "enter", label: m.browserOpenLabel(), rank: 1,
				can: (*model).browserAttachGuard, act: (*model).attach},
			m.newTabKey(),
			{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear", rank: 2,
				act: func(m *model) tea.Cmd { m.editSearch(""); return nil }},
			{keys: []string{"up"}, keepsResult: true, show: "↑↓", label: "move", rank: 3,
				act: func(m *model) tea.Cmd { m.sessionSearch.typing = false; m.move(-1); return nil }},
			{keys: []string{"down"}, keepsResult: true, act: func(m *model) tea.Cmd { m.sessionSearch.typing = false; m.move(1); return nil }},
			{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace},
			{keys: []string{"esc"}, show: "esc", label: "cancel", keep: true,
				act: func(m *model) tea.Cmd { m.endSearch(); return nil }},
		}
	default:
		entries = m.tableKeys()
	}
	return append(entries, m.visitKeys()...)
}

// The table is the authority for input, visible hints and the key map. Its
// order is the key map's.
func (m *model) tableKeys() []key {
	defaultMachine := m.client.DefaultMachine()
	draft := createDraft{machine: defaultMachine, launch: launchChoice{kind: fleetclient.LaunchTerminal}, group: m.view.label.String()}
	closeLabel := "close tab"
	if m.rail.activeTab != 0 {
		closeLabel += " " + strconv.Itoa(m.rail.activeTab)
	}
	entries := []key{
		{keys: []string{"enter"}, show: "enter", label: m.browserOpenLabel(), group: "session", rank: 1,
			can: (*model).browserAttachGuard, act: (*model).attach},
		m.newTabKey(),
		{keys: []string{"t"}, show: "t", label: closeLabel, group: "session", rank: 3,
			can: func(m *model) string {
				if m.rail.activeTab == 0 {
					return "no open tab to close."
				}
				return ""
			}, act: func(m *model) tea.Cmd { return m.closeTab(m.rail.activeTab) }},
	}
	// A single key-map entry represents the nine numbered shortcuts.
	shown := false
	for index := range m.rail.tabs {
		number := strconv.Itoa(index + 1)
		entry := key{keys: []string{"alt+" + number}, label: "go to tab", group: "session",
			can: func(m *model) string {
				slot := m.rail.tabs[index]
				row := m.tabRow(slot)
				if row == nil {
					if slot != (browserRowKey{}) {
						return "tab " + number + " target changed; nothing was opened."
					}
					return "tab " + number + " is empty; nothing was opened."
				}
				return m.attachGuard(*row)
			},
			act: func(m *model) tea.Cmd {
				return m.goToTab(index + 1)
			}}
		if !shown && (entry.refusal(m) == "" || index == len(m.rail.tabs)-1) {
			entry.show, shown = "option+1–9", true
		}
		entries = append(entries, entry)
	}
	entries = append(entries, []key{
		{keys: []string{"/"}, show: "/", label: "search", group: "browser", rank: 2,
			can: func(m *model) string {
				if !m.chrome().strip {
					return "window too small for the search box."
				}
				return ""
			},
			act: func(m *model) tea.Cmd {
				// Returning to the box keeps where the search began.
				if m.view.kind != viewSearch {
					m.sessionSearch.from, m.sessionSearch.row = m.view, m.selectedRef()
				}
				m.sessionSearch.typing = true
				return nil
			}},
		{keys: []string{"N"}, show: "N", label: "new session…", group: "create", rank: 7,
			can: func(m *model) string {
				if m.parkedLaunch != nil {
					return m.foldRoom(fold{kind: foldDraft})
				}
				if m.peerIndex(defaultMachine.Handle) < 0 {
					return defaultMachine.Label + " is no longer listed; nothing was sent."
				}
				return m.foldRoom(fold{kind: foldDraft})
			},
			act: func(m *model) tea.Cmd {
				if saved := m.parkedLaunch; saved != nil {
					m.parkedLaunch = nil
					return m.openDraft(*saved, formCreate, false)
				}
				draft.launch = launchChoice{kind: fleetclient.LaunchAgent}
				if i := m.peerIndex(defaultMachine.Handle); i >= 0 && len(m.peers[i].Profiles) > 0 {
					p := m.peers[i].Profiles[0]
					draft.launch.profile = p.Key
					if modes := interfaceChoices(p); len(modes) > 0 {
						draft.launch.mode = modes[0]
					}
				}
				return m.openDraft(draft, formProfile, false)
			}},
		{keys: []string{"n"}, show: "n", label: "new terminal…", group: "create", rank: 8,
			can: func(m *model) string { return m.foldRoom(fold{kind: foldTerminal}) },
			act: func(m *model) tea.Cmd {
				m.form = draft
				m.fold = fold{kind: foldTerminal}
				return nil
			}},
		{keys: []string{"c"}, show: "c", label: "another like this…", group: "create", rank: 6,
			can: func(m *model) string {
				if m.parkedLaunch != nil {
					return "a launch is parked · N checks its receipt"
				}
				if refusal := localRowGuard("create")(m); refusal != "" {
					return refusal
				}
				return m.foldRoom(fold{kind: foldDraft, seeded: true})
			},
			act: (*model).seededDraft},
		{keys: []string{"x"}, show: "x", label: "close session…", group: "session", rank: 5,
			can: rowGuard("close"), act: (*model).openClose},
		{keys: []string{"s"}, show: "s", label: "interrupt…", group: "session", rank: 9,
			can: func(m *model) string {
				if refusal := rowGuard("interrupt")(m); refusal != "" {
					return refusal
				}
				if managedSession(m.selectedRow().Session) {
					return "open the conversation to see its available controls."
				}
				return m.foldRoom(m.interruption())
			}, act: func(m *model) tea.Cmd { m.fold = m.interruption(); return nil }},
		{keys: []string{"T"}, show: "T", label: "terminal here", group: "create", rank: 10,
			can: func(m *model) string {
				if refusal := localRowGuard("terminal here")(m); refusal != "" {
					return refusal
				}
				return m.attachRefusal()
			},
			act: func(m *model) tea.Cmd {
				row := m.selectedRow()
				return m.execute(fleetclient.Request{Operation: "shell", Ref: row.Session.Ref.Reference}, row.Session.Name+" on "+row.Label)
			}},
		{keys: []string{"r"}, show: "r", label: "rename…", group: "session", rank: 5, can: editGuard(foldRename, "rename"), act: func(m *model) tea.Cmd { m.openMetadata("rename"); return nil }},
		{keys: []string{"g"}, show: "g", label: "group…", group: "session", rank: 6, can: editGuard(foldGroup, "group"), act: func(m *model) tea.Cmd { m.openMetadata("group"); return nil }},
		{keys: []string{"p"}, show: "p", label: "parent…", group: "session", rank: 7, can: editGuard(foldParent, "parent"), act: func(m *model) tea.Cmd { m.openParent(); return nil }},

		{keys: []string{"tab"}, keepsResult: true, show: "tab", label: "next needing input", group: "session", rank: 4,
			can: queuedGuard(1), act: queuedMove(1)},
		{keys: []string{"shift+tab"}, keepsResult: true, show: "shift-tab", label: "previous", group: "session",
			can: queuedGuard(-1), act: queuedMove(-1)},
		{keys: []string{"up", "k"}, keepsResult: true, show: "↑↓ jk", label: "move", group: "browser",
			act: func(m *model) tea.Cmd { m.move(-1); return nil }},
		{keys: []string{"down", "j"}, keepsResult: true, act: func(m *model) tea.Cmd { m.move(1); return nil }},
		{keys: []string{"left", "h"}, keepsResult: true, show: "←→ hl", label: "step view", group: "browser",
			act: func(m *model) tea.Cmd { m.step(-1); return nil }},
		{keys: []string{"right", "l"}, keepsResult: true, act: func(m *model) tea.Cmd { m.step(1); return nil }},
		{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh", group: "browser",
			act: (*model).refreshManually},
		{keys: []string{"e"}, show: "e", label: "open in editor", group: "session",
			can: (*model).checkoutShortcutRefusal, act: func(m *model) tea.Cmd { return m.sideShortcut(sideEditor) }},
		{keys: []string{"a"}, show: "a", label: "row actions", group: "session", rank: 3,
			can: (*model).liveActionGuard, act: (*model).openLiveActions},
		m.usageKey(11),
		{keys: []string{"R"}, show: "shift-r", label: "agent history", group: "browser", rank: 2, act: func(m *model) tea.Cmd { return m.openAgentHistory("recent", false) }},
		{keys: []string{"U"}, show: "shift-u", label: "usage", group: "browser", rank: 12, act: (*model).openQuotaDetails},
		{keys: []string{"?"}, show: "?", label: "keys", group: "browser", keep: true,
			act: func(m *model) tea.Cmd { m.fold = fold{kind: foldKeys}; return nil }},
		{keys: []string{"q"}, show: "q", label: "quit", group: "browser", keep: m.rail.visit == nil,
			act: func(*model) tea.Cmd { return tea.Quit }},
	}...)
	if m.view.kind == viewResume {
		navigation := []key{}
		for _, k := range entries {
			switch k.keys[0] {
			case "enter":
				if row := m.selectedEntry(); row != nil && row.key.kind == browserDraft {
					navigation = append(navigation, k)
				}
			case "up", "down", "ctrl+r", "?", "q", "U", "u", "alt+1", "alt+2", "alt+3", "alt+4", "alt+5", "alt+6", "alt+7", "alt+8", "alt+9":
				navigation = append(navigation, k)
			}
		}
		return append(m.savedBrowserKeys(), navigation...)
	}
	if r := m.selectedEntry(); r != nil && r.key.kind == browserSession && r.key.actor.PID != 0 {
		entries = append(entries, key{keys: []string{"ctrl+l"}, show: "ctrl-l", label: "visibility", group: "session", rank: 3, act: func(m *model) tea.Cmd { return m.savedVisibility(m.selectedEntry()) }})
	}
	if row := m.selectedEntry(); row != nil && (row.key.kind == browserSaved || row.key.kind == browserPending || row.key.kind == browserSource) {
		entries = append(m.savedBrowserKeys(), entries...)
	}
	if row := m.selectedEntry(); row != nil && row.hasChildren {
		label := "expand"
		if m.rowDisclosed(*row) {
			label = "collapse"
		}
		entries = append(entries, key{keys: []string{"space", " "}, show: "space", label: label, group: "session", rank: 3, act: (*model).toggleDisclosure})
	}
	if m.view.kind == viewSearch {
		entries = append(entries, key{keys: []string{"esc"}, show: "esc", label: "cancel", group: "browser", keep: true,
			act: func(m *model) tea.Cmd { m.endSearch(); return nil }})
	}
	return entries
}

// visitKeys end every key set while a session is shown beside the browser.
func (m *model) visitKeys() []key {
	current := m.rail.visit
	if current == nil {
		return nil
	}
	return []key{
		{keys: []string{"ctrl+]"}, show: "ctrl-]", label: "back", group: "browser", keep: m.fold.kind == foldNone && !m.sessionSearch.typing && m.view.kind != viewSearch,
			act: func(m *model) tea.Cmd { return m.returnStageKeys(current.id) }},
		{keys: []string{"ctrl+d"}, show: "ctrl-d", label: "detach", group: "browser",
			act: func(m *model) tea.Cmd {
				err := m.rail.client.Table(current.id)
				command := m.readRail(nil)
				if err != nil && m.rail.visit != nil {
					m.fail("could not detach from " + current.subject() + ".")
				}
				return command
			}},
	}
}

func (m *model) refreshManually() tea.Cmd {
	m.usageLane.trailing = true
	m.quotaDetails.next = time.Time{}
	inventory := m.refresh(true)
	if m.fold.kind == foldNone && (m.catalogHasProblem() || m.savedBrowser.pendingProblem != "") {
		return tea.Batch(inventory, m.refreshSavedCatalog(true), m.readSavedReminders())
	}
	return inventory
}

func (m *model) usageKey(rank int) key {
	return key{keys: []string{"u"}, show: "u", label: "usage", group: "browser", rank: rank,
		can: func(m *model) string {
			if m.band {
				return ""
			}
			if m.ground.note == "" {
				return "reading the terminal's colours; press u again."
			}
			f := m.chrome()
			grid := usageGrid(m.usageRows())
			if f.bandLimit() < usageMinLines || f.width < grid {
				return "window too small to show usage: the band needs " + strconv.Itoa(grid+2) + " columns and three free lines."
			}
			return ""
		},
		act: func(m *model) tea.Cmd {
			m.band = !m.band
			m.revealGeneration++
			if m.band {
				m.usageLane.trailing = true
			}
			if m.band && m.ground.raise != nil {
				m.reveal = m.now
				return m.revealTick()
			}
			m.reveal = time.Time{}
			return nil
		}}
}

func rowGuard(action string) func(*model) string {
	return func(m *model) string {
		row := m.selectedRow()
		if row == nil {
			return "no session selected"
		}
		if row.Available && (row.Session.Open.Kind == "unsupported" || action == "interrupt" || action == "close") {
			if reason := sessionSurfaceRefusal(row); reason != "" {
				return reason
			}
		}
		if row.Available {
			if action == "close" && row.Session.ManagedCloseUnqualified {
				return managedCloseUnqualified
			}
			return ""
		}
		return m.rowRefusal(*row, action)
	}
}

// attachGuard is why row cannot be attached to, or "". The session shown, in a
// visit or a reader, takes its keys back or keeps them whatever its row reads.
func (m *model) attachGuard(row fleetclient.Row) string {
	if m.rail.visit != nil && row.Session.Ref.SessionEqual(m.rail.visit.ref) ||
		m.managed != nil && row.Session.Ref.SessionEqual(m.managed.ref) {
		return ""
	}
	if m.rowAttachable(row) {
		return m.attachRefusal()
	}
	return m.rowRefusal(row, "attach")
}

// attach acts on the selected row once attachGuard admits it.
func (m *model) attach() tea.Cmd {
	row := m.selectedEntry()
	if row == nil {
		return nil
	}
	switch row.key.kind {
	case browserSession, browserRaw, browserTask, browserDecision:
		return m.openBrowserEntry(*row)
	case browserDraft:
		return m.openBrowserDraft(*row)
	case browserPending, browserSaved, browserSource:
		return m.actSavedBrowser(*row, false)
	}
	return nil
}

func (m *model) newTabKey() key {
	return key{keys: []string{"shift+enter"}, show: "shift+enter", label: "new tab", group: "session", rank: 2,
		can: func(m *model) string {
			if m.freeTab() == 0 {
				return "all nine tabs are in use; nothing was opened."
			}
			row := m.selectedEntry()
			if row == nil || row.key.kind != browserRaw && row.key.kind != browserSession {
				return "choose an open session or terminal"
			}
			return m.browserAttachGuard()
		},
		act: func(m *model) tea.Cmd {
			return m.openBrowserTab(*m.selectedEntry(), m.freeTab())
		}}
}

// Both parts of a tab follow the numbered shortcut's modal rules. Closing a
// background tab needs no connection to its session.
func (m *model) tabKey(target pointerTarget) (key, bool) {
	if target.tab < 1 || target.tab > len(m.rail.tabs) || m.rail.tabs[target.tab-1] != target.browser || m.quotaDetails.pending != nil {
		return key{}, false
	}
	shortcut := "alt+" + strconv.Itoa(target.tab)
	for _, entry := range m.keys() {
		if slices.Contains(entry.keys, shortcut) {
			if target.kind == pointerCloseTab {
				if m.rail.waitingReader != nil || m.rail.visit != nil && !m.rail.visit.presented {
					return key{}, false
				}
				return key{act: func(m *model) tea.Cmd {
					if m.managed == nil && m.fold.kind == foldKeys {
						m.fold = fold{}
					}
					return m.closeTab(target.tab)
				}}, true
			}
			return entry, true
		}
	}
	return key{}, false
}

func localRowGuard(action string) func(*model) string {
	available := rowGuard(action)
	return func(m *model) string {
		if refusal := available(m); refusal != "" {
			return refusal
		}
		row := m.selectedRow()
		if row.Session.Connection != nil {
			return row.Session.Name + " on " + row.Label + " has a remote connection; nothing was sent. use n to choose a machine."
		}
		return ""
	}
}

func (m *model) interruption() fold {
	row := m.selectedRow()
	return fold{
		kind: foldConfirm, request: fleetclient.Request{Operation: "stop", Ref: row.Session.Ref.Reference},
		name: row.Session.Name, machine: row.Label,
	}
}

const attachSize = "enlarge to attach"

func (m *model) attachRefusal() string {
	if !m.stageFits() {
		return attachSize
	}
	return ""
}

func (m *model) nextQueued(direction int) *treeNode {
	var current *treeNode
	if r := m.selectedEntry(); r != nil && r.owner != nil {
		current = m.tree[r.key.ref.SessionRef()]
	}
	start := slices.Index(m.nodes, current)
	if start < 0 && direction < 0 {
		start = 0
	}
	for step := 1; step <= len(m.nodes); step++ {
		node := m.nodes[(start+len(m.nodes)+direction*step)%len(m.nodes)]
		if node.inView && node.queueRank >= 0 {
			return node
		}
	}
	return nil
}

func queuedGuard(direction int) func(*model) string {
	return func(m *model) string {
		if r := m.selectedEntry(); direction > 0 && r != nil && r.key.kind != browserDecision && r.attention.id != "" {
			return ""
		}
		if m.nextQueued(direction) == nil {
			return "no session in this view needs input"
		}
		return ""
	}
}

func (m *model) followBrowserDecision(key browserRowKey) tea.Cmd {
	node := m.tree[key.ref.SessionRef()]
	if node == nil || sessionBrowserRow(&node.row).key.actor != key.actor {
		m.fail(listingChanged)
		return nil
	}
	if !node.inView {
		m.endSearch()
		m.chooseView(selectedView{})
	}
	for p := node; p != nil; p = p.relatedParent {
		id := p.row.Session.Ref.SessionRef()
		m.expanded[id] = true
		delete(m.searchCollapsed, id)
	}
	m.revealTaskRequest(sessionBrowserRow(&node.row).key, key.epoch, key.id)
	m.rebuild()
	m.activationDisarmed = false
	if i := m.browserKeyIndex(key); i >= 0 {
		m.selectRow(i)
		return m.readBrowserWork(&node.row)
	}
	m.fail("the selected request changed")
	return m.readBrowserWork(&node.row)
}

func queuedMove(direction int) func(*model) tea.Cmd {
	return func(m *model) tea.Cmd {
		if r := m.selectedEntry(); direction > 0 && r != nil && r.key.kind != browserDecision && r.attention.id != "" {
			return m.followBrowserDecision(r.attention)
		}
		node := m.nextQueued(direction)
		if node == nil {
			return nil
		}
		if d := node.row.Session.TerminalStatus.Decision; d.Valid() {
			key := sessionBrowserRow(&node.row).key
			key.kind, key.epoch, key.id = browserDecision, d.Epoch, d.ID
			return m.followBrowserDecision(key)
		}
		m.activationDisarmed = false
		for p := node.relatedParent; p != nil; p = p.relatedParent {
			id := p.row.Session.Ref.SessionRef()
			m.expanded[id] = true
			delete(m.searchCollapsed, id)
		}
		m.rebuild()
		m.selectVisit(node.row.Session.Ref.Reference)
		return nil
	}
}

// A key press takes the first binding, including its refusal. Rank and
// visibility affect presentation only after that choice has been made.
func visibleBindings(entries []key) []key {
	claimed := make(map[string]bool)
	visible := entries[:0]
	for _, entry := range entries {
		first := ""
		for _, input := range entry.keys {
			if !claimed[input] && first == "" {
				first = input
			}
			claimed[input] = true
		}
		if first == "" || entry.show == "" {
			continue
		}
		if first != entry.keys[0] {
			entry.show = first
		}
		visible = append(visible, entry)
	}
	return visible
}

func (m *model) keyHints(width int) line {
	if m.rail.state.StageKeys {
		return appendHint(nil, key{show: "ctrl+] then d", label: "return to sessions"})
	}
	entries := visibleBindings(m.keys())
	slices.SortStableFunc(entries, func(a, b key) int { return a.rank - b.rank })
	var kept []key
	reserved := 0
	for _, entry := range entries {
		if entry.keep && entry.refusal(m) == "" {
			kept = append(kept, entry)
			reserved += ansi.StringWidth(entry.show+" "+entry.label) + 2
		}
	}
	for len(kept) > 0 && reserved-2 > width {
		reserved -= ansi.StringWidth(kept[0].show+" "+kept[0].label) + 2
		kept = kept[1:]
	}
	width -= reserved
	var hints line
	for _, entry := range entries {
		cells := ansi.StringWidth(entry.show + " " + entry.label)
		if entry.rank != 0 && cells <= width && entry.refusal(m) == "" {
			hints = appendHint(hints, entry)
			width -= cells + 2
		}
	}
	for _, entry := range kept {
		hints = appendHint(hints, entry)
	}
	return hints
}

func appendHint(hints line, entry key) line {
	if len(hints) != 0 {
		hints = append(hints, span{text: "  "})
	}
	return append(hints, span{text: entry.show, bold: true}, span{text: " " + entry.label, role: quietRole})
}

func (m *model) keyMap(width, capacity int) []line {
	entries := visibleBindings(append(m.tableKeys(), m.visitKeys()...))
	entrySpan := func(entry key) span {
		role := inkRole
		if entry.refusal(m) != "" {
			role = quietRole
		}
		return span{text: entry.show + " " + entry.label, role: role}
	}
	var legend []line
	var signs line
	used := 0
	for _, entry := range []struct {
		sign  api.StatusSign
		label string
	}{
		{api.SignRequest, " request"}, {api.SignError, " error"}, {api.SignReady, " ready"},
		{api.SignWorking, " working"}, {api.SignIdle, " idle"}, {api.SignUnknown, " unknown"},
		{api.SignTerminal, " terminal"}, {"", ": work continues"},
	} {
		sign := span{text: "underlined", role: quietRole, under: ansi.UnderlineDouble, underRole: frostRole}
		if entry.sign != "" {
			sign = signSpan(entry.sign)
		}
		cells := ansi.StringWidth(sign.text + entry.label)
		if used > 0 && used+2+cells > width {
			legend = append(legend, signs)
			signs, used = nil, 0
		}
		if used > 0 {
			signs = append(signs, span{text: "  "})
			used += 2
		}
		signs = append(signs, sign, span{text: entry.label, role: quietRole})
		used += cells
	}
	legend = append(legend, signs)
	note := m.ground.note
	if note == "" {
		note = "colours: reading the terminal's own."
	}
	lines := []line{{{text: "keys", bold: true}}}
	// counts[i] is how many keys keyLines[i] lists.
	var keyLines []line
	var counts []int
	if width < 72 {
		for _, entry := range entries {
			keyLines, counts = append(keyLines, line{entrySpan(entry)}), append(counts, 1)
		}
	} else {
		groups := []string{"session", "create", "browser"}
		columns := make([][]span, len(groups))
		columnWidth := width / len(groups)
		for index, group := range groups {
			columns[index] = append(columns[index], span{text: group, bold: true})
		}
		rows := 0
		for _, entry := range entries {
			col := slices.Index(groups, entry.group)
			columns[col] = append(columns[col], entrySpan(entry))
			rows = max(rows, len(columns[col]))
		}
		for row := 0; row < rows; row++ {
			var keyRow line
			count := 0
			for _, col := range columns {
				if row >= len(col) {
					keyRow = append(keyRow, span{text: strings.Repeat(" ", columnWidth)})
					continue
				}
				part := col[row]
				part.text = cell(part.text, columnWidth)
				keyRow = append(keyRow, part)
				if row > 0 {
					count++
				}
			}
			keyLines, counts = append(keyLines, keyRow), append(counts, count)
		}
	}
	// The legend and note give way first; the cut line counts only keys.
	if len(keyLines) >= capacity {
		shown := max(0, capacity-2)
		hidden := 0
		for _, count := range counts[shown:] {
			hidden += count
		}
		return append(append(lines, keyLines[:shown]...), line{{text: "… " + strconv.Itoa(hidden) + " more keys", role: quietRole}})
	}
	if width >= 72 {
		// In three columns the legend leaves one line for the note.
		legend = legend[:min(len(legend), max(0, capacity-len(lines)-len(keyLines)-1))]
	}
	return slices.Concat(lines, keyLines, legend, []line{{{text: note, role: quietRole}}})
}

func (m *model) rowAttachable(row fleetclient.Row) bool {
	return row.Available || m.hostChecking(row)
}

func (m *model) rowRefusal(row fleetclient.Row, action string) string {
	reason := m.rowUnavailability(row)
	return row.Session.Name + " on " + row.Label + " is " + reason + "; " + action + " is disabled."
}

func (m *model) rowUnavailability(row fleetclient.Row) string {
	if m.hostChecking(row) {
		return "being checked"
	}
	return "unavailable"
}
