package sessionui

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
	"github.com/clipperhouse/uax29/v2/graphemes"
)

func (p *passageView) View() tea.View {
	return p.view(p.browser.statusFrame(p.width, p.width, measureFooter(p.height, false).body()))
}

func (p *passageView) view(shown statusPresentation) tea.View {
	p.familyShelf.paneWork = false
	p.figureButton = passageFigureButton{}
	p.readPainted, p.appPainted = "", ""
	p.rootPainted = false
	p.browser.status.record(shown)
	if p.browser.status.inspection != nil {
		footer := measureFooter(p.height, false)
		rows := make([]line, p.height)
		copy(rows, shown.inspector)
		if footer.hints >= 0 {
			rows[footer.hints] = shown.inspectionHints
		}
		footer.paintStatus(shown.row, func(y int, row line) { rows[y] = row })
		view := tea.NewView(p.browser.render(rows))
		view.AltScreen, view.ReportFocus = true, true
		return view
	}
	d := p.browser.fold.branch
	if p.diff != nil && (d == nil || d.reader != p || d.phase != closeAskOne && d.phase != closeAskAll) {
		p.paintCodeQuotes()
		shown.issueCount = p.issueHintCount(shown)
		view := p.diff.render(p.diffHasWriter() && slices.Contains(p.latest.Capabilities, api.ReviewWorkspaceEditorCapability), shown)
		view.ReportFocus = true
		return view
	}
	content := p.paintWithStatus(shown)
	if h := p.familyShelf.press; h.target.kind != 0 && hitFamily(p.familyShelf.hits, h.x, h.y) != h {
		p.familyShelf.pressChanged = true
	}
	if p.browser != nil && p.browser.ground.noColor {
		content = ansi.Strip(content)
	}
	view := tea.NewView(content)
	view.AltScreen = true
	view.ReportFocus = true
	view.MouseMode = tea.MouseModeCellMotion
	// The terminal may still show this frame while a later layout is pending.
	panelHits, panelX, panelWidth := p.panelHits, p.startX, p.textW
	panel := p.work
	var workHits map[int]func() tea.Cmd
	if panel != nil {
		workHits = panel.hits
	}
	frameWidth, frameHeight := p.width, p.height
	button := p.figureButton
	hits := p.familyShelf.hits
	readButtons := p.readButtons
	prompt := p.promptHit
	var shell shellViewport
	if p.terminalDrawer != nil {
		shell = p.terminalDrawer.painted
	}
	view.OnMouse = func(msg tea.MouseMsg) tea.Cmd {
		p.shellHit = shell
		mouse := msg.Mouse()
		p.clickedRead = readingButtonAt(readButtons, mouse.X, mouse.Y)
		p.familyShelf.painted = hitFamily(hits, mouse.X, mouse.Y)
		p.clickedFigure = nil
		click, ok := msg.(tea.MouseClickMsg)
		p.clickedAnswer = answerHit{}
		p.clickedWork = nil
		if ok && click.Button == tea.MouseLeft && panel != nil && panel == p.work && frameWidth == p.width && frameHeight == p.height && click.X >= panelX && click.X < panelX+panelWidth {
			p.clickedWork = workHits[click.Y]
		}
		if ok && click.Button == tea.MouseLeft && click.X >= panelX && click.X < panelX+panelWidth && frameWidth == p.width && frameHeight == p.height && panelX == p.startX && panelWidth == p.textW && panelHits[click.Y].same(p.panelHits[click.Y]) {
			p.clickedAnswer = panelHits[click.Y]
		} else if ok && click.Button == tea.MouseLeft && click.X >= panelX && click.X < panelX+panelWidth && panelHits[click.Y].activity.kind != "" {
			p.clickedAnswer.activity.kind = "changed"
		}
		p.promptClick = promptHint{}
		if ok && click.Button == tea.MouseLeft && button.figure.Kind == "html" && click.Y == button.y && click.X >= button.x && click.X < button.x+button.width {
			p.clickedFigure = &button
			return nil
		}
		if ok && click.Button == tea.MouseLeft && prompt.width > 0 && click.Y == prompt.y &&
			click.X >= prompt.x && click.X < prompt.x+prompt.width {
			p.promptClick = prompt
		}
		return nil
	}
	return view
}

// readerRows is the reader's least height: in fewer it draws nothing.
const readerRows = 8

