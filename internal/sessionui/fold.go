package sessionui

import (
	"cmp"
	"slices"
	"strings"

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
	foldLiveActions
	foldKeys
	foldDetails
	foldUsage
)

type fold struct {
	kind          foldKind
	request       fleetclient.Request
	name, machine string
	seeded        bool
	branch        *branchDialog
	usage         usagePage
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

func (f fold) inline() bool {
	return f.lost == nil && (f.metadata() || f.kind == foldParent || f.kind == foldDraft && f.seeded)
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
	if f.kind == foldUsage {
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
	chrome := m.chromeFor(f)
	width := max(0, chrome.rowWidth-rowNameStart)
	capacity := f.capacity(chrome.body)
	subject := f.name + " on " + f.machine
	var count, cells int
	var action string
	switch f.kind {
	case foldParent:
		count, cells, action = 2, 12, "to edit parent of "+subject
	case foldRename:
		count, cells, action = 1, len("name  ")+8, "to rename "+subject
	case foldGroup:
		count, cells, action = 2, len("group  ")+16, "to change the group of "+subject
	case foldDraft:
		count, cells, action = 6, 19, "for the new session draft"
	case foldConversations:
		count, cells, action = 3, len("saved conversations"), "for saved conversations"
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
	return f.kind == foldUsage || f.kind == foldBranch || f.kind == foldDetails || f.kind == foldLiveActions || f.kind == foldKeys || f.kind == foldConversations || f.kind == foldDraft && !f.seeded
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
		if v := m.form.defaults; v != nil {
			return problem(v.problem)
		}
		if f := m.form.createForm; m.form.refusal != "" && f.filter.text() != "" {
			w := m.createWorld()
			if _, ok := f.chosen(w, f.candidates(w)); ok {
				return nil
			}
			return problem(f.choiceProblem())
		}
		return problem(m.form.refusal)
	case foldUsage:
		if v := m.pageSpend(); v != nil {
			if editing, ok := v.price.(priceEditing); ok {
				return problem(editing.draft.error)
			}
		}
	}
	return nil
}

func (m *model) foldLines(dialog fold, capacity, columns int) []line {
	if capacity == 0 {
		return nil
	}
	width := max(0, columns-rowNameStart)
	var lines []line
	var raised []bool
	background := m.ground.raise
	switch {
	case dialog.lost != nil:
		d := dialog.lost
		room := max(0, width-len(d.field)-2)
		row := line{{text: d.field + "  "}}
		if fields := d.draft.paint(room, 1, true, nil); len(fields) > 0 {
			row = append(row, fields[0]...)
		}
		if d.draft.text() == "" && d.field == "parent" {
			row = append(row, span{text: trimField(d.selectedLabel, room, true), role: quietRole})
		}
		lines = append(lines, row)
		for _, s := range wrapped(d.name+" on "+d.host+" is no longer listed · "+d.verdict(m), width) {
			lines = append(lines, line{{text: s, role: quietRole}})
		}
		if d.field == "parent" && d.draft.text() != "" {
			for _, s := range wrapped("selected parent  "+d.selectedLabel, width) {
				lines = append(lines, line{{text: s, role: quietRole}})
			}
		}
	case dialog.kind == foldDetails:
		window := m.historyWindow(capacity, width)
		at := min(m.detailOffset, window.last())
		for _, text := range window.rows[at:min(len(window.rows), at+window.room)] {
			lines = append(lines, line{{text: text}})
		}
	case dialog.kind == foldUsage:
		// The page draws on the ground; only the cursor's block is raised.
		background = nil
		lines, raised = m.usageLines(capacity, width)
		for len(lines) < capacity {
			lines = append(lines, nil)
		}
	case dialog.kind == foldBranch, dialog.kind == foldConfirm:
		return nil
	case dialog.kind == foldParent:
		lines = m.parentLines(width)
	case dialog.metadata():
		editor := m.metadata
		editing := !m.busy && !editor.checking && !editor.saveFocused
		label, room := "name  ", width-6
		var focus func() bool
		if dialog.kind == foldGroup {
			label, room = "group  ", (width-7)/2
			if !m.busy && !editor.checking {
				focus = func() bool { editor.saveFocused = false; return true }
			}
		}
		row := line{{text: label, role: quietRole}}
		if fields := editor.draft.paint(room, 1, editing, focus); len(fields) > 0 {
			for _, part := range fields[0] {
				part.bold = editing
				row = append(row, part)
			}
		}
		lines = append(lines, row)
		if dialog.kind == foldRename {
			break
		}
		preview, pickerRole := m.groupCandidate(editor.draft.text(), &editor.selection, width-row.width()-2)
		if !editing {
			pickerRole = quietRole
		}
		lines[0] = append(row, span{text: "  " + preview, role: pickerRole})
		_, verdict, _ := m.metadataRequest(false)
		lines = append(lines, line{{text: "save", bold: !m.busy && !editor.checking && editor.saveFocused}, {text: "  " + verdict, role: quietRole}})
		if editor.saveFocused && capacity == 1 {
			lines = lines[1:]
		}
	case dialog.kind == foldDraft:
		background = m.ground.forge
		lines = m.createLines(capacity, width)
	case dialog.kind == foldConversations:
		background = m.ground.forge
		lines = m.conversationLines(capacity, width)
	case dialog.kind == foldLiveActions:
		lines = m.liveActionLines(capacity)
	case dialog.kind == foldKeys:
		lines = m.keyMap(width, capacity)
	}
	lines = lines[:min(capacity, len(lines))]
	for index := range lines {
		room := width
		for part := range lines[index] {
			item := &lines[index][part]
			if !item.fieldText {
				item.text = ansi.Truncate(displaytext.SingleLine(item.text), max(0, room), "…")
			}
			room -= ansi.StringWidth(item.text)
		}
		if columns == 0 {
			lines[index] = nil
			continue
		}
		spine := line{{text: "▌", role: goldRole}, {text: strings.Repeat(" ", min(rowNameStart-1, columns-1))}}
		fill := background
		switch {
		case index < len(raised) && raised[index]:
			fill = m.ground.raise
		case dialog.savedConversationPicker() || dialog.kind == foldUsage:
			spine[0] = span{text: " "}
		}
		lines[index] = append(spine, lines[index]...).filled(fill, columns)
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

func (m *model) createLines(capacity, width int) []line {
	if trust := m.form.trust; trust != nil {
		if trust.view == nil {
			return []line{{{text: "checking the selected workspace…"}}}
		}
		details := trust.view.lines(m.form.machine.Label, m.profileIdentity(m.form.machine.Handle, trust.view.Target.Provider, trust.view.Target.Profile), "enter "+m.draftCreateLabel(), width, capacity, &m.form.trustOffset)
		var result []line
		for _, text := range details {
			result = append(result, line{{text: text}})
		}
		return result
	}
	if v := m.form.defaults; v != nil && v.editor != nil {
		rows := m.newThreadEditorLines(width)
		for y, row := range rows[min(capacity, len(rows)):] {
			if slices.ContainsFunc(row, func(part span) bool { return part.field != nil && part.field.caret >= 0 }) {
				end := capacity + y + 1
				return rows[end-capacity : end]
			}
		}
		return rows
	}
	if f := m.form.submission; f != nil {
		return []line{{{text: "launch on " + f.receipt.Host}}, {{text: displaytext.SingleLine(f.receipt.Echo.CWD)}}, {{text: cmp.Or(f.pending, "checking launch…")}}}
	}
	return paintCreate(&m.form.createForm, m.createWorld(), width, m.form.refusal, m.form.retained)
}
