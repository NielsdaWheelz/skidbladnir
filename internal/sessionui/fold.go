package sessionui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

type foldKind uint8

const (
	foldNone foldKind = iota
	foldConfirm
	foldBranch
	foldParent
	foldRename
	foldGroup
	foldDraft
	foldConversations
	foldTerminal
	foldLiveActions
	foldKeys
	foldDetails
	foldQuota
	foldUsageHistory
)

type fold struct {
	kind          foldKind
	request       fleetclient.Request
	name, machine string
	seeded        bool
	branch        *branchDialog
	usageHistory  *usageHistoryView
	conversations *conversationPicker
	browser       browserRowKey
	actionIndex   int
	lost          *lostDraft
}

func (f fold) savedConversationPicker() bool {
	return f.kind == foldConversations && f.conversations != nil && f.conversations.worktrees == nil
}

func (f fold) metadata() bool {
	return f.kind == foldRename || f.kind == foldGroup
}

// A lost opening never acquires the successor row, even if its subject returns.
func (m *model) reconcileRowLoss(lostMachine string) {
	if d := m.fold.branch; d != nil && d.source != (browserRowKey{}) {
		row := m.rowForReference(d.request.Ref)
		if row == nil || sessionBrowserRow(row).key != d.source {
			m.leaveClose()
		}
	}
	if lostMachine != "" {
		switch m.fold.kind {
		case foldConfirm:
			m.fail(m.fold.name + " on " + m.fold.machine + " is no longer listed · interrupt not sent")
			m.fold = fold{}
			m.activationDisarmed = true
		case foldRename, foldGroup, foldParent:
			if m.fold.lost == nil {
				m.captureLostDraft()
			}
		case foldDraft:
			m.fold.seeded = false
		case foldConversations:
			m.fold.conversations.draft.seeded = false
		}
	}
	if editor := m.metadata; editor != nil && m.parkedWrite == nil && !m.fold.metadata() && m.rowForReference(editor.request.Ref) == nil {
		if editor.checking {
			m.retainDraft(editor.lostDraft())
		} else {
			m.metadata = nil
		}
	}
}

func (f fold) capacity(body int) int {
	if f.kind == foldQuota || f.kind == foldUsageHistory {
		return body
	}
	if f.foot() {
		return body * 11 / 20
	}
	if body < 2 {
		return 0
	}
	return max(1, min(16, (body-1)/2))
}

func (m *model) foldRoom(f fold) string {
	chrome := m.chrome()
	width := max(0, chrome.rowWidth-rowNameStart)
	capacity := f.capacity(chrome.body)
	subject := f.name + " on " + f.machine
	var count, cells int
	var action string
	switch f.kind {
	case foldConfirm:
		return "" // The status row owns confirmation fit, including after resize.
	case foldParent:
		count, cells, action = 2, 12, "to edit parent of "+subject
	case foldRename:
		count, cells, action = 1, len("name  ")+8, "to rename "+subject
	case foldGroup:
		count, cells, action = 2, len("group  ")+16, "to change the group of "+subject
	case foldDraft:
		count, cells, action = formCreate, len("directory  ")+8, "for the new session draft"
		if !f.seeded {
			count++
		}
	case foldConversations:
		count, cells, action = 3, len("saved conversations"), "for saved conversations"
	case foldTerminal:
		count, cells, action = 5, len("directory  ")+8, "for the terminal chooser"
	case foldLiveActions:
		count, cells, action = 2, len("row actions"), "to choose a row action"
	default:
		panic("size predicate without an effect")
	}
	if count <= capacity && cells <= width {
		return ""
	}
	return "window too small " + action + "; nothing was sent."
}

func (m *model) confirmRefusal() string {
	f := m.fold
	current := m.rowForReference(f.request.Ref)
	if current == nil {
		return "the selected session changed"
	}
	if !current.Available {
		return f.name + " on " + f.machine + " is " + m.rowUnavailability(*current) + "; nothing was sent."
	}
	if !m.statusCanConfirm() {
		return "enlarge to confirm"
	}
	return ""
}

