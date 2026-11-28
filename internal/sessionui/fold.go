package sessionui

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

type foldKind uint8

const (
	foldNone foldKind = iota
	foldOpen
	foldConfirm
	foldBranch
	foldRename
	foldGroup
	foldDraft
	foldTerminal
	foldKeys
)

type fold struct {
	kind          foldKind
	request       fleetclient.Request
	name, machine string
	seeded        bool
	branch        *branchDialog
	loss          string
}

func (f fold) metadata() bool {
	return f.kind == foldRename || f.kind == foldGroup
}

// A disabled prompt keeps its first loss, even if the target reappears.
func (m *model) reconcileRowLoss(lostMachine string) {
	if lostMachine != "" {
		switch m.fold.kind {
		case foldOpen:
			m.fold = fold{}
		case foldConfirm, foldRename, foldGroup:
			if m.fold.loss == "" {
				m.fold.loss = "session no longer listed"
				if m.peerIndex(lostMachine) < 0 {
					m.fold.loss = "machine removed from fleet"
				}
			}
		case foldDraft:
			m.fold.seeded = false
		}
	}
	if m.fold.metadata() {
		if m.fold.loss != "" {
			m.metadata.checking = false
		}
		return
	}
	if editor := m.metadata; editor != nil && m.rowForReference(editor.request.Ref) == nil {
		m.metadata = nil
	}
}

func (f fold) confirmationText() (question, effect string) {
	return attention.SingleLine("interrupt " + f.name + " on " + f.machine + "?"),
		"send one interrupt to the selected pane; retain this session. stopping is unconfirmed."
}

func (f fold) capacity(body int) int {
	if f.foot() {
		return body * 11 / 20
	}
	if body < 2 {
		return 0
	}
	if f.kind == foldOpen {
		return max(1, (body-1)/2)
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
		question, effect := f.confirmationText()
		questionLines, effectLines := wrapped(question, width), wrapped(effect, width)
		count = len(questionLines) + len(effectLines)
		for _, lines := range [...][]string{questionLines, effectLines} {
			for _, part := range lines {
				cells = max(cells, ansi.StringWidth(part))
			}
		}
		action = "to confirm interruption of " + subject
	case foldRename:
		count, cells, action = 1, len("name  ")+8, "to rename "+subject
	case foldGroup:
		count, cells, action = 2, len("group  ")+16, "to change the group of "+subject
	case foldDraft:
		count, cells, action = formCreate+1, len("directory  ")+8, "for the new session draft"
		if !f.seeded {
			count++
		}
	case foldTerminal:
		count, cells, action = 5, len("directory  ")+8, "for the terminal chooser"
	default:
		panic("size predicate without an effect")
	}
	if count <= capacity && cells <= width {
		return ""
	}
	return "window too small " + action + "; nothing was sent."
}

func (m *model) openKeys() []key {
	entries := []key{
		{keys: []string{"r"}, show: "r", label: "rename", rank: 5,
			can: editGuard(foldRename, "rename"), act: func(m *model) tea.Cmd { m.openMetadata("rename"); return nil }},
		{keys: []string{"g"}, show: "g", label: "group", rank: 6,
			can: editGuard(foldGroup, "group"), act: func(m *model) tea.Cmd { m.openMetadata("group"); return nil }},
		{keys: []string{"space", " "}, show: "space", label: "fold", keep: true,
			act: (*model).toggleInfo},
		{keys: []string{"esc", "q"}, show: "esc", label: "close info", act: func(m *model) tea.Cmd { m.fold = fold{}; return nil }},
	}
	if row := m.selectedRow(); row != nil && row.Session.Parent != nil {
		entries = append(entries, key{keys: []string{"p"}, show: "p", label: "make top-level", rank: 1, can: rowGuard("make top-level", false),
			act: func(m *model) tea.Cmd {
				row := m.selectedRow()
				return m.execute(fleetclient.Request{Operation: "promote", Ref: row.Session.Ref.Reference, Parent: row.Session.Parent}, row.Session.Name+" on "+row.Label)
			}})
	}
	for _, entry := range m.tableKeys() {
		switch entry.keys[0] {
		case "enter", "shift+tab", "u":
		case "tab":
			entry.rank = 2
		case "ctrl+r":
			entry.rank = 4
		case "x":
			entry.rank = 7
		case "s":
			entry.rank = 8
		case "up", "down", "left", "right":
			act := entry.act
			entry.act = func(m *model) tea.Cmd {
				m.fold = fold{}
				return act(m)
			}
		default:
			continue
		}
		entries = append(entries, entry)
	}
	return entries
}

