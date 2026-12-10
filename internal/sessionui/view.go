package sessionui

import (
	"fmt"
	"image/color"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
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
	pointerDisclose
	pointerChoose
	pointerEditor
	pointerFile
	pointerCopyBranch
	pointerCheckoutDiff
	pointerDiffCopy
	pointerCheckoutSteps
	pointerVisitReview
	pointerCopyReview
	pointerFamilyParent
	pointerFamilyChild
	pointerFamilyReveal
	pointerPassageBack
	pointerPassageModel
	pointerUsePrompt
	pointerFigure
	pointerSelection
	pointerAttachPasted
	pointerTab
	pointerCloseTab
)

type pointerTarget struct {
	shown                  shownKey
	kind                   pointerKind
	browser                browserRowKey
	tab                    int // 1–9 for a tab or its close button
	ref, source            fleetclient.Reference
	modelScope             passageModelScope
	parent                 api.SessionRef
	view                   selectedView
	file                   checkout.File
	paste                  *pastedFileOffer
	diff                   *checkoutDiff
	section, value, branch string
	reviewTarget           api.CheckoutPullRequest
	checkoutKey            api.CheckoutKey
	folder, epoch          string
	workspace              string
	editor                 string
}

type pointerHit struct {
	target  pointerTarget
	first   int // the index in its line of the span that carries the control
	preview *branchDialog
	field   fieldHit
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
	field                         *fieldMarker
	preview                       *branchDialog
	text                          string
	role                          role
	under                         ansi.Underline
	underRole                     role
	bold, italic, strike, inverse bool
	bare                          bool // the pointer's underline passes over it
	fieldText                     bool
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

// rowSign is row's status sign as the list draws it.
func (m *model) rowSign(row fleetclient.Row) span {
	status := m.statusView(row)
	sign := signSpan(status.Sign)
	if status.WorkContinues {
		sign.under, sign.underRole = ansi.UnderlineDouble, frostRole
	}
	return sign
}

type screenKind uint8

const (
	screenEnlarge screenKind = iota
	screenBrowser
)

type windowScreen struct {
	kind   screenKind
	status statusPresentation
}

type paintedBrowser struct {
	lines           []line
	width, rowWidth int
	selection       selectionPanel
	footer          windowFooter
	fields          []fieldHit
}

func (p paintedBrowser) at(x, y int) pointerHit {
	if x < 0 || x >= p.width || y < 0 || y >= len(p.lines) {
		return pointerHit{}
	}
	if p.selection.contains(x, y) {
		panel := p.selection
		return (paintedBrowser{lines: panel.rows, width: panel.width}).at(x-panel.x, y-panel.y)
	}
	if hit := hitField(p.fields, x, y); hit.marker != nil {
		return pointerHit{field: hit}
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
	if m.height < minimumHeight {
		return pointerHit{}
	}
	painted := m.paintBody()
	if p := m.chat(); p != nil {
		if d := p.diff; d != nil && d.copyButton && m.keysOwner() == keysTenant && x >= 1 && x < 5 && y == painted.footer.hints {
			return pointerHit{target: d.copyTarget()}
		}
		painted.selection = m.narrowSelections(p)
	}
	if p := m.page(); p != nil {
		m.pageFieldHits(&painted, p)
	}
	return painted.at(x, y)
}

func (m *model) paintBody() paintedBrowser {
	lines := make([]line, m.height)
	painted := paintedBrowser{lines: lines, width: m.width, footer: m.footer()}
	copy(lines[painted.footer.status:], m.barFrame.lines[:])
	if m.standalone {
		for i, row := range m.barFrame.lines {
			painted.fields = row.fieldHits(painted.fields, 0, painted.footer.status+i)
		}
		return painted
	}
	f := m.frame()
	margin := func(l line) line {
		if m.width >= 4 {
			return append(line{{text: " "}}, l...)
		}
		return l
	}
	var y int
	if f.strip {
		lines[y] = margin(m.header(f.width))
		y++
	}
	if f.bar {
		lines[y] = m.tabBar(f.rowWidth, false)
		y++
	}
	if f.blank {
		y++
	}
	body := m.tableLines(f)
	if len(m.rows) == 0 && len(body) > 0 {
		body[0] = margin(line{{text: ansi.Truncate(m.emptyTable(), f.width, "…")}})
	}
	copy(lines[y:], body)
	for i, item := range f.band {
		lines[f.footer.body()-len(f.band)+i] = margin(item)
	}

	painted.rowWidth = f.rowWidth
	if m.hasStage() {
		m.window(&painted)
	}
	for y, row := range painted.lines {
		painted.fields = row.fieldHits(painted.fields, 0, y)
	}
	return painted
}

func (m *model) settleBar() {
	width, height := m.windowSize()
	p := m.chat()
	if q := m.bar; q != nil && (q.page != m.page() || !m.rail.moving && (m.keysOwner() != keysList || q.origin != nil && !m.closeOriginCurrent(q.origin)) || !m.outerFocused() ||
		m.rail.err != nil || m.side.popup != popupNone ||
		m.navOpening != nil || m.rail.waitingReader != nil || p != nil && p.diff != nil) {
		m.bar = nil
	}
	var next barFrame
	if q := m.bar; q != nil {
		facts := q.check(m)
		if facts.ended != nil {
			m.bar = nil
			m.enterUntil = m.now.Add(enterQuiet)
			if q.origin != nil {
				m.home = homePending{q.origin}
			}
			m.status.publish(facts.ended)
		} else {
			next.facts = facts
			if q.said == m.barFrame.facts.why && q.said != facts.why {
				q.said = ""
			}
		}
	}
	var screen windowScreen
	switch {
	case height < minimumHeight:
		screen.kind = screenEnlarge
		m.updatePaneFrame(navFrame{})
	default:
		screen.kind = screenBrowser
		if u := m.usagePlace(); u != nil {
			u.focus(m.page())
		}
		screen.status = m.statusPresentation()
		if page := m.page(); page != nil {
			if issues, ok := page.place.(issuesPlace); ok {
				screen.status.key = issues.grant(page, screen.status)
			}
		}
		m.screen.status = screen.status
		if q := m.bar; q != nil {
			next.lines, next.fits = q.paint(next.facts, width, &m.ground)
			// A displayed moving frame is not the frame that grants the keys.
			next.fits = next.fits && !m.rail.moving
		} else {
			next.lines[0] = screen.status.row
			next.lines[1] = m.caption()
			switch {
			case m.side.popup == popupShown:
				next.lines[2] = statusLine("esc back", quietRole, width)
			case p == nil || m.keysOwner() != keysTenant:
				count := 0
				if m.ownsStatusKeys() {
					count = screen.status.issueCount
				}
				next.lines[2] = statusHints(m.keyHints(statusHintRoom(width, count)), count, width)
			}
		}
	}
	m.status.record(screen.status, !reflect.DeepEqual(m.barFrame, next))
	m.screen = screen
	m.barFrame = next
}

func (m *model) View() tea.View {
	p := m.chat()
	width, height := m.windowSize()
	if p != nil && m.screen.kind != screenBrowser {
		p.setTranscriptHeight(0)
		p.rootPainted, p.readPainted, p.appPainted = false, "", ""
		m.chatPaint = stagePaint{}
	}
	var scope reviewFocusTarget
	if r := m.recapFocus; r != nil {
		if m.rail.client != nil {
			r.event, r.focused = m.rail.state.FocusEvents, m.rail.state.Focused
		}
		defer func() { r.show(scope) }()
	}
	switch m.screen.kind {
	case screenEnlarge:
		lines := make([]line, max(0, height))
		if height > 0 {
			text := "enlarge"
			if slot, armed := m.status.slot.(statusSettled); armed && slot.cancel != nil && m.status.now.Before(slot.expires) {
				text = "ctrl+c again quits"
			}
			lines[height-1] = statusLine(text, quietRole, width)
		}
		view := tea.View{Content: m.render(lines), AltScreen: true, ReportFocus: true, MouseMode: tea.MouseModeAllMotion}
		return view
	}
	left, top, stageWidth, stageHeight := m.stage()
	var diff *checkoutDiff
	var diffPaint paintedCheckout
	if p != nil {
		diff = p.diff
		if diff != nil {
			m.chatPaint = stagePaint{}
			p.setTranscriptHeight(0)
			p.rootPainted, p.readPainted, p.appPainted = false, "", ""
			for d := diff; d != nil; d = d.parent {
				d.width, d.height = stageWidth, stageHeight
			}
			p.paintCodeQuotes()
			diffPaint = diff.paint(p.diffHasWriter() && slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceEditorCapability),
				statusHintRoom(width, m.screen.status.issueCount))
			diffPaint.pointer = diff.stagePointer(diffPaint.pointer)
		} else if m.chatPaint.rows == nil {
			owns := m.keysOwner() == keysTenant && !m.rail.moving &&
				m.side.popup == popupNone
			m.chatPaint = p.paint(stageWidth, stageHeight, owns)
		}
		if diff == nil && m.keysOwner() == keysTenant {
			scope = p.displayedFocusTarget()
		}
	}
	painted := m.paintBody()
	if p != nil && m.keysOwner() == keysTenant && m.side.popup != popupShown {
		count := 0
		if m.ownsStatusKeys() {
			count = m.screen.status.issueCount
		}
		if diff == nil {
			painted.lines[painted.footer.hints] = p.keysLine(painted.width, count)
		} else {
			painted.lines[painted.footer.hints] = statusHints(diff.keyLine(diffPaint.hints, statusHintRoom(painted.width, count)), count, painted.width)
		}
	}
	frame := m.paintPaneFrame(painted)
	m.updatePaneFrame(frame)
	region, choice, active := m.paneFocus()
	if active {
		m.markPaneFrame(painted, region, choice)
	}
	count := 0
	if m.ownsStatusKeys() {
		count = m.screen.status.issueCount
	}
	hintRoom := statusHintRoom(painted.width, count)
	if hint := m.panePrefixHint(hintRoom); hint != nil {
		painted.lines[painted.footer.hints] = statusHints(hint, count, painted.width)
	} else if active {
		painted.lines[painted.footer.hints] = statusHints(m.paneHint(region, hintRoom), count, painted.width)
	} else if m.chat() == nil && m.keysOwner() == keysTenant && frame.canBegin(m.currentPaneBinding()) {
		hint := appendHint(nil, key{show: "ctrl+]", label: "panes"})
		if hint.width()+len("  ctrl+] d detach") <= painted.width {
			hint = appendHint(hint, key{show: "ctrl+] d", label: "detach"})
		}
		painted.lines[painted.footer.hints] = hint
	}
	// A listing that moved under a still pointer underlines and fills nothing.
	// A cell with an underline of its own keeps it. The others take the ink
	// role's, which has no pigment, so no underline colour is written: Mosh
	// misreads one. A press on the sidebar fills its control until release.
	hit := painted.at(m.touch.x, m.touch.y)
	fill := hit.target == m.touch.pressed && m.onSide(m.touch.x, m.touch.y)
	if hit.target.kind != 0 && !painted.selection.contains(m.touch.x, m.touch.y) && (fill || hit.target == m.touch.hovered) {
		l := slices.Clone(painted.lines[m.touch.y])
		painted.lines[m.touch.y] = l
		for index, cells := hit.first, l[hit.first].pointer.cells; cells > 0; index++ {
			if fill {
				l[index].background, l[index].inverse = m.ground.raise, m.ground.raise == nil
			} else if l[index].under == ansi.UnderlineNone && !l[index].bare {
				l[index].under = ansi.UnderlineSingle
			}
			cells -= ansi.StringWidth(l[index].text)
		}
	}
	chat := m.chatPaint
	if diff != nil {
		chat = diffPaint.stagePaint
	}
	page := m.page()
	if page != nil {
		chat = stagePaint{}
		c := page.content()
		cursor, scroll := page.position(c, stageHeight)
		for y, row := range pageFrame(c, cursor, scroll, stageWidth, stageHeight) {
			painted.fields = row.fieldHits(painted.fields, left, top+y)
			chat.rows = append(chat.rows, m.renderLine(row))
		}
	}
	var content string
	if p == nil && page == nil {
		content = m.render(painted.lines)
	} else {
		if p != nil {
			painted.selection = m.narrowSelections(p)
		}
		content = m.stageContent(painted, chat)
	}
	view := tea.View{Content: content, AltScreen: true, ReportFocus: true, MouseMode: tea.MouseModeAllMotion}
	if chat.caret != nil && m.keysOwner() == keysTenant {
		caret := *chat.caret
		caret.X, caret.Y = caret.X+left, caret.Y+top
		view.Cursor = &caret
	} else if m.keysOwner() == keysList && !m.rail.moving && m.outerFocused() {
		hits := painted.fields
		if m.bar != nil {
			hits = slices.DeleteFunc(slices.Clone(hits), func(hit fieldHit) bool {
				return m.bar.slot == nil || m.bar.slot.input != hit.marker.owner
			})
		}
		if caret := m.ground.fieldCaret(hits); caret != nil && caret.X < painted.width {
			view.Cursor = caret
		}
	}
	stage := stagePress{shown: m.shown(), reader: p, diff: diff, left: left, top: top, width: stageWidth, height: stageHeight, pointer: chat.pointer}
	view.OnMouse = func(msg tea.MouseMsg) tea.Cmd { return m.framePointer(painted, stage, msg) }
	return m.panePaint(view)
}

// render is the painted lines as the terminal gets them.
func (m *model) render(lines []line) string {
	rendered := make([]string, len(lines))
	for y, l := range lines {
		rendered[y] = m.renderLine(l)
	}
	content := strings.Join(rendered, "\n")
	if m.ground.noColor {
		content = ansi.Strip(content)
	}
	return content
}

// window lays the list's lines into the whole window beside a visit: each one
// padded to the list's columns, a divider, the session's columns left blank
// for its pane to cover, then where the window leaves room a divider and the
// sidebar's line. Under SplitColumns the session covers the body. The tab
// bar, when drawn, is the first line of the session's columns.
func (m *model) window(list *paintedBrowser) {
	left, top, width, _ := m.stage()
	list.width = max(m.width, m.rail.state.Columns)
	lines := list.lines[:list.footer.body()]
	region, _, navigating := m.paneFocus()
	var bar line
	if top > 0 {
		bar = m.tabBar(width, m.keysOwner() == keysTenant && !navigating)
	}
	if left == 0 {
		clear(lines)
		lines[0] = bar
		return
	}
	// Once the colours are read the dividers say the session has the keys.
	divider := span{text: "│"}
	switch {
	case m.ground.note == "":
	case m.keysOwner() == keysTenant && !navigating:
		divider.role = goldRole
	case m.ground.raise != nil:
		divider.role = quietRole
	}
	drawn := m.sideDrawn()
	var side []line
	if drawn {
		section, focused := sideSection{}, -1
		if p := m.chat(); p != nil {
			section, focused = p.selections(m.keysOwner() == keysTenant && !m.paneModal() && p.terminalDrawer == nil, compositor.SideColumns)
		}
		side = m.sideLines(list.footer.body(), section, focused)
	}
	// Where the terminal's colours are known, the session's keys quiet the
	// list's default ink as tmux quiets the session's.
	quiet := m.keysOwner() == keysTenant && m.ground.raise != nil && (!navigating || region != navBrowser)
	for y, row := range lines {
		l := slices.Clone(row)
		for i := range l {
			if quiet && l[i].role == inkRole {
				l[i].role = quietRole
			}
		}
		l = append(l, span{text: strings.Repeat(" ", max(0, left-1-l.width()))}, divider)
		if y == 0 {
			l = append(l, bar...)
		}
		l = append(l, span{text: strings.Repeat(" ", max(0, left+width-l.width()))})
		if drawn {
			l = append(l, divider)
			if y < len(side) {
				l = append(l, side[y]...)
			}
		}
		lines[y] = l
	}
}

// header draws the strip, or the search box in its place: its / over the signs
// and its words over the names. The count gives way before the words' head.
func (m *model) header(room int) line {
	if m.view.kind == viewResume {
		title := "agent history"
		if m.savedBrowser.recovery != nil {
			title = "choose a conversation"
		}
		if label, ok := m.savedGroup(); ok {
			title += " · " + fleetview.GroupHeading(label)
		}
		b := &m.savedBrowser
		if b.typing && m.page() == nil && m.bar == nil && !m.busy {
			label := ansi.Truncate(title+"  / ", max(0, room-1), "…")
			return b.query.appendRow(line{{text: label, bold: true}}, room-ansi.StringWidth(label), true, nil)
		}
		if query := b.query.text(); query != "" {
			title += "  / " + displaytext.SingleLine(query)
		}
		return line{{text: ansi.Truncate(title, room, "…"), role: inkRole, bold: true}}
	}
	if m.sessionSearch.typing || m.view.kind == viewSearch {
		focused := m.sessionSearch.typing && m.page() == nil && m.bar == nil && !m.busy
		box := line{{text: "/", role: quietRole}, {text: "  "}}
		if focused {
			box[0].role = goldRole
		}
		room -= box.width()
		words := displaytext.SingleLine(m.view.words)
		count := ""
		if m.view.kind == viewSearch {
			listed := 0
			for _, node := range m.nodes {
				if node.searchMatch {
					listed++
				}
			}
			label := "  " + strconv.Itoa(listed) + " of " + strconv.Itoa(len(m.nodes)) + " sessions"
			if ansi.StringWidth(words+label) < room {
				count = label
				room -= ansi.StringWidth(count)
			}
		}
		if focused {
			box = m.sessionSearch.input.appendRow(box, room, true, nil)
		} else {
			box = append(box, span{text: trimField(words, room, true)})
		}
		return append(box, span{text: count, role: quietRole})
	}
	options, current := []stripView{}, 0
	for index, view := range m.viewOptions() {
		option := stripView{view: view}
		switch view.kind {
		case viewNeedsInput:
			option.fixed, option.sign = "needs input ", span{text: " "}
			if m.firstQueued != "" {
				option.sign = signSpan(m.firstQueued)
			}
		case viewAll:
			option.fixed = "all"
			if view == m.view {
				var chats, shells, outstanding int
				for _, p := range m.peers {
					if p.OK && p.Current != nil {
						c := p.CurrentCounts()
						chats += c.Chats
						shells += c.Shells
						outstanding += c.Outstanding
					}
				}
				if chats+shells+outstanding > 0 {
					option.fixed += fmt.Sprintf(" · %d chats · %d shells · %d outstanding", chats, shells, outstanding)
				}
			}
		case viewGroup:
			if view.label.IsUnassigned() {
				option.fixed = "unassigned"
			} else {
				option.label = displaytext.SingleLine(view.label.String())
			}
		default:
			panic("invalid selected view")
		}
		if view == m.view {
			current = index
		}
		options = append(options, option)
	}
	mark := line{{text: "▜", role: bronzeRole}, {text: "skid"}, {text: "▛", role: bronzeRole}, {text: " "}}
	if views := strip(options, current, room-mark.width(), m.ground.raise); views != nil {
		return append(mark, views...)
	}
	if views := strip(options, current, room, m.ground.raise); views != nil {
		return views
	}
	options[0].fixed = ""
	if views := strip(options, current, room, m.ground.raise); views != nil {
		return views
	}

	left, right := span{text: " "}, span{text: " "}
	if current == 0 {
		left = span{text: "‹", role: goldRole, background: m.ground.raise}
		right = span{text: "›", role: goldRole, background: m.ground.raise}
		options[0].sign.background = m.ground.raise
	}
	views := line{left, options[0].sign, right}
	if current != 0 && options[0].sign.text != " " {
		views[1:2].mark(pointerTarget{kind: pointerChoose, view: options[0].view})
	}
	label := options[current].fixed + options[current].label
	if keep := room - views.width() - 2; current != 0 && keep >= 3 {
		views = append(views, line{
			{text: "‹", role: goldRole, background: m.ground.raise},
			{text: ansi.Truncate(label, keep, "…"), bold: true, background: m.ground.raise},
			{text: "›", role: goldRole, background: m.ground.raise},
		}...)
	}
	return views
}

// stripView is one view in the strip: fixed is skid's own words and never
// truncates; label is an operator's group label and may.
type stripView struct {
	view         selectedView
	fixed, label string
	sign         span
}

// strip tries both fixed views and the current group, with other groups cut
// together or hidden behind counted markers. Nil means even these do not fit.
func strip(options []stripView, current, room int, raise color.Color) line {
	const currentLimit = 24
	widths := make([]int, len(options))
	for i, option := range options {
		if option.label != "" {
			widths[i] = min(currentLimit, ansi.StringWidth(option.label))
		} else {
			widths[i] = ansi.StringWidth(option.fixed) + ansi.StringWidth(option.sign.text)
		}
	}
	cells := func(i, limit int) int {
		if options[i].label != "" {
			return min(widths[i], limit)
		}
		return widths[i]
	}
	limit, first, last := currentLimit, 2, len(options)-1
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
	occupied := func() int { return used + marker(first-2) + marker(len(options)-1-last) }
	for occupied()+reserve > room && (first < last || current < 2 && first <= last) {
		// Hide the farthest group. Ties go left; a fixed view hides from the right.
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
	for index, option := range options {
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
		text := option.fixed
		if option.label != "" {
			text = ansi.Truncate(option.label, size, "…")
		}
		left, right := span{text: " "}, span{text: " "}
		name := span{text: text}
		if index == current {
			left = span{text: "‹", role: goldRole, background: raise}
			right = span{text: "›", role: goldRole, background: raise}
			name.bold, name.background = true, raise
			option.sign.background = raise
		}
		start := len(result)
		result = append(result, left, name)
		if option.sign.text != "" {
			result = append(result, option.sign)
		}
		result = append(result, right)
		// A click on the current view would change nothing: it is no control.
		if index != current && (text != "" || strings.TrimSpace(option.sign.text) != "") {
			result[start+1 : len(result)-1].mark(pointerTarget{kind: pointerChoose, view: option.view})
		}
	}
	if last < len(options)-1 {
		result = append(result, span{text: " " + strconv.Itoa(len(options)-1-last) + "→ ", role: quietRole})
	}
	return result
}

// A tab's body and close button each own their painted cells and exact slot.
func (m *model) tabBar(width int, keys bool) line {
	var slots []int
	active := 0
	for index, key := range m.rail.tabs {
		if m.tabRow(key) != nil {
			if index+1 == m.rail.activeTab {
				active = len(slots)
			}
			slots = append(slots, index)
		}
	}
	if len(slots) == 0 || width < 1 {
		return nil
	}
	// Nine digit/close pairs and the active edge fit in the 20-cell stage.
	// Below that, keep a contiguous run containing the active tab.
	count := min(len(slots), max(1, (width-1)/2))
	first := min(max(0, active-count/2), len(slots)-count)
	slots = slots[first : first+count]
	// Use compact tabs before their corners and padding crowd out their names.
	compact, gap := width < 14*count, width >= 3*count

	type tab struct {
		body, button line
		target       pointerTarget
		name         span
		mode         string
		nameWidth    int // includes the leading space
		fill         color.Color
	}
	tabs := make([]tab, count)
	room := width
	if gap {
		room -= count - 1
	}
	for i, index := range slots {
		t := &tabs[i]
		key := m.rail.tabs[index]
		node := m.tree[key.ref.SessionRef()]
		row := node.row
		t.target = pointerTarget{kind: pointerTab, tab: index + 1, browser: key}
		selected := index+1 == m.rail.activeTab
		left, right, cross := "╭ ", "╮", " × "
		edge := quietRole
		t.fill = m.ground.raise
		if selected {
			left, right, t.fill = "┏ ", "┓", m.ground.forge
			if keys {
				edge = goldRole
			}
		}
		if compact {
			left, right, cross = "", "", "×"
			if selected && width > 2 {
				left = "▌"
			}
		}
		t.body = line{{text: left, role: edge, bare: true}, {text: strconv.Itoa(index + 1), role: edge, bold: selected}}
		if width > 1 {
			t.button = line{{text: cross, role: quietRole}, {text: right, role: edge, bare: true}}
			t.button.mark(pointerTarget{kind: pointerCloseTab, tab: index + 1, browser: key})
		}
		available := m.rowAttachable(row)
		if width >= 5*count && (key.kind != browserRaw || !available) {
			if sign := m.rowSign(row); sign.text != "$" {
				sign.text = " " + sign.text
				t.body = append(t.body, sign)
			}
		}
		name := row.Session.Name
		if key.kind == browserRaw && (key.ref.PaneID != row.Session.Ref.PaneID || len(row.Session.RawPanes) > 1) {
			name = key.ref.PaneID + " " + name
		}
		t.mode = row.Session.NameMode
		t.name = span{text: displaytext.SingleLine(name), bold: node.queueRank >= 0}
		if !available {
			t.name.role = quietRole
		}
		t.nameWidth = 1 + min(20, ansi.StringWidth(t.name.text))
		room -= t.body.width() + t.button.width() + t.nameWidth
	}
	// Shrink the longest label first. Short names leave room for long ones.
	for room < 0 {
		widest := 0
		for i := range tabs {
			if tabs[i].nameWidth > tabs[widest].nameWidth || (tabs[i].nameWidth == tabs[widest].nameWidth && widest == active-first) {
				widest = i
			}
		}
		tabs[widest].nameWidth--
		room++
	}

	var bar line
	for i, t := range tabs {
		if i > 0 && gap {
			bar = append(bar, span{text: " "})
		}
		if t.nameWidth > 1 {
			t.name.text = " " + cutName(t.name.text, t.mode, t.nameWidth-1)
			t.body = append(t.body, t.name)
		}
		t.body.mark(t.target)
		start := len(bar)
		bar = append(bar, t.body...)
		bar = append(bar, t.button...)
		for j := start; j < len(bar); j++ {
			bar[j].background = t.fill
		}
	}
	return bar
}

func target(name, machine string, width int) string {
	name, machine = displaytext.SingleLine(name), displaytext.SingleLine(machine)
	if ansi.StringWidth(name+" on "+machine) <= width {
		return name + " on " + machine
	}
	machine = ansi.Truncate(machine, (width-4)/2, "…")
	return ansi.Truncate(name, width-4-ansi.StringWidth(machine), "…") + " on " + machine
}

func (m *model) inventoryUnobserved() bool {
	return slices.ContainsFunc(m.inventoryLanes, func(lane *inventoryLane) bool { return !lane.settled })
}

func (m *model) emptyTable() string {
	if m.inventoryUnobserved() {
		return ""
	}
	if m.view.kind == viewNeedsInput {
		return "no sessions currently need input in this view"
	}
	total, partial := 0, false
	for _, peer := range m.peers {
		total += len(peer.Sessions) + len(peer.Pending)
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
	if row.Available || index < 0 || !checking(m.peers[index]) {
		return false
	}
	// A metadata write may leave the same attached row in place. A newer
	// watch revision always needs its own snapshot before another visit.
	peer := m.peers[index]
	watch := m.inventoryLanes[index].watch
	return watch != nil && peer.Current != nil && *peer.Current == watch.seen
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

func (m *model) pageFieldHits(painted *paintedBrowser, p *page) {
	left, top, width, height := m.stage()
	c := p.content()
	cursor, scroll := p.position(c, height)
	for y, row := range pageFrame(c, cursor, scroll, width, height) {
		painted.fields = row.fieldHits(painted.fields, left, top+y)
	}
}