func (f *frame) composeInline(cursor int, lines []line) {
	if len(lines) == 0 {
		return
	}
	anchor := 0
	for _, row := range f.rows {
		if row.index == cursor {
			anchor = row.line
			break
		}
	}
	above := anchor+len(lines) >= f.body
	f.foldAt, f.fold = anchor+1, lines
	if above {
		f.foldAt = anchor - len(lines)
	}
	visible := f.rows[:0]
	for _, row := range f.rows {
		switch {
		case above && row.line <= anchor:
			if row.line != anchor {
				row.line -= len(lines)
			}
			if row.heading >= 0 {
				row.heading -= len(lines)
			}
		case !above && row.line > anchor:
			row.line += len(lines)
			if row.heading >= 0 {
				row.heading += len(lines)
			}
		}
		if row.line >= 0 && row.line < f.body {
			visible = append(visible, row)
		}
	}
	f.rows = visible
}

func (f fold) foot() bool {
	return f.kind == foldUsageHistory || f.kind == foldQuota || f.kind == foldBranch || f.kind == foldDetails || f.kind == foldTerminal || f.kind == foldLiveActions || f.kind == foldKeys || f.kind == foldConversations || f.kind == foldDraft && !f.seeded
}

func (f *frame) composeFoot(lines []line) {
	if len(lines) == 0 {
		return
	}
	f.foldAt, f.fold = f.body-len(lines), lines
	if covered := slices.IndexFunc(f.rows, func(row tablePlacement) bool { return row.line >= f.foldAt }); covered >= 0 {
		f.rows = f.rows[:covered]
	}
}

// A text window styles only the visible physical rows of a detail document.
type textWindow struct {
	rows []string
	room int
}

func (w textWindow) last() int { return max(0, len(w.rows)-w.room) }

func (w textWindow) appendTo(header []line, offset int) []line {
	at := min(offset, w.last())
	for _, text := range w.rows[at:min(len(w.rows), at+w.room)] {
		header = append(header, line{{text: text}})
	}
	return header
}

func (m *model) formCondition() statusCondition {
	problem := func(text string) statusCondition {
		if text == "" {
			return nil
		}
		return statusIssue{kind: "form", source: "browser", text: text}
	}
	switch m.fold.kind {
	case foldConversations:
		p := m.fold.conversations
		if p.worktrees != nil {
			if cmds := p.layoutCommands; cmds != nil {
				return problem(cmp.Or(cmds.problem, cmds.layout.Problem))
			}
			if attempt := m.worktreeRemoval; attempt != nil && !attempt.running {
				return problem("worktree removal unconfirmed · " + attempt.input.Root)
			}
			return problem(cmp.Or(m.conversationScopeProblem(), p.problem))
		}
		if h := p.history; h != nil {
			if reason := m.savedScopeProblem(p.scope); reason != "" {
				return problem("saved history unavailable · " + reason)
			}
			if h.file != nil {
				return problem(h.file.problem)
			}
			return problem(h.problem)
		}
		if v := p.lifecycle; v != nil {
			return problem(v.problemText())
		}
		if p.bulk && m.triage.problem != "" {
			return problem(m.triage.problem)
		}
		if v := p.changes; v != nil && v.problem != "" {
			return problem(v.problem)
		}
		if r := p.changeResult; r != nil && r.failed && !r.terminal {
			return problem(savedChangeLabel(r.change) + " · " + r.status)
		}
		return problem(p.problem)
	case foldDraft:
		v := m.form.defaults
		if v != nil && v.editor != nil {
			if v.problem != "" {
				return problem(v.problem)
			}
			return nil
		}
		if p := m.form.send; p != nil && p.open {
			if p.preview != nil {
				return problem(p.preview.problem)
			}
			if p.waiting || p.plainPaste {
				return nil
			}
			return problem(p.notice)
		}
		if m.field == formDirectory && m.searchState == directorySearchFailed {
			return problem(m.searchProblem)
		}
		if v != nil {
			return problem(v.problem)
		}
	case foldUsageHistory:
		if v := m.fold.usageHistory; v.priceScreen == "edit" && v.draft != nil {
			return problem(v.draft.error)
		}
	}
	return nil
}