func (m *model) confirmRefusal() string {
	f := m.fold
	current := m.rowForReference(f.request.Ref)
	if !m.rowAvailable(*current) {
		return f.name + " on " + f.machine + " is " + m.rowUnavailability(*current) + "; nothing was sent."
	}
	return m.foldRoom(f)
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
	return f.kind == foldBranch || f.kind == foldTerminal || f.kind == foldKeys || f.kind == foldDraft && !f.seeded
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

func (m *model) foldLines(capacity, columns int) []line {
	if capacity == 0 {
		return nil
	}
	width := max(0, columns-rowNameStart)
	var lines []line
	background := m.ground.raise
	switch {
	case m.fold.loss != "":
		var action, field, verdict string
		if m.fold.metadata() {
			action, verdict = m.metadata.request.Operation, "save disabled"
			field = "name"
			if m.fold.kind == foldGroup {
				field = "group"
			}
		} else {
			action, verdict = "interrupt", "nothing sent"
		}
		title := action + " " + target(m.fold.name, m.fold.machine, width-ansi.StringWidth(action)-1)
		loss := m.fold.loss + " · " + verdict
		if capacity == 1 {
			lines = append(lines, line{{text: loss, bold: true, role: emberRole}, {text: " · " + title, role: quietRole}})
			break
		}
		lines = append(lines, line{{text: title, bold: true, role: emberRole}})
		if field != "" {
			lines = append(lines, line{{text: field + "  ", role: quietRole}, {text: m.metadataDraftDisplay()}})
		}
		lines = append(lines, line{{text: loss, role: quietRole}})
	case m.fold.kind == foldBranch:
		lines = m.fold.branch.lines(capacity, width)
	case m.fold.kind == foldConfirm:
		question, effect := m.fold.confirmationText()
		for _, part := range wrapped(question, width) {
			lines = append(lines, line{{text: part, bold: true, role: emberRole}})
		}
		for _, part := range wrapped(effect, width) {
			lines = append(lines, line{{text: part}})
		}
	case m.fold.kind == foldOpen:
		row := m.selectedRow()
		facts := m.details(row)
		for index, fact := range facts {
			label := fact[0]
			if label != "" {
				label += "  "
			}
			parts := wrapped(label+fact[1], width)
			reserve := 0
			if index+1 < len(facts) {
				reserve = 1
			}
			if len(lines)+len(parts)+reserve > capacity {
				lines = append(lines, line{{text: fmt.Sprintf("… %d more facts", len(facts)-index), role: quietRole}})
				break
			}
			for _, part := range parts {
				lines = append(lines, line{{text: part}})
			}
		}
	case m.fold.metadata():
		editor := m.metadata
		notice := m.notice
		if editor.checking {
			notice = "checking inventory"
		}
		draft := attention.SingleLine(m.metadataDraftDisplay())
		editing := !m.busy && !editor.checking && !editor.saveFocused
		if m.fold.kind == foldRename {
			value := trimField(draft, width-6, editing)
			lines = append(lines, line{{text: "name  ", role: quietRole}, {text: value, bold: editing}})
			if notice == "" {
				_, notice, _ = m.metadataRequest(false)
			}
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
		if notice != "" {
			lines = append(lines, line{{text: notice, role: quietRole}})
		}
	case m.fold.kind == foldDraft:
		background = m.ground.forge
		lines = m.draftLines(capacity, width)
	case m.fold.kind == foldTerminal:
		lines = []line{
			{{text: "new terminal", bold: true}},
			{{text: "machine  ", role: quietRole}, {text: "‹ " + m.fold.request.Machine + " ›", role: goldRole, bold: true}},
			{{text: "directory  ", role: quietRole}, {text: "~"}},
			{{text: "group      ", role: quietRole}, {text: cmp.Or(m.fold.request.Group.String(), "—")}},
			{{text: "parent     ", role: quietRole}, {text: "—"}},
		}
		if refusal := m.terminalRefusal(); refusal != "" {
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
			item.text = ansi.Truncate(attention.SingleLine(item.text), max(0, room), "…")
			room -= ansi.StringWidth(item.text)
		}
		if columns == 0 {
			lines[index] = nil
			continue
		}
		spine := line{{text: "▌", role: goldRole}, {text: strings.Repeat(" ", min(rowNameStart-1, columns-1))}}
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
	draft := m.metadata.draft
	if m.fold.kind == foldGroup {
		return groupDraftDisplay(draft)
	}
	if !fleetclient.ValidSessionName(draft) {
		return strconv.QuoteToASCII(draft)
	}
	return draft
}

// candidate draws a choice as its field will read after tab, within width: both
// marks kept and the label's tail inside them.
func candidate(label string, width int) string {
	return "‹ " + trimField(cmp.Or(attention.SingleLine(label), "—"), width-4, true) + " ›"
}

// groupCandidate is the selected group as a gold candidate, or a quiet status.
func (m *model) groupCandidate(draft string, selection *groupSelection, width int) (string, role) {
	if choice, _, selected := selection.current(m.groupChoices(draft)); selected {
		return candidate(choice.label.String(), width), goldRole
	}
	return "no choice selected", quietRole
}

func (m *model) draftLines(capacity, width int) []line {
	var title []line
	if !m.fold.seeded {
		title = []line{{{text: "new session", bold: true}}}
		capacity--
	}
	names := [...]string{"machine", "launch", "name", "directory", "group", "parent"}
	values := [...]string{m.form.machine, m.form.launch.label(), m.form.name, cmp.Or(m.form.directory, "~"), groupDraftDisplay(m.form.group), m.form.parentQuery}
	room := width - 11
	lines := make([]line, 0, formCreate+2)
	note := ""
	noteRole := quietRole
	for field, name := range names {
		value := cmp.Or(attention.SingleLine(values[field]), "—")
		focused := m.field == field
		label, role := fmt.Sprintf("%-9s  ", name), inkRole
		switch field {
		case formMachine, formLaunch:
			// Focus hangs ‹ in the label's gutter and › in room the value always
			// leaves, so focus neither moves nor cuts the value.
			value = ansi.Truncate(value, room-2, "…")
			if focused {
				label, value, role = fmt.Sprintf("%-9s", name), "‹ "+value+" ›", goldRole
			}
		case formName:
			if focused && m.form.name == "" {
				note = "—: follows the title"
			}
		case formDirectory:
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
					value = attention.SingleLine(row.Session.Name + " on " + row.Label)
					if ansi.StringWidth(value) > room {
						value = ansi.Truncate(attention.SingleLine(row.Session.Name), room, "…")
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
		// Typed text and paths keep their tail, focused or not.
		if field >= formName {
			value = trimField(value, room, true)
		}
		lines = append(lines, line{{text: label, role: quietRole}, {text: value, role: role, bold: focused}})
	}
	lines = append(lines, line{{text: "create", bold: m.field == formCreate}})
	switch {
	case m.busy:
		note, noteRole = "operation in flight; delivery will be reported", quietRole
	case m.noticeFailure:
		note, noteRole = m.notice, quietRole
	case m.field == formCreate:
		_, note, _ = m.draftRequest()
	case m.field == formLaunch && m.form.launch.kind == "":
		note = "—: not recorded"
	}
	// A note may use spare space but cannot displace a field when all fit.
	if note != "" && len(lines) != capacity {
		lines = append(lines, line{{text: note, role: noteRole}})
	}
	if capacity <= 0 {
		return title
	}
	focus := m.field
	if len(lines) > formCreate+1 && capacity > 1 && focus == formCreate {
		focus++
	}
	start := max(0, focus-capacity+1)
	return append(title, lines[start:min(len(lines), start+capacity)]...)
}