func (p *passageView) paint() string {
	return p.paintWithStatus(p.browser.statusFrame(p.width, p.width, measureFooter(p.height, false).body()))
}

func (p *passageView) issueHintCount(shown statusPresentation) int {
	if p.browser.ownsStatusKeys() {
		return shown.issueCount
	}
	return 0
}

func (p *passageView) paintWithStatus(shown statusPresentation) string {
	p.panelHits = nil
	p.promptHit = promptHint{}
	p.shelfX, p.composerY = -1, -1
	p.readButtons = nil
	p.familyShelf.hits = nil // the last flushed view retains its own hit map
	p.familyShelf.paneItems, p.familyShelf.paneWork, p.familyShelf.paneHeading = nil, false, -1
	p.rows, p.chips, p.shelfRows = nil, nil, 0
	p.startX, p.startY = 0, 1
	rail := 0
	switch {
	case p.width >= compositor.WideColumns:
		rail = compositor.SideColumns
		p.shelfX = p.width - rail + 1
	case p.width >= compositor.SplitColumns && len(p.shelf) > 0:
		rail = compositor.RailColumns
		p.startX += rail
		p.shelfX = 1
	case len(p.shelf) > 0 && p.focus == passageShelf:
		p.shelfX = max(4, p.width-compositor.SideColumns)
	}
	if p.terminalDrawer != nil {
		p.terminalDrawer.painted = shellViewport{}
		rail = min(max(20, p.width/2), p.width-3)
		p.startX = 0
		p.shelfX = -1
	}
	p.textW = max(1, p.width-rail)
	if p.height < 1 || p.width < 1 {
		return ""
	}
	geometry := measureFooter(p.height, false)
	count := p.issueHintCount(shown)
	lines := make([]string, p.height)
	geometry.paintStatus(shown.row, func(y int, row line) { lines[y] = p.ground.renderLine(row) })
	consequence := shown.question.consequence
	if consequence != "" {
		lines[geometry.hints] = p.ground.renderLine(statusLine(consequence, quietRole, p.width))
	}
	hints := func(text string, width int) string {
		return p.ground.renderLine(statusHints(line{{text: ansi.Truncate(text, statusHintRoom(width, count), "…")}}, count, width))
	}
	if d := p.browser.fold.branch; d != nil && d.reader == p && d.phase == closeAskAll {
		rows := d.lines(p.browser.branchSpace(d))
		for i, row := range rows[:min(len(rows), geometry.body())] {
			lines[i] = p.ground.renderLine(row)
		}
		if geometry.hints > geometry.status && consequence == "" {
			lines[geometry.hints] = hints("↑↓ read · n cancel", p.width)
		}
		return strings.Join(lines, "\n")
	}
	if p.height < readerRows || p.width < 12 {
		if consequence == "" && (geometry.hints > geometry.status || len(shown.row) == 0) {
			lines[geometry.hints] = hints("", p.width)
		}
		return strings.Join(lines, "\n")
	}
	place := func(x, y, width int, value string) {
		if y < 0 || y >= len(lines) || y == geometry.status || y == geometry.hints && consequence != "" || x < 0 || x >= p.width || width <= 0 {
			return
		}
		prior := ansi.Truncate(lines[y], x, "")
		after := ansi.Cut(lines[y], x+width, p.width)
		fragment := ansi.Truncate(value, width, "")
		lines[y] = prior + strings.Repeat(" ", max(0, x-ansi.StringWidth(prior))) + fragment
		if after != "" {
			lines[y] += strings.Repeat(" ", max(0, width-ansi.StringWidth(fragment))) + after
		}
	}
	if p.terminalDrawer != nil {
		p.paintTerminal(place, p.width-rail, rail-1)
	}
	placeHints := func(text string) {
		if count > 0 && p.textW < len(issuesHint) {
			place(0, geometry.hints, p.width, hints("", p.width))
			return
		}
		place(p.startX, geometry.hints, p.textW, text)
	}
	stage := func(y int, text string) {
		if y == geometry.hints {
			placeHints(hints(text, p.textW))
		} else {
			place(p.startX, y, p.textW, text)
		}
	}
	bold := func(text string) string { return p.ground.renderLine(line{{text: text, bold: true}}) }
	p.paintHeading(rail, place)
	if v := p.linkedFile; v != nil {
		stage(2, "linked file · "+displaytext.SingleLine(v.name))
		for i, line := range v.rows(p.textW, max(1, p.height-6)) {
			stage(4+i, line)
		}
		hint := "↑↓ read · esc back"
		if v.pagedText() {
			hint = "←→ page · ↑↓ read · esc back"
		}
		if v.pin != nil {
			hint = "enter open file · esc back"
		}
		p.paintModalFooter(stage, hint)
		return strings.Join(lines, "\n")
	}
	if p.outputActions != nil {
		p.paintOutputActions(stage)
		return strings.Join(lines, "\n")
	}
	if v := p.attachmentPreview; v != nil {
		stage(2, "preview · "+displaytext.SingleLine(v.name))
		for i, line := range v.rows(p.textW, max(1, p.height-6)) {
			stage(4+i, line)
		}
		p.paintModalFooter(stage, "↑↓ scroll · esc back")
		return strings.Join(lines, "\n")
	}
	if p.attachmentPicker != nil {
		p.paintAttachments(stage)
		return strings.Join(lines, "\n")
	}
	if selected := p.promptEdit; selected != nil {
		stage(2, bold("edit from here?"))
		row := 4
		choices := []string{"rewind chat to before this message. its prompt and attachments return to your draft.", "enter  rewind chat and keep files"}
		if selected.restoreFiles {
			choices = append(choices, "r  restore files too, including your edits. restored changes become unstaged.")
		}
		for _, line := range choices {
			for _, part := range wrapped(line, max(1, p.textW)) {
				stage(row, part)
				row++
			}
			row++
		}
		p.paintModalFooter(stage, "esc cancel")
		return strings.Join(lines, "\n")
	}
	if p.lifecycle != nil {
		content := p.lifecycle.lines()
		for i, v := range content[:len(content)-1] {
			stage(2+i, v)
		}
		p.paintModalFooter(stage, content[len(content)-1])
		return strings.Join(lines, "\n")
	}
	if len(p.switchChoices) != 0 {
		stage(2, bold("switch provider"))
		stage(3, "keep this conversation and draft")
		room := max(1, p.height-7)
		first := max(0, p.switchRow-room+1)
		for i, profile := range p.switchChoices[first:min(len(p.switchChoices), first+room)] {
			label := displaytext.SingleLine(profile.Label + " · " + profile.Key)
			if first+i == p.switchRow {
				label = "› " + label
			}
			stage(5+i, label)
		}
		p.paintModalFooter(stage, "↑↓ profile · enter switch · esc cancel")
		return strings.Join(lines, "\n")
	}
	if p.detail != nil {
		p.paintDetail(stage)
		return strings.Join(lines, "\n")
	}
	if p.work != nil && p.threadPicker == nil && p.answer == nil {
		p.paintWork(stage)
		return strings.Join(lines, "\n")
	}
	if p.inputHistory != nil {
		p.paintInputHistory(stage)
		return strings.Join(lines, "\n")
	}
	if p.threadPicker != nil {
		p.paintThreadPicker(stage)
		return strings.Join(lines, "\n")
	}
	if p.workspacePicker != nil {
		p.paintWorkspace(stage)
		return strings.Join(lines, "\n")
	}
	if p.transcript != nil && p.transcript.mode != "" {
		p.paintTranscript(stage)
		return strings.Join(lines, "\n")
	}
	if p.stashPicker != nil {
		p.paintStash(stage)
		return strings.Join(lines, "\n")
	}
	if p.child != nil && p.focus == passageEditor && p.commandsMenu == nil && !p.modelOpen() {
		stage(2, bold("new session"))
		child := p.childLines()
		if p.child.preview || p.child.Trust != nil {
			for i, text := range child {
				if 4+i >= p.height-2 {
					break
				}
				stage(4+i, displaytext.SingleLine(text))
			}
			p.paintModalFooter(stage, "esc back")
			return strings.Join(lines, "\n")
		}
		for i, text := range child {
			stage(4+i, displaytext.SingleLine(text))
		}
	}
	panel := p.bottomPanel()
	p.familyShelf.paneWork = true
	bottom := p.height - 2
	var footer string
	if panel != nil {
		bottom, footer = p.paintPanel(panel, bottom, stage)
	} else {
		bottom = p.paintActivity(p.paintComposer(bottom, stage), stage)
		footer = p.footerHint()
	}
	if undo := p.triage.caption(); undo != "" && p.terminalDrawer == nil {
		footer = strings.TrimSuffix("ctrl+z "+undo+" · "+footer, " · ")
	}
	right := displaytext.SingleLine(p.latest.Model)
	if p.answer != nil {
		draft, _ := p.editorText()
		if passageDraftSize(*draft) > 0 {
			n := strings.Count(p.plainComposerText(), "\n") + 1
			right = fmt.Sprintf("draft kept · %d line", n)
			if n != 1 {
				right += "s"
			}
		}
	}
	if p.modelOpen() {
		right = ""
	}
	// Drop secondary shortcuts whole when the model takes up the remaining cells.
	if p.focus == passageEditor && panel == nil && p.child == nil {
		room := statusHintRoom(p.textW-2, count)
		if right != "" {
			modelWidth := ansi.StringWidth(ansi.Truncate(right, p.textW/2, "…"))
			first, _, _ := strings.Cut(footer, " · ")
			if ansi.StringWidth(first)+1+modelWidth > room {
				right = ""
			} else {
				room -= 1 + modelWidth
			}
		}
		for ansi.StringWidth(footer) > room {
			cut := strings.LastIndex(footer, " · ")
			if cut < 0 {
				break
			}
			footer = footer[:cut]
		}
	}
	footerRoom := p.textW
	if right != "" {
		footerRoom -= 1 + min(ansi.StringWidth(right), p.textW/2)
	}
	if count > 0 && footerRoom < len(issuesHint) {
		right = ""
		footerRoom = p.textW
	}
	footer = ansi.Truncate(footer, statusHintRoom(footerRoom, count), "…")
	footerLine := frameLine(statusHints(keyWords(footer), count, footerRoom), right, p.textW)
	if right != "" && p.answer == nil && p.commandsMenu == nil && p.child == nil && p.terminalDrawer == nil && !p.onShelf(p.startX+p.textW-1) {
		if scope := p.modelScope(); scope.epoch != "" {
			last := &footerLine[len(footerLine)-1]
			last.under = ansi.UnderlineSingle
			width := ansi.StringWidth(last.text)
			p.familyShelf.hits = append(p.familyShelf.hits, passageHit{p.startX + p.textW - width, p.height - 1, width, pointerTarget{kind: pointerPassageModel, source: p.ref, modelScope: scope, value: right}, nil})
		}
	}
	placeHints(p.ground.renderLine(footerLine))
	if p.latest.CurrentRoot != "" && bottom > 1 {
		bottom--
		live := line{{text: "  ▸ ", role: frostRole}, {text: p.liveStep()}}
		if t := p.clockLabel(); t != "" {
			live = append(live, span{text: " · " + t, role: quietRole})
		}
		stop := ""
		if _, ok := p.stopOffer(); ok && p.stoppedRoot != p.latest.CurrentRoot && !p.unsettledAction() {
			stop = "ctrl+c interrupt"
		}
		stage(bottom, p.ground.renderLine(frameLine(live, stop, p.textW)))
	}
	if p.child == nil || p.focus != passageEditor {
		if p.answer == nil && p.commandsMenu == nil && !p.modelOpen() && p.window.WorkInspection == nil {
			bottom = p.paintReadingActions(bottom, stage)
		}
		if p.window.OmittedBefore {
			stage(p.startY, "  unavailable text before this window")
			p.startY++
		}
		gaps := p.window.Gaps
		if p.follow && len(gaps) == 0 {
			gaps = p.latest.Gaps
		}
		if len(gaps) > 0 {
			stage(p.startY, "  conversation incomplete · "+displaytext.SingleLine(strings.ReplaceAll(strings.Join(gaps, ", "), "_", " ")))
			p.startY++
		}
		height := max(0, bottom-p.startY)
		if p.height >= 24 && p.ground.raise != nil && height > 1 {
			if pin := p.pinnedPrompt(height); pin != "" {
				stage(p.startY, p.ground.renderLine(line{{text: "  › " + displaytext.SingleLine(pin), role: quietRole}}))
				p.startY++
				height--
			}
		}
		p.rootPainted = height > 0 && p.window.WorkID == "" && p.window.WorkInspection == nil
		if inspection := p.window.WorkInspection; inspection != nil {
			p.inspectionHeight = height
			rows := workInspectionLines(inspection, p.textW-4)
			p.inspectionTop = min(p.inspectionTop, max(0, len(rows)-height))
			for i, row := range rows[p.inspectionTop:min(len(rows), p.inspectionTop+height)] {
				stage(p.startY+i, "  "+row)
			}
		} else if height > 0 {
			p.paintRegion(height, place)
		}
	}
	if p.shelfX >= 0 {
		_, _, navigating := p.browser.paneFocus()
		width := p.shelfWidth()
		shelfLine := func(y int, text string) { place(p.shelfX, y, width, ansi.Truncate(text, width, "…")) }
		header, bottom := 1, bottom
		if rail == compositor.SideColumns {
			bottom = p.height - 2
			if p.familyShelf.tree != nil && p.drawFamilyTree(width, place) {
				return strings.Join(lines, "\n")
			}
			header = p.drawCheckoutShelf(width, bottom, place)
		}
		if len(p.shelf) == 0 {
			return strings.Join(lines, "\n")
		}
		shelfLine(header, bold("selections"))
		p.shelfY = header + 2
		p.shelfRows = min(len(p.shelf), max(0, bottom-p.shelfY))
		p.shelfFirst = max(0, p.row-p.shelfRows+1)
		for i := range p.shelfRows {
			index := p.shelfFirst + i
			citation := p.shelf[index]
			words := displaytext.SingleLine(citation.Text)
			label := fmt.Sprintf("%d  %s", index+1, words)
			if citation.ID != "" && len(citation.Parts) > 0 && width > len(strconv.Itoa(index+1))+2 && strings.TrimSpace(words) != "" {
				p.familyShelf.paneItems = append(p.familyShelf.paneItems, navItem{
					target: navCitation{reader: p, id: citation.ID}, verb: "jump",
					preferred: index == p.row && p.familyShelf.selected.kind == 0,
				})
			}
			if !navigating && index == p.row && p.focus == passageShelf && p.familyShelf.selected.kind == 0 {
				label = p.ground.renderLine(line{{text: label, inverse: true}})
				if p.browser != nil && p.browser.ground.noColor {
					place(p.shelfX-1, p.shelfY+i, 1, "▌")
				}
			}
			shelfLine(p.shelfY+i, label)
		}
	}
	return strings.Join(lines, "\n")
}