func (m *model) foldLines(capacity, columns int) []line {
	if capacity == 0 {
		return nil
	}
	width := max(0, columns-rowNameStart)
	var lines []line
	background := m.ground.raise
	switch {
	case m.fold.lost != nil:
		d := m.fold.lost
		lines = append(lines, line{{text: d.field + "  "}, {text: trimField(d.copyText(), max(0, width-len(d.field)-3), true), bold: true}})
		for _, s := range wrapped(d.name+" on "+d.host+" is no longer listed · "+d.verdict(m), width) {
			lines = append(lines, line{{text: s, role: quietRole}})
		}
		if d.field == "parent" && d.text != "" {
			for _, s := range wrapped("selected parent  "+d.selectedLabel, width) {
				lines = append(lines, line{{text: s, role: quietRole}})
			}
		}
	case m.fold.kind == foldDetails:
		lines = m.historyWindow(capacity, width).appendTo(nil, m.detailOffset)
	case m.fold.kind == foldUsageHistory:
		v := m.fold.usageHistory
		header, window := v.window(capacity, width)
		lines = window.appendTo(header, v.offset)
		for len(lines) < capacity {
			lines = append(lines, nil)
		}
	case m.fold.kind == foldQuota:
		header, window := m.quotaWindow(capacity, width)
		lines = window.appendTo(header, m.quotaDetails.offset)
	case m.fold.kind == foldBranch:
		lines = m.fold.branch.lines(capacity, width)
	case m.fold.kind == foldConfirm:
		return nil
	case m.fold.kind == foldParent:
		lines = m.parentLines(width)
	case m.fold.metadata():
		editor := m.metadata
		draft := displaytext.SingleLine(m.metadataDraftDisplay())
		editing := !m.busy && !editor.checking && !editor.saveFocused
		if m.fold.kind == foldRename {
			value := trimField(draft, width-6, editing)
			lines = append(lines, line{{text: "name  ", role: quietRole}, {text: value, bold: editing}})
		} else {
			draft = trimField(draft, (width-7)/2, editing)
			lines = append(lines, line{{text: "group  ", role: quietRole}, {text: draft, bold: editing}})
			preview, pickerRole := m.groupCandidate(editor.draft, &editor.selection, width-ansi.StringWidth(draft)-9)
			if !editing {
				pickerRole = quietRole
			}
			lines[0] = append(lines[0], span{text: "  " + preview, role: pickerRole})
			_, verdict, _ := m.metadataRequest(false)
			lines = append(lines, line{{text: "save", bold: !m.busy && !editor.checking && editor.saveFocused}, {text: "  " + verdict, role: quietRole}})
			if editor.saveFocused && capacity == 1 {
				lines = lines[1:]
			}
		}
	case m.fold.kind == foldDraft:
		background = m.ground.forge
		lines = m.draftLines(capacity, width)
	case m.fold.kind == foldConversations:
		background = m.ground.forge
		lines = m.conversationLines(capacity, width)
	case m.fold.kind == foldLiveActions:
		lines = m.liveActionLines(capacity)
	case m.fold.kind == foldTerminal:
		lines = []line{
			{{text: "new terminal", bold: true}},
			{{text: "machine  ", role: quietRole}, {text: "‹ " + m.form.machine.Label + " ›", role: goldRole, bold: true}},
			{{text: "directory  ", role: quietRole}, {text: "~"}},
			{{text: "group      ", role: quietRole}, {text: cmp.Or(m.form.group, "—")}},
			{{text: "parent     ", role: quietRole}, {text: "—"}},
		}
		if _, refusal, _ := m.draftRequest(); refusal != "" {
			lines = append(lines, line{{text: refusal, role: quietRole}})
		}
	case m.fold.kind == foldKeys:
		lines = m.keyMap(width, capacity)
	}
	lines = lines[:min(capacity, len(lines))]
	for index := range lines {
		room := width
		for part := range lines[index] {
			item := &lines[index][part]
			item.text = ansi.Truncate(displaytext.SingleLine(item.text), max(0, room), "…")
			room -= ansi.StringWidth(item.text)
		}
		if columns == 0 {
			lines[index] = nil
			continue
		}
		spine := line{{text: "▌", role: goldRole}, {text: strings.Repeat(" ", min(rowNameStart-1, columns-1))}}
		if m.fold.savedConversationPicker() || m.fold.kind == foldUsageHistory {
			spine[0] = span{text: " "}
		}
		lines[index] = append(spine, lines[index]...).filled(background, columns)
	}
	return lines
}

