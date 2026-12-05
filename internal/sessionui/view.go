package sessionui

import (
	"image/color"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/charmbracelet/x/ansi"
)

type role uint8

const (
	inkRole role = iota
	quietRole
	mutedRole
	goldRole
	emberRole
	mossRole
	frostRole
	bronzeRole
	faintRole
)

type pointerKind uint8

const (
	pointerAttach pointerKind = iota + 1
	pointerRowActions
	pointerNeedsInput
	pointerLiveAction
	pointerUsageTab
	pointerDisclose
	pointerChoose
	pointerEditor
	pointerFile
	pointerCopyBranch
	pointerCheckoutDiff
	pointerCheckoutSteps
	pointerVisitReview
	pointerCopyReview
	pointerFamilyParent
	pointerFamilyChild
	pointerFamilyReveal
	pointerPassageBack
	pointerPassageModel
	pointerAttachPasted
	pointerPassagePull
)

type pointerTarget struct {
	kind                   pointerKind
	browser                browserRowKey
	ref, source            fleetclient.Reference
	modelScope             passageModelScope
	parent                 api.SessionRef
	view                   selectedView
	file                   checkout.File
	paste                  *pastedFileOffer
	section, value, branch string
	reviewTarget           string // exact published branch and base for creating a PR
	folder, epoch          string
	workspace              string
	editor                 string
}

type pointerHit struct {
	target  pointerTarget
	first   int // the index in its line of the span that carries the control
	preview *branchDialog
}

type pointerControl struct {
	target pointerTarget
	cells  int
}

// Layout uses plain sanitized text; finished fragments receive design-language
// accents. Labels remain complete without color.
type span struct {
	link                          string
	background, foreground        color.Color
	pointer                       *pointerControl
	preview                       *branchDialog
	text                          string
	role                          role
	under                         ansi.Underline
	underRole                     role
	bold, italic, strike, inverse bool
}

type line []span

func (l line) width() int {
	width := 0
	for _, part := range l {
		width += ansi.StringWidth(part.text)
	}
	return width
}

// The first styled fragment carries the range for the whole control.
func (l line) mark(target pointerTarget) {
	if cells := l.width(); cells > 0 {
		l[0].pointer = &pointerControl{target: target, cells: cells}
	}
}

func (m *model) renderLine(l line) string { return m.ground.renderLine(l) }

func (g *ground) renderLine(l line) string {
	var rendered strings.Builder
	for _, part := range l {
		var style ansi.Style
		pigment := part.foreground
		if pigment == nil {
			pigment = g.pigments[part.role]
		}
		if !g.noColor && pigment != nil {
			style = style.ForegroundColor(pigment)
		}
		if g.raise == nil {
			switch part.role {
			case quietRole, faintRole:
				style = style.Faint()
			case bronzeRole:
				style = style.Reverse(true)
			}
		}
		if part.background != nil {
			style = style.BackgroundColor(part.background)
		}
		if part.bold {
			style = style.Bold()
		}
		if part.italic {
			style = style.Italic(true)
		}
		if part.strike {
			style = style.Strikethrough(true)
		}
		if part.inverse {
			style = style.Reverse(true)
		}
		if part.under != ansi.UnderlineNone {
			style = style.UnderlineStyle(part.under)
			if pigment := g.pigments[part.underRole]; !g.noColor && pigment != nil {
				style = style.UnderlineColor(pigment)
			}
		}
		linked := !g.noColor && (strings.HasPrefix(part.link, "https://") || strings.HasPrefix(part.link, "http://")) && !strings.ContainsFunc(part.link, unicode.IsControl)
		if linked {
			rendered.WriteString(ansi.SetHyperlink(part.link))
		}
		rendered.WriteString(style.Styled(part.text))
		if linked {
			rendered.WriteString(ansi.ResetHyperlink())
		}
	}
	return rendered.String()
}