func (p *passageView) paintModalFooter(stage func(int, string), hints ...string) int {
	last := max(0, p.height-1)
	// Multi-line menus keep their explanatory text above the fixed status row.
	start := max(0, last-len(hints))
	for i, hint := range hints {
		if i == len(hints)-1 {
			stage(last, hint)
		} else {
			stage(start+i, hint)
		}
	}
	return start
}

func (p *passageView) footerHint() string {
	if p.focus == passageShelf && p.familyShelf.tree == nil && p.familyShelf.selected.kind == 0 && len(p.shelf) > 0 {
		return "q quote  n note  a ask  j jump  x remove"
	} else if p.focus == passageConversation && p.book.caret != p.book.anchor {
		return "shift+arrows select · esc composer"
	} else if p.focus == passageConversation && p.book.caret.place == changesPlace && p.book.caret.block < len(p.book.entries) && p.book.entries[p.book.caret.block].changes {
		return "enter open changes · ↑↓ messages · esc composer"
	} else if p.focus == passageConversation && p.book.caret.block >= 0 && p.book.caret.block < len(p.book.page.Blocks) && (p.book.caret.place != bytesPlace || p.book.page.Blocks[p.book.caret.block].Source.Kind == "pane-output") {
		return "enter expand/collapse · ↑↓ read · esc composer"
	} else if p.focus == passageConversation && p.window.WorkInspection != nil {
		return "↑↓/pgup/pgdn read · r refresh inspection · esc back"
	} else if p.focus == passageConversation && p.window.WorkID != "" {
		return "pgup/pgdn read · r latest work output · esc back"
	} else if p.focus == passageEditor && p.child == nil {
		hint := p.deliveryHints()
		if p.promptHit.text.RunID != "" {
			hint = usePromptLabel + " · esc dismiss"
			p.promptHit.x, p.promptHit.y, p.promptHit.width = p.startX+2, p.height-1, min(p.textW, len(usePromptLabel))
		}
		if p.latestFailure != "" || p.latest.Activity == "offline" {
			hint, p.promptHit = "ctrl+g commands", promptHint{}
			if p.note {
				hint = "esc returns to main draft"
			}
		}
		return displaytext.SingleLine(hint)
	}
	if p.focus == passageConversation {
		return "↑↓ messages · shift+arrows select · esc composer"
	}
	if p.focus == passageShelf {
		return "↑↓ choose · enter open · esc composer"
	}
	return ""
}