func trimField(text string, room int, focused bool) string {
	if room <= 0 {
		return ""
	}
	if !focused {
		return ansi.Truncate(text, room, "…")
	}
	if cells := ansi.StringWidth(text); cells > room {
		return "…" + tail(text, room-1)
	}
	return text
}

func (m *model) metadataDraftDisplay() string {
	if m.fold.kind == foldGroup {
		return groupDraftDisplay(m.metadata.draft)
	}
	return sessionNameDraftDisplay(m.metadata.draft)
}

func sessionNameDraftDisplay(draft string) string {
	if !fleetclient.ValidSessionName(draft) {
		return strconv.QuoteToASCII(draft)
	}
	return draft
}

// candidate draws a choice as its field will read after tab, within width: both
// marks kept and the label's tail inside them.
func candidate(label string, width int) string {
	return "‹ " + trimField(cmp.Or(displaytext.SingleLine(label), "—"), width-4, true) + " ›"
}

// groupCandidate is the selected group as a gold candidate, or a quiet status.
func (m *model) groupCandidate(draft string, selection *groupSelection, width int) (string, role) {
	if choice, _, selected := selection.current(m.groupChoices(draft)); selected {
		return candidate(choice.label.String(), width), goldRole
	}
	return "no choice selected", quietRole
}

func sessionFormField(name, value string, width int, focused, choice, keepTail bool) line {
	value = cmp.Or(displaytext.SingleLine(value), "—")
	nameWidth := ansi.StringWidth(name)
	labelWidth := max(9, nameWidth+1)
	name += strings.Repeat(" ", labelWidth-nameWidth)
	room := width - labelWidth - 2
	label, role := name+"  ", inkRole
	if choice {
		// Leave the same room for the value whether or not its arrows show.
		value = ansi.Truncate(value, room-2, "…")
		if focused {
			label, value, role = name, "‹ "+value+" ›", goldRole
		}
	} else if keepTail {
		value = trimField(value, room, true)
	}
	return line{{text: label, role: quietRole}, {text: value, role: role, bold: focused}}
}