func signSpan(sign api.StatusSign) span {
	switch sign {
	case api.SignRequest:
		return span{text: "?", role: emberRole, bold: true}
	case api.SignError:
		return span{text: "!", role: emberRole, bold: true}
	case api.SignReady:
		return span{text: "●", role: mossRole}
	case api.SignWorking:
		return span{text: "▸", role: frostRole}
	case api.SignIdle:
		return span{text: "·", role: mutedRole}
	case api.SignUnknown:
		return span{text: "—", role: mutedRole}
	case api.SignTerminal:
		return span{text: "$", role: mutedRole}
	}
	panic("invalid status sign")
}

type paintedBrowser struct {
	lines           []line
	width, rowWidth int
}

func (p paintedBrowser) at(x, y int) pointerHit {
	if x < 0 || x >= p.width || y < 0 || y >= len(p.lines) {
		return pointerHit{}
	}
	left := 0
	for index, part := range p.lines[y] {
		if part.preview != nil && x >= left && x < p.rowWidth {
			return pointerHit{preview: part.preview}
		}
		if c := part.pointer; c != nil && x >= left && x < left+c.cells {
			return pointerHit{target: c.target, first: index}
		}
		left += ansi.StringWidth(part.text)
	}
	return pointerHit{}
}

func (m *model) currentPointer(x, y int) pointerHit {
	return m.paint().at(x, y)
}

func (m *model) paint() paintedBrowser {
	f := m.frame()
	margin := func(l line) line {
		if m.width >= 4 {
			return append(line{{text: " "}}, l...)
		}
		return l
	}
	lines := make([]line, 0, m.height)
	if f.strip {
		lines = append(lines, margin(m.header(f.width)))
	}
	if f.blank {
		lines = append(lines, nil)
	}
	body := m.tableLines(f)
	if len(m.rows) == 0 && len(body) > 0 {
		body[0] = margin(line{{text: ansi.Truncate(m.emptyTable(), f.width, "…")}})
	}
	copy(body[f.foldAt:], f.fold)
	lines = append(lines, body...)
	for _, item := range f.notices {
		lines = append(lines, margin(item))
	}
	if f.caption {
		lines = append(lines, margin(f.rule))
	}
	for _, item := range f.band {
		lines = append(lines, margin(item))
	}
	if f.hintLine {
		lines = append(lines, margin(f.hints))
	}
	return paintedBrowser{lines: lines, width: m.width, rowWidth: f.rowWidth}
}

func (m *model) View() tea.View {
	var scope reviewFocusTarget
	if r := m.recapFocus; r != nil {
		if m.rail.client != nil {
			r.event, r.focused = m.rail.state.FocusEvents, m.rail.state.Focused
		}
		defer func() { r.show(scope) }()
	}
	if m.managed != nil {
		view := m.managed.View()
		if !m.terminalLent && !m.rail.state.StageKeys {
			scope = m.managed.displayedFocusTarget()
		}
		return view
	}
	painted := m.paint()
	// A listing that moved under a still pointer underlines nothing. The ink role
	// has no pigment, so no underline colour is written: Mosh misreads one.
	if hit := painted.at(m.touch.x, m.touch.y); hit.target.kind != 0 && hit.target == m.touch.hovered {
		l := painted.lines[m.touch.y]
		for index, cells := hit.first, l[hit.first].pointer.cells; cells > 0; index++ {
			l[index].under = ansi.UnderlineSingle
			cells -= ansi.StringWidth(l[index].text)
		}
	}
	lines := make([]string, len(painted.lines))
	for y, l := range painted.lines {
		lines[y] = m.renderLine(l)
	}
	content := strings.Join(lines, "\n")
	if m.ground.noColor {
		content = ansi.Strip(content)
	}
	view := tea.NewView(content)
	view.AltScreen = true
	view.ReportFocus = true
	view.MouseMode = tea.MouseModeAllMotion
	// Bubble Tea calls the last flushed view's handler before Update.
	view.OnMouse = func(msg tea.MouseMsg) tea.Cmd {
		mouse := msg.Mouse()
		m.paintedPointer = painted.at(mouse.X, mouse.Y)
		return nil
	}
	return view
}