func (p *passageView) composer(width, height int) []line {
	if hint := p.promptSuggestion(); hint != nil && p.historyCycle == nil {
		p.promptHit = promptHint{
			text: *hint, epoch: p.latest.Epoch,
			thread: api.ReviewThreadRef{EnvironmentID: p.latest.EnvironmentID, ThreadID: p.latest.Conversation.Thread},
		}
		text := hint.Text
		if p.browser.ground.noColor {
			text = "suggestion · " + text
		}
		words := wrapped(" "+text, width)
		result := make([]line, min(len(words), height))
		for i := range result {
			result[i] = line{{text: words[i], role: faintRole, italic: true}}
		}
		result[0] = append(line{{text: " ", role: goldRole, inverse: true}}, span{text: strings.TrimPrefix(words[0], " "), role: faintRole, italic: true})
		return result
	}
	return p.layoutComposer(width, height, nil)
}

func (p *passageView) layoutComposer(width, height int, position func(int, int)) []line {
	current, caret := p.editorText()
	start, end := p.editorRange()
	var row line
	var lines []line
	var chips []passageChip
	at, column, number, caretRow := 0, 0, 0, 0

	newLine := func() {
		lines = append(lines, row)
		row = nil
		column = 0
	}
	write := func(value string, cellWidth int, cite *api.ReviewCitation, quote *api.ReviewComment) {
		if column+cellWidth > width && column > 0 {
			newLine()
		}
		if position != nil {
			position(len(lines), column)
		}
		part := span{text: value}
		if cite != nil {
			part.under = ansi.UnderlineSingle
			chips = append(chips, passageChip{x: p.startX + 2 + column, y: len(lines), width: cellWidth, citation: *cite})
		} else if quote != nil {
			part.under = ansi.UnderlineSingle
			chips = append(chips, passageChip{x: p.startX + 2 + column, y: len(lines), width: cellWidth, quote: quote})
		}
		if p.focus == passageEditor && at >= start && at < end {
			part.inverse = true
		}
		if at == *caret {
			caretRow = len(lines)
			if p.focus == passageEditor {
				part.inverse = true
			}
		}
		if part.inverse && at == *caret {
			part.role = goldRole
		}
		row = append(row, part)
		column += cellWidth
		at++
	}
	if len(*current) == 0 {
		if position != nil {
			position(0, 0)
			return nil
		}
		placeholder := "reply"
		if p.latest.Conversation != nil {
			placeholder += " to " + strings.ToLower(p.latest.Conversation.Provider)
		}
		row = append(row, span{text: placeholder[:1], role: goldRole, inverse: p.focus == passageEditor}, span{text: placeholder[1:], role: quietRole})
		return []line{row}
	}
	for _, seg := range *current {
		if seg.PullRequest != nil {
			label := fmt.Sprintf("[#%d]", seg.PullRequest.Number)
			write(label, len(label), nil, nil)
			continue
		}
		if seg.Citation != nil {
			number++
			label := fmt.Sprintf("[%d]", number)
			write(label, len(label), seg.Citation, nil)
			continue
		}
		if seg.ReviewComment != nil {
			label := ansi.Truncate("["+displaytext.SingleLine(seg.ReviewComment.Label())+"]", width, "…")
			write(label, ansi.StringWidth(label), nil, seg.ReviewComment)
			continue
		}
		if seg.Text == nil {
			continue
		}
		for g := graphemes.FromString(*seg.Text); g.Next(); {
			value := g.Value()
			if value == "\n" || value == "\r\n" {
				if position != nil {
					position(len(lines), column)
				}
				if at == *caret {
					caretRow = len(lines)
					if p.focus == passageEditor {
						row = append(row, span{text: " ", role: goldRole, inverse: true})
					}
				}
				at++
				newLine()
				continue
			}
			shown, w := displayCell(value, clusterCell(value, ansi.StringWidth(value)), column)
			write(shown, w, nil, nil)
		}
	}
	if position != nil {
		if column >= width {
			position(len(lines)+1, 0)
		} else {
			position(len(lines), column)
		}
		return nil
	}
	if at == *caret {
		caretRow = len(lines)
		if p.focus == passageEditor {
			write(" ", 1, nil, nil)
			caretRow = len(lines)
		}
	}
	newLine()
	top := max(0, caretRow-height+1)
	for _, mark := range chips {
		if mark.y >= top && mark.y < top+height {
			mark.y -= top
			p.chips = append(p.chips, mark)
		}
	}
	return lines[top:min(len(lines), top+height)]
}