func (m *model) draftLines(capacity, width int) []line {
	if trust := m.form.trust; trust != nil {
		if trust.view == nil {
			return []line{{{text: "checking the selected workspace…"}}}
		}
		details := trust.view.lines(m.form.machine.Label, "enter "+m.draftCreateLabel(), width, capacity, &m.form.trustOffset)
		var result []line
		for _, text := range details {
			result = append(result, line{{text: text}})
		}
		return result
	}
	if v := m.form.defaults; v != nil && v.editor != nil {
		return m.newThreadEditorLines(width)
	}
	if p := m.form.send; p != nil && p.open {
		return m.initialPromptLines(capacity, width)
	}
	var title []line
	if !m.fold.seeded {
		title = []line{{{text: "new session", bold: true}}}
		capacity--
	}
	nameDraft := m.form.name
	if nameDraft != "" {
		nameDraft = sessionNameDraftDisplay(nameDraft)
	}
	names := [...]string{"profile", "interface", "machine", "name", "directory", "group", "parent", "extra dirs"}
	if m.form.newWorktree {
		names[formPaths] = "repos"
	}
	values := [...]string{m.draftProfileLabel(), string(m.form.launch.mode), m.form.machine.Label, nameDraft, cmp.Or(m.form.directory, "~"), groupDraftDisplay(m.form.group), m.form.parentQuery, strings.Join(m.form.activePaths().selected(), " · ")}
	room := width - 11
	lines := make([]line, 0, formCreate+2)
	note := ""
	noteRole := quietRole
	focus := 0
	for field, name := range names {
		if !m.showsDraftField(field) {
			continue
		}
		value := cmp.Or(displaytext.SingleLine(values[field]), "—")
		focused := m.field == field
		if focused {
			focus = len(lines)
		}
		switch field {
		case formProfile:
			if values[field] == "" {
				value = "choose a profile"
			}
			if selected := m.form.retained; selected != nil {
				note = retainedLabel(selected.row)
			}
			// The 28-column drawer leaves 23 cells inside the fold. Compact
			// the padding before clipping away an account's distinguishing suffix.
			if ansi.StringWidth(value) > width-13 {
				label, shown, r := "profile ", trimField(value, width-8, true), inkRole
				if focused {
					label, shown, r = "profile", "‹"+trimField(value, width-9, true)+"›", goldRole
				}
				lines = append(lines, line{{text: label, role: quietRole}, {text: shown, role: r, bold: focused}})
				continue
			}
		case formInterface:
			profile := m.draftProfile()
			if m.form.launch.mode == "" {
				var choices []string
				for _, mode := range interfaceChoices(profile) {
					choices = append(choices, string(mode))
				}
				if len(choices) > 0 {
					value = "choose " + strings.Join(choices, " or ")
				} else if profile.Key != "" {
					value = "unavailable"
				}
			}
			if options := m.form.options; options != nil {
				if options.matches(m.form.machine.Handle, m.newThreadCWD(), m.form.launch) {
					note = strings.Join([]string{cmp.Or(options.Model, "provider model"), cmp.Or(options.Effort, "provider effort")}, " · ")
				} else {
					note = "settings changed · ctrl-e to review"
				}
			}
			if profile.Provider == "Antigravity" && m.form.launch.mode == api.LaunchManaged {
				value += " · active login"
			}
			if peer := m.draftPeer(); peer != nil && !peer.OK && profile.Key != "" {
				value += " · stale"
			}
			if reason := profileUnavailable(profile); focused && note == "" && reason != "" {
				note = reason
			}
		case formMachine:
			if peer := m.draftPeer(); peer != nil && !peer.OK {
				if peer.ObservedAt.IsZero() {
					value += " · unavailable"
				} else {
					value += " · stale"
				}
			}
		case formPaths:
			if !m.form.newWorktree && m.form.trustedExtraDirs.account != "" && m.form.trustedExtraDirs == m.draftPathsScope() {
				value += " · trust for this launch"
			}
		case formName:
			if focused && m.form.name == "" {
				note = "—: follows the title"
			}
		case formDirectory:
			if m.form.scratch {
				value = "No project · new scratch folder"
			}
			if m.form.newWorktree {
				value += " · new worktree"
			}
			if focused {
				note = m.directoryStatus()
				if choice, _, selected := m.directorySelection.current(m.searchDirectories); selected {
					preview := candidate(choice, width)
					if note != "" {
						preview += "  " + note
					}
					note, noteRole = preview, goldRole
				}
			}
		case formGroup:
			if focused {
				note, noteRole = m.groupCandidate(m.form.group, &m.groupSelection, width)
			}
		case formParent:
			// An accepted parent reads name on host, or the name alone where that
			// does not fit; the note keeps both.
			if id := m.form.parent; id != nil && m.form.parentQuery == "" {
				if row := m.parentRow(*id); row == nil {
					value = "selected parent unavailable"
				} else {
					value = displaytext.SingleLine(row.Session.Name + " on " + row.Label)
					if ansi.StringWidth(value) > room {
						value = ansi.Truncate(displaytext.SingleLine(row.Session.Name), room, "…")
					}
				}
			}
			if focused {
				switch choice := m.parentSelection.choice; {
				case choice == nil:
					note = "no matching sessions"
				case *choice == (api.SessionRef{}):
					note, noteRole = candidate("", width), goldRole
				default:
					if row := m.parentRow(*choice); row == nil {
						note = "selected parent unavailable"
					} else {
						note, noteRole = candidate(target(row.Session.Name, row.Label, width-4), width), goldRole
					}
				}
			}
		}
		lines = append(lines, sessionFormField(name, value, width, focused, field == formMachine || field == formProfile || field == formInterface, field >= formName))
	}
	button := m.draftCreateLabel()
	if m.form.launch.mode == api.LaunchManaged && m.form.send.hasDraft() {
		button = "create and send"
	}
	if m.form.agentLaunch != "" {
		button = "check launch"
	}
	if m.field == formCreate {
		focus = len(lines)
	}
	lines = append(lines, line{{text: button, bold: m.field == formCreate}})
	if !m.busy && m.field == formCreate && m.status.result() == nil {
		_, note, _ = m.draftRequest()
	}
	// A note may use spare space but cannot displace a field when all fit.
	if note != "" && note != m.searchProblem && len(lines) != capacity {
		lines = append(lines, line{{text: note, role: noteRole}})
		if m.field == formCreate && capacity > 1 {
			focus++
		}
	}
	if capacity <= 0 {
		return title
	}
	start := max(0, focus-capacity+1)
	return append(title, lines[start:min(len(lines), start+capacity)]...)
}