// header draws the strip, or the search box in its place: its / over the signs
// and its words over the names. The count gives way before the words' head.
func (m *model) header(room int) line {
	if m.view.kind == viewResume {
		title := "resume"
		if m.savedBrowser.typing || m.savedBrowser.query != "" {
			title += "  / " + displaytext.SingleLine(m.savedBrowser.query)
		}
		return line{{text: ansi.Truncate(title, room, "…"), role: inkRole, bold: true}}
	}
	if m.sessionSearch.typing || m.view.kind == viewSearch {
		slash, words := span{text: "/", role: quietRole}, span{text: displaytext.SingleLine(m.view.words)}
		if m.sessionSearch.typing {
			slash.role, words.bold = goldRole, true
		}
		box := line{slash, {text: "  "}}
		room -= box.width()
		if m.view.kind == viewSearch {
			listed := 0
			for _, node := range m.nodes {
				if node.searchMatch {
					listed++
				}
			}
			count := "  " + strconv.Itoa(listed) + " of " + strconv.Itoa(len(m.nodes)) + " sessions"
			if ansi.StringWidth(words.text+count) <= room {
				return append(box, words, span{text: count, role: quietRole})
			}
		}
		words.text = trimField(words.text, room, true)
		return append(box, words)
	}
	tabs, current := []tab{}, 0
	for index, view := range m.viewOptions() {
		t := tab{view: view}
		switch view.kind {
		case viewNeedsInput:
			t.fixed, t.sign = "needs input ", span{text: " "}
			if m.firstQueued != "" {
				t.sign = signSpan(m.firstQueued)
			}
		case viewAll:
			t.fixed = "all"
		case viewGroup:
			if view.label.IsUnassigned() {
				t.fixed = "unassigned"
			} else {
				t.label = displaytext.SingleLine(view.label.String())
			}
		default:
			panic("invalid selected view")
		}
		if view == m.view {
			current = index
		}
		tabs = append(tabs, t)
	}
	mark := line{{text: "▜", role: bronzeRole}, {text: "skid"}, {text: "▛", role: bronzeRole}, {text: " "}}
	if views := strip(tabs, current, room-mark.width(), m.ground.raise); views != nil {
		return append(mark, views...)
	}
	if views := strip(tabs, current, room, m.ground.raise); views != nil {
		return views
	}
	tabs[0].fixed = ""
	if views := strip(tabs, current, room, m.ground.raise); views != nil {
		return views
	}

	left, right := span{text: " "}, span{text: " "}
	if current == 0 {
		left = span{text: "‹", role: goldRole, background: m.ground.raise}
		right = span{text: "›", role: goldRole, background: m.ground.raise}
		tabs[0].sign.background = m.ground.raise
	}
	views := line{left, tabs[0].sign, right}
	if current != 0 && tabs[0].sign.text != " " {
		views[1:2].mark(pointerTarget{kind: pointerChoose, view: tabs[0].view})
	}
	label := tabs[current].fixed + tabs[current].label
	if keep := room - views.width() - 2; current != 0 && keep >= 3 {
		views = append(views, line{
			{text: "‹", role: goldRole, background: m.ground.raise},
			{text: ansi.Truncate(label, keep, "…"), bold: true, background: m.ground.raise},
			{text: "›", role: goldRole, background: m.ground.raise},
		}...)
	}
	return views
}

// tab is one view in the strip: fixed is skid's own words and never truncates;
// label is an operator's group label and may.
type tab struct {
	view         selectedView
	fixed, label string
	sign         span
}