// Reserve the reading on the right before fitting the variable text at the left.
func frameLine(left line, right string, width int) line {
	right = ansi.Truncate(displaytext.SingleLine(right), max(0, width/2), "…")
	room := width
	if right != "" {
		room -= ansi.StringWidth(right) + 1
	}
	var out line
	for _, part := range left {
		if room <= 0 {
			break
		}
		part.text = ansi.Truncate(part.text, room, "…")
		room -= ansi.StringWidth(part.text)
		out = append(out, part)
	}
	if right != "" {
		out = append(out, span{text: strings.Repeat(" ", max(1, width-out.width()-ansi.StringWidth(right)))}, span{text: right, role: quietRole})
	}
	return out
}

func keyWords(hint string) line {
	result := line{{text: "  "}}
	for i, phrase := range strings.Split(hint, "·") {
		if i > 0 {
			result = append(result, span{text: " · ", role: quietRole})
		}
		key, rest, _ := strings.Cut(strings.TrimSpace(phrase), " ")
		result = append(result, span{text: key, bold: true}, span{text: " " + rest, role: quietRole})
	}
	return result
}

func (p *passageView) paintHeading(rail int, place func(int, int, int, string)) {
	x := p.startX
	if p.previous != nil {
		label := ansi.Truncate("← "+displaytext.SingleLine(p.previous.reader.name), p.textW/4, "…")
		w := ansi.StringWidth(label)
		place(x, 0, w, p.ground.renderLine(line{{text: label, role: quietRole}}))
		p.familyShelf.hits = append(p.familyShelf.hits, passageHit{x, 0, w, pointerTarget{kind: pointerPassageBack, ref: p.previous.reader.ref, source: p.ref}, p.previous})
		x += w + 1
	} else if p.browser != nil && rail != compositor.SideColumns {
		parent, _, _ := p.browser.familyLines(p.ref)
		if len(parent) > 0 {
			w := min(parent.width(), p.textW/4)
			p.drawFamily(x, 0, w, parent, place, false)
			x += w + 1
		}
	}
	status := api.SignReady
	words := ""
	switch {
	case p.latest.Activity == "offline":
		status, words = api.SignUnknown, "offline · "
	case p.latestFailure != "":
		status = api.SignUnknown
	case p.workCurrent && p.hasBlockingInteraction():
		status = api.SignRequest
		if !p.showsPendingApproval() {
			words = "needs an answer · "
		}
	case p.latest.CurrentRoot != "":
		status = api.SignWorking
	case p.latest.Revision == "":
		status = api.SignUnknown
	}
	left := line{signSpan(status), {text: " " + words, role: quietRole}, {text: displaytext.SingleLine(p.name), bold: true}}
	folder := displaytext.SingleLine(p.cwd)
	if report := p.checkout; report != nil {
		folder = sideFolder(report.Folder, report.Home, "", false)
		if branch := sideBranch(report.Repository); branch != "" {
			folder += " · " + branch
		}
	}
	if l := p.latest.Lifecycle; l != nil && l.State != "active" {
		left = append(left, span{text: " · " + lifecycleLabel(l), role: quietRole})
	}
	if p.window.WorkID != "" {
		left = append(left, span{text: " · work " + displaytext.SingleLine(p.window.WorkID), role: frostRole})
	}
	if items := p.latest.Issues; len(items) > 0 {
		label := items[0].Scope + items[0].DisplayKey + " " + items[0].Title
		if len(items) > 1 {
			label += fmt.Sprintf(" (+%d)", len(items)-1)
		}
		left = append(left, span{text: " · " + displaytext.SingleLine(label), role: quietRole})
	}
	left = append(left, span{text: "  " + folder, role: quietRole})
	identity, short := "", ""
	if c := p.latest.Conversation; c != nil {
		identity = strings.ToLower(c.Provider)
	}
	if r, ok := p.currentRecipient(); ok {
		identity, short = r.displayLabel(), r.Profile
	} else if r := p.local.Recipient; r != nil && r.valid(p.ref) && (p.latest.Conversation == nil || r.Conversation == *p.latest.Conversation) {
		identity, short = "last used "+r.displayLabel(), "last used "+r.Profile
	}
	if ansi.StringWidth(identity) > max(1, (p.textW-(x-p.startX))/2) && short != "" {
		identity = short
	}
	width := p.textW - (x - p.startX)
	if width >= 2 {
		p.familyShelf.paneHeading = x + 1
	}
	place(x, 0, width, p.ground.renderLine(frameLine(left, identity, width)))
}

func (p *passageView) composerFrame() (string, int) {
	tag := ""
	switch {
	case p.child != nil:
		tag = "question"
	case p.note:
		tag = "note · main draft kept"
		if !p.workCurrent && (len(p.local.Note) > 0 || len(p.local.NoteAttachments) > 0) && p.journalSaved && !p.localUnavailable {
			tag = "note · saved on this device"
		}
	case p.latest.Editor != nil && p.latest.Editor.PendingClaimed || p.local.WaitRevision != 0 || p.local.Delivery != nil && p.local.Delivery.Scope == "main":
		tag = "next message"
	}
	return tag, max(1, p.textW-4-ansi.StringWidth(tag))
}

func (p *passageView) paintComposer(bottom int, stage func(int, string)) int {
	lip := 0
	if p.ground.forge != nil && p.height >= 24 {
		lip = 1
	}
	tag, width := p.composerFrame()
	var names []string
	for _, file := range *p.composerAttachments(p.note) {
		if p.historyCycle != nil && p.historyCycle.draft != nil {
			break
		}
		name := file.Descriptor.Name + preparationLabel(file.Descriptor, file.SourceName, file.FileOnly)
		if file.stashUsable(p.latest.EnvironmentID, p.now()) != nil {
			name += " (reattach)"
		}
		names = append(names, name)
	}
	attachment := 0
	if len(names) > 0 {
		attachment = 1
	}
	offer := p.currentPastedFiles()
	if offer != nil {
		attachment++
	}
	rows := p.composer(width, max(1, p.height/3-2*lip-attachment))
	y := bottom - lip - len(rows)
	p.composerY = y - lip - attachment
	if lip != 0 {
		stage(p.composerY, p.ground.lip(p.textW, p.ground.forge, true))
		stage(bottom-1, p.ground.lip(p.textW, p.ground.forge, false))
	}
	if offer != nil {
		label := "attach file"
		if len(offer.paths) > 1 {
			label = "attach files"
		}
		pos := y - attachment
		stage(pos, p.ground.renderLine(line{{text: "  "}, {text: label, under: ansi.UnderlineSingle}, {text: " · pasted as text", role: quietRole}}))
		p.familyShelf.hits = append(p.familyShelf.hits, passageHit{x: p.startX + 2, y: pos, width: len(label),
			target: pointerTarget{kind: pointerAttachPasted, source: p.ref, paste: offer}})
	}
	if len(names) != 0 {
		stage(y-1, p.ground.renderLine(line{{text: "  " + displaytext.SingleLine(strings.Join(names, ", ")), role: quietRole}}.filled(p.ground.forge, p.textW)))
	}
	for i, row := range rows {
		rail := "  "
		if i == 0 {
			rail = "▌ "
		}
		row = append(line{{text: rail, role: goldRole}}, row...)
		if i == 0 {
			row = frameLine(row, tag, p.textW)
		}
		stage(y+i, p.ground.renderLine(row.filled(p.ground.forge, p.textW)))
	}
	for i := range p.chips {
		p.chips[i].y += y
	}
	return p.composerY
}

func (p *passageView) recoveryNotice() string {
	var message string
	switch {
	case p.answer != nil:
		return ""
	case p.latest.Editor != nil && p.latest.Editor.Pending != "":
		message = "draft waiting to send · option+enter retry · option+x cancel"
		if p.latest.Editor.PendingClaimed {
			message = "sending…"
		}
	default:
		var recoveries []string
		if !p.note && len(p.attachmentRecoveries(false)) != 0 {
			recoveries = append(recoveries, "queued input kept · option+f to restore")
		}
		if notes := p.attachmentRecoveries(true); len(notes) != 0 {
			state := "recalled"
			if slices.ContainsFunc(notes, func(e passageQueuedAttachments) bool { return e.Refused }) {
				state = "refused"
			}
			where := "/quick then option+f to restore"
			if p.note {
				where = "option+f to restore"
			}
			recoveries = append(recoveries, state+" note · "+where)
		}
		if len(recoveries) == 0 {
			return ""
		}
		message = strings.Join(recoveries, " · ")
	}
	return message
}