// strip tries both fixed tabs and the current group, with other groups cut
// together or hidden behind counted markers. Nil means even these do not fit.
func strip(tabs []tab, current, room int, raise color.Color) line {
	const currentLimit = 24
	widths := make([]int, len(tabs))
	for i, t := range tabs {
		if t.label != "" {
			widths[i] = min(currentLimit, ansi.StringWidth(t.label))
		} else {
			widths[i] = ansi.StringWidth(t.fixed) + ansi.StringWidth(t.sign.text)
		}
	}
	cells := func(i, limit int) int {
		if tabs[i].label != "" {
			return min(widths[i], limit)
		}
		return widths[i]
	}
	limit, first, last := currentLimit, 2, len(tabs)-1
	var used, reserve int
	for ; ; limit-- {
		used, reserve = widths[0]+widths[1]+4, 0
		for i := first; i <= last; i++ {
			width := cells(i, limit)
			used += width + 2
			if current >= 2 {
				reserve = max(reserve, widths[i]-width)
			}
		}
		if used+reserve <= room || limit == 7 {
			break
		}
	}
	marker := func(hidden int) int {
		if hidden == 0 {
			return 0
		}
		return len(strconv.Itoa(hidden)) + 3
	}
	occupied := func() int { return used + marker(first-2) + marker(len(tabs)-1-last) }
	for occupied()+reserve > room && (first < last || current < 2 && first <= last) {
		// Hide the farthest group. Ties go left; a fixed tab hides from the right.
		if current-first >= last-current && first != current {
			used -= cells(first, limit) + 2
			first++
		} else {
			used -= cells(last, limit) + 2
			last--
		}
	}
	if occupied()+widths[current]-cells(current, limit) > room {
		return nil
	}
	var result line
	for index, t := range tabs {
		if index >= 2 && (index < first || index > last) {
			continue
		}
		if index == first && first > 2 {
			result = append(result, span{text: " ←" + strconv.Itoa(first-2) + " ", role: quietRole})
		}
		size := limit
		if index == current {
			size = currentLimit
		}
		text := t.fixed
		if t.label != "" {
			text = ansi.Truncate(t.label, size, "…")
		}
		left, right := span{text: " "}, span{text: " "}
		name := span{text: text}
		if index == current {
			left = span{text: "‹", role: goldRole, background: raise}
			right = span{text: "›", role: goldRole, background: raise}
			name.bold, name.background = true, raise
			t.sign.background = raise
		}
		start := len(result)
		result = append(result, left, name)
		if t.sign.text != "" {
			result = append(result, t.sign)
		}
		result = append(result, right)
		// A click on the current view's tab would change nothing: it is no control.
		if index != current && (text != "" || strings.TrimSpace(t.sign.text) != "") {
			result[start+1 : len(result)-1].mark(pointerTarget{kind: pointerChoose, view: t.view})
		}
	}
	if last < len(tabs)-1 {
		result = append(result, span{text: " " + strconv.Itoa(len(tabs)-1-last) + "→ ", role: quietRole})
	}
	return result
}

func (m *model) noticeLines(width int) []line {
	// Outcomes precede host notices: unavailable labels cannot conceal uncertainty.
	var lines []line
	if m.notice != "" {
		role := inkRole
		if m.noticeFailure {
			role = emberRole
		}
		for _, text := range wrapped(m.notice, width) {
			lines = append(lines, line{{text: text, role: role}})
		}
	}
	if m.notificationFailed {
		lines = append(lines, line{{text: "notifications unavailable", role: quietRole}})
	}
	// A peer without an error is unobserved or being checked, not unavailable.
	for _, peer := range m.peers {
		if !peer.OK && peer.Error != nil {
			suffix := " unavailable (" + displaytext.SingleLine(peer.Error.Code) + ")"
			if m.fold.kind == foldUsageHistory {
				suffix = " · terminal list unavailable"
			}
			if len(peer.Sessions) > 0 {
				suffix += "; its listing is stale"
			}
			text := ansi.Truncate(displaytext.SingleLine(peer.Label), 16, "…") + suffix
			lines = append(lines, line{{text: text}})
		} else if checking(peer) && len(peer.Sessions) == 0 {
			suffix := ": checking inventory"
			host := ansi.Truncate(displaytext.SingleLine(peer.Label), 16, "…")
			lines = append(lines, line{{text: host + suffix, role: quietRole}})
		}
		peer.OK = peer.Error == nil
		text, failure := fleetview.RecoveryNotice(peer)
		if text != "" {
			role := mutedRole
			if failure {
				role = emberRole
			}
			for _, part := range wrapped(text, width) {
				lines = append(lines, line{{text: part, role: role}})
			}
		}
	}
	// Trim after wrapping: a single wide grapheme can exceed a one-cell line.
	for i := range lines {
		lines[i][0].text = ansi.Truncate(lines[i][0].text, width, "…")
	}
	return lines
}

func rule(caption, quota line, width int) line {
	var result line
	room := width - caption.width() - quota.width()
	edge := 1
	if room >= 10 {
		edge = 2
	}
	end := strings.Repeat("─", edge)
	if len(caption) > 0 {
		result = append(result, span{text: end + " ", role: quietRole})
		result = append(result, caption...)
		result = append(result, span{text: " "})
		room -= edge + 2
	}
	if len(quota) > 0 {
		room -= edge + 2
	}
	result = append(result, span{text: strings.Repeat("─", max(0, room)), role: quietRole})
	if len(quota) > 0 {
		result = append(result, span{text: " "})
		result = append(result, quota...)
		result = append(result, span{text: " " + end, role: quietRole})
	}
	return result
}

func target(name, machine string, width int) string {
	name, machine = displaytext.SingleLine(name), displaytext.SingleLine(machine)
	if ansi.StringWidth(name+" on "+machine) <= width {
		return name + " on " + machine
	}
	machine = ansi.Truncate(machine, (width-4)/2, "…")
	return ansi.Truncate(name, width-4-ansi.StringWidth(machine), "…") + " on " + machine
}

func (m *model) emptyTable() string {
	for _, lane := range m.inventoryLanes {
		if !lane.settled {
			return "checking inventory"
		}
	}
	if m.view.kind == viewNeedsInput {
		return "no sessions currently need input in this view"
	}
	total, partial := 0, false
	for _, peer := range m.peers {
		total += len(peer.Sessions)
		partial = partial || !peer.OK
	}
	if total == 0 && !partial {
		return "no sessions"
	}
	if partial {
		return "no matching sessions in available inventory"
	}
	if m.view.kind == viewSearch {
		return "no matching sessions"
	}
	return "no sessions in this view"
}

// hostChecking reports a row without remote actions whose host has not failed a
// read: its host is unobserved or being re-read after a metadata change.
func (m *model) hostChecking(row fleetclient.Row) bool {
	index := m.peerIndex(row.Machine)
	return !row.Available && index >= 0 && checking(m.peers[index])
}

func groupDraftDisplay(draft string) string {
	if _, err := group.ParseDraft(draft); err != nil {
		return strconv.QuoteToASCII(draft)
	}
	return draft
}

// wrapped breaks text into lines no wider than width (a wide grapheme still
// overflows a one-cell line). ansi.Wrap alone keeps a hyphen with a word piece
// that already fills the line; Hardwrap breaks it.
func wrapped(text string, width int) []string {
	return wrappedParagraphs([]string{text}, width)
}

func wrappedParagraphs(paragraphs []string, width int) []string {
	var rows []string
	width = max(1, width)
	for _, paragraph := range paragraphs {
		for text := range strings.SplitSeq(paragraph, "\n") {
			physical := ansi.Hardwrap(ansi.Wrap(displaytext.SingleLine(text), width, ""), width, false)
			for row := range strings.SplitSeq(physical, "\n") {
				rows = append(rows, row)
			}
		}
	}
	return rows
}

// Keep each key with its action when the footer spans multiple rows.
func keyHintRows(width int, hints ...string) []string {
	var rows []string
	for _, hint := range hints {
		last := len(rows) - 1
		if last >= 0 && ansi.StringWidth(rows[last])+3+ansi.StringWidth(hint) <= width {
			rows[last] += " · " + hint
		} else {
			rows = append(rows, wrapped(hint, width)...)
		}
	}
	return rows
}

func cell(text string, width int) string {
	text = ansi.Truncate(displaytext.SingleLine(text), width, "…")
	return text + strings.Repeat(" ", max(0, width-ansi.StringWidth(text)))
}
