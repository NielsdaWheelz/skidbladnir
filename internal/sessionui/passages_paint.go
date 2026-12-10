package sessionui

import (
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
	"github.com/charmbracelet/x/ansi"
)

// A painted stage retains its input map until the replacement is flushed.
type stagePaint struct {
	rows    []string
	caret   *tea.Cursor
	pointer func(tea.MouseMsg) tea.Cmd
}

type passageHit struct {
	x, y, width int
	target      pointerTarget
	history     *passageHistory
}

func (h passageHit) contains(x, y int) bool { return y == h.y && x >= h.x && x < h.x+h.width }

func passageHitAt(hits []passageHit, x, y int) passageHit {
	for _, hit := range hits {
		if hit.contains(x, y) {
			return hit
		}
	}
	return passageHit{}
}

func (p *passageView) View() tea.View {
	stage := p.paint(p.width, p.height, true)
	view := tea.NewView(strings.Join(stage.rows, "\n"))
	view.Cursor = stage.caret
	return view
}

func (p *passageView) transcriptRect() image.Rectangle {
	return image.Rect(p.startX, p.startY, p.startX+p.textW-p.ledgerSideWidth(), p.startY+p.transcriptHeight)
}

func (p *passageView) paint(width, height int, ownsKeys bool) stagePaint {
	p.figureButton = passageFigureButton{}
	p.readPainted, p.appPainted = "", ""
	p.rootPainted = false
	overlay := p.activeOverlay()
	rows, caret := p.paintRows(width, height, ownsKeys, overlay)
	if ownsKeys && caret == nil {
		caret = p.ground.fieldCaret(p.panelFieldHits)
	}
	if h := p.pointerPress; h.target.kind != 0 && passageHitAt(p.pointerHits, h.x, h.y) != h {
		p.pointerPressChanged = true
	}
	if p.ground.noColor {
		for i, row := range rows {
			rows[i] = ansi.Strip(row)
		}
	}
	// The terminal may still show this frame while a later layout is pending.
	panelHits, pendingHits, panelX, panelWidth := p.panelHits, p.pendingHits, p.startX, p.textW
	focus, composerHit, panelFieldHits := p.readerFocus, p.composerHit, p.panelFieldHits
	history, thread, workspace := p.inputHistory, p.threadPicker, p.workspacePicker
	panel := p.work
	var workHits map[int]func() tea.Cmd
	if panel != nil {
		workHits = panel.hits
	}
	frameWidth, frameHeight := p.width, p.height
	transcript, scope := p.transcriptRect(), p.readingScope()
	hits := p.pointerHits
	readButtons := p.readButtons
	var shell shellViewport
	if p.terminalDrawer != nil {
		shell = p.terminalDrawer.painted
	}
	pointer := func(msg tea.MouseMsg) tea.Cmd {
		p.shellHit = shell
		mouse := msg.Mouse()
		paintedField := hitField(panelFieldHits, mouse.X, mouse.Y)
		active := p.activeOverlay()
		current := ownsKeys && overlay == active && focus == p.readerFocus && frameWidth == p.width && frameHeight == p.height
		switch overlay {
		case inputHistoryOverlay:
			current = current && history == p.inputHistory
		case threadPickerOverlay:
			current = current && thread == p.threadPicker && thread.history == nil && thread.watchPull == ""
		case workspaceOverlay:
			current = current && workspace == p.workspacePicker && !workspace.chooseSource
		}
		p.fieldMouseHandled = !current && paintedField.marker != nil ||
			current && (overlay == noOverlay && p.composerPointer(msg, composerHit) ||
				p.browser != nil && p.browser.fieldPointer(msg, paintedField, p.panelFieldHits))
		if p.fieldMouseHandled {
			return nil
		}
		cell := image.Pt(mouse.X, mouse.Y)
		_, wheel := msg.(tea.MouseWheelMsg)
		p.wheelTranscript = wheel && overlay == p.activeOverlay() && cell.In(transcript) && cell.In(p.transcriptRect()) && scope == p.readingScope()
		p.clickedRead = readingButtonAt(readButtons, mouse.X, mouse.Y)
		p.pointerPainted = passageHitAt(hits, mouse.X, mouse.Y)
		click, ok := msg.(tea.MouseClickMsg)
		p.clickedAnswer = answerHit{}
		p.clickedPending = pendingHit{}
		p.clickedWork = nil
		if ok && click.Button == tea.MouseLeft && click.X >= panelX && click.X < panelX+panelWidth {
			p.clickedPending = pendingHits[click.Y]
		}
		if ok && click.Button == tea.MouseLeft && overlay == workOverlay && active == workOverlay && panel == p.work &&
			frameWidth == p.width && frameHeight == p.height && click.X >= panelX && click.X < panelX+panelWidth {
			p.clickedWork = workHits[click.Y]
		}
		if ok && click.Button == tea.MouseLeft && click.X >= panelX && click.X < panelX+panelWidth && frameWidth == p.width && frameHeight == p.height && panelX == p.startX && panelWidth == p.textW && panelHits[click.Y].same(p.panelHits[click.Y]) {
			p.clickedAnswer = panelHits[click.Y]
		}
		return nil
	}
	return stagePaint{rows: rows, caret: caret, pointer: pointer}
}

const readerRows, readerColumns = 6, 12

func (p *passageView) fitsStage() bool { return p.width >= readerColumns && p.height >= readerRows }

func (p *passageView) paintRows(width, height int, ownsKeys bool, overlay passageOverlay) ([]string, *tea.Cursor) {
	transcriptHeight := 0
	defer func() { p.setTranscriptHeight(transcriptHeight) }()
	p.panelHits, p.panelFieldHits = nil, nil
	p.composerHit = composerHit{}
	p.painted, p.pendingHits = nil, nil
	p.keysPaint = passageKeys{}
	p.promptHit = promptHint{}
	p.composerY = -1
	p.readButtons = nil
	p.pointerHits = nil
	p.rows, p.chips = nil, nil
	p.startX, p.startY = 0, 1
	lines := make([]string, max(0, height))
	if !p.fitsStage() {
		p.keysPaint.words = "ctrl+] d leave"
		return lines, nil
	}
	rail := 0
	if p.terminalDrawer != nil {
		p.terminalDrawer.painted = shellViewport{}
		rail = min(max(20, width/2), width-3)
	}
	p.textW = width - rail
	place := func(x, y, width int, value string) {
		if y < 0 || y >= len(lines) || x < 0 || x >= p.width || width <= 0 {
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
		if overlay == terminalOverlay {
			drawerKeys := p.keysPaint
			defer func() { p.keysPaint = drawerKeys }()
		} else {
			p.panelFieldHits = nil
			p.keysPaint = passageKeys{}
		}
	}
	stage := func(y int, text string) { place(p.startX, y, p.textW, text) }
	drawRows := func(rows []line) {
		for y, row := range rows {
			if len(row) != 0 {
				p.panelFieldHits = row.fieldHits(p.panelFieldHits, p.startX, y)
				stage(y, p.ground.renderLine(row))
			}
		}
	}
	drawPage := func(page pageContent, cursor, top int) {
		cursor, top = pagePosition(page, cursor, top, height-pageBody)
		drawRows(pageFrame(page, cursor, top, p.textW, height))
	}
	bold := func(text string) string { return p.ground.renderLine(line{{text: text, bold: true}}) }
	p.paintHeading(place)
	side := 0
	switch overlay {
	case linkedFileOverlay:
		v := p.linkedFile
		drawPage(v.page("linked file", p.textW), v.top, v.top)
		p.keysPaint.words = "↑↓ read · esc back"
		if v.pagedText() {
			p.keysPaint.words = "←→ page · ↑↓ read · esc back"
		}
		if v.pin != nil {
			p.keysPaint.words = "enter open file · esc back"
		}
		return lines, nil
	case outputOverlay:
		a := p.outputActions
		page, keys := p.outputActionPage()
		p.keysPaint.words = keys
		room := max(1, height-pageBody)
		offset := min(a.top, max(0, len(page.more[a.row])+1-room))
		top := pageTop(page, page.lineAt(a.row)+offset, room)
		drawRows(pageFrame(page, a.row, top, p.textW, height))
		return lines, nil
	case attachmentPreviewOverlay:
		v := p.attachmentPreview
		drawPage(v.page("preview", p.textW), v.top, v.top)
		p.keysPaint.words = "↑↓ read · esc back"
		return lines, nil
	case attachmentPickerOverlay:
		if p.attachmentPicker.mime != "" {
			p.paintAttachmentPath(stage)
		} else {
			page, keys := p.attachmentPage()
			p.keysPaint.words = keys
			drawPage(page, p.attachmentPicker.row, 0)
		}
		return lines, nil
	case promptEditOverlay:
		selected := p.promptEdit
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
		p.keysPaint.words = "esc cancel"
		return lines, nil
	case lifecycleOverlay:
		content := p.lifecycle.lines(p.textW)
		for i, row := range content[:min(len(content)-1, max(0, height-4))] {
			p.panelFieldHits = row.fieldHits(p.panelFieldHits, p.startX, 2+i)
			stage(2+i, p.ground.renderLine(row))
		}
		p.keysPaint.words = content[len(content)-1][0].text
		if ownsKeys {
			return lines, p.ground.fieldCaret(p.panelFieldHits)
		}
		return lines, nil
	case switchOverlay:
		stage(2, bold("switch provider"))
		stage(3, "keep this conversation and draft")
		room := max(1, p.height-5)
		first := max(0, p.switchRow-room+1)
		for i, profile := range p.switchChoices[first:min(len(p.switchChoices), first+room)] {
			label := identity.Configured(profile.Provider, profile.Label).Mark()
			if first+i == p.switchRow {
				label = "› " + label
			}
			stage(5+i, label)
		}
		p.keysPaint.words = "↑↓ profile · enter switch · esc cancel"
		return lines, nil
	case detailOverlay:
		side = p.ledgerSideWidth()
		if side != 0 {
			break
		}
		d := p.detail
		switch {
		case d.ledger != nil:
			page, keys := p.ledgerPage(p.textW)
			p.keysPaint.words = keys
			drawPage(page, d.top, d.top)
		case d.plan != nil && d.plan.editing && d.plan.export != nil && p.detailProblem() == "":
			p.paintPlanEdit(stage)
		default:
			cursor := d.top
			p.keysPaint.words = "↑↓ read · esc back"
			switch {
			case d.plan != nil:
				p.keysPaint.words = p.planKeys()
			case d.figure != nil:
				cursor = d.figure.row
			case d.block != nil && len(d.block.Figures) > 0 && p.planCurrent():
				p.keysPaint.words = p.figureChoiceKeys()
			}
			drawPage(p.detailPage(), cursor, cursor)
		}
		return lines, nil
	case workOverlay:
		fork := p.local.Fork
		if p.work.confirm != nil || p.work.forkTrust && fork != nil && fork.Trust != nil && !fork.Opening {
			p.paintWorkQuestion(stage)
		} else {
			drawRows(p.workPage(height))
		}
		if ownsKeys {
			return lines, p.ground.fieldCaret(p.panelFieldHits)
		}
		return lines, nil
	case inputHistoryOverlay:
		page, keys := p.inputHistoryPage()
		p.keysPaint.words = keys
		drawPage(page, p.inputHistory.row, 0)
		return lines, nil
	case threadPickerOverlay:
		picker := p.threadPicker
		switch {
		case picker.history != nil:
			page, keys := p.pullHistoryPage()
			p.keysPaint.words = keys
			if picker.history.detail == nil {
				drawPage(page, picker.history.index, page.lineAt(picker.history.index))
			} else {
				drawPage(page, picker.history.scroll, picker.history.scroll)
			}
		case picker.watchPull != "":
			p.paintPullWatchOffer(stage)
		case picker.pulls != nil:
			page, keys := p.pullPage()
			p.keysPaint.words = keys
			drawPage(page, picker.row, 0)
		default:
			drawPage(p.threadReferencePage(), picker.row, 0)
			p.keysPaint.words = "↑↓ choose · enter search or select · esc back"
		}
		return lines, nil
	case workspaceOverlay:
		page, keys := p.workspacePage()
		p.keysPaint.words = keys
		drawPage(page, p.workspacePicker.row, 0)
		return lines, nil
	case transcriptOverlay:
		p.paintTranscript(stage)
		return lines, nil
	case stashOverlay:
		if p.stashPicker.confirmation == "review" {
			p.paintStashReview(stage)
		} else {
			drawPage(p.stashPage(), p.stashPicker.row, 0)
			p.keysPaint.words = "↑↓ choose · enter restore · d delete · esc back"
		}
		return lines, nil
	}
	if p.child != nil && p.focus == passageEditor && overlay == noOverlay {
		stage(2, bold("new session"))
		if p.child.preview || p.child.Trust != nil {
			for i, text := range p.childLines() {
				if 4+i >= p.height {
					break
				}
				stage(4+i, displaytext.SingleLine(text))
			}
			p.keysPaint.words = "esc back"
			return lines, nil
		}
		for i, row := range p.childFormRows() {
			p.panelFieldHits = row.fieldHits(p.panelFieldHits, p.startX, 4+i)
			stage(4+i, p.ground.renderLine(row))
		}
	}
	var panel *passagePanel
	if overlay == commandsOverlay || overlay == messageQuestionOverlay {
		panel = p.bottomPanel()
	}
	bottom := height
	var caret *tea.Cursor
	var footer, right string
	draftKeys := ownsKeys && p.focus == passageEditor && overlay == noOverlay && !p.editorTransferPending()
	typing := draftKeys && p.local.Switch == nil &&
		(p.child == nil || p.child.field == childQuestion && !p.child.busy() && !p.child.Confirmed)
	if panel != nil {
		bottom, footer = p.paintPanel(panel, bottom, stage)
		if ownsKeys {
			caret = p.ground.fieldCaret(p.panelFieldHits)
		}
		if overlay == messageQuestionOverlay {
			draft := p.composerDraft()
			if len(draft.words)+len(draft.files)+len(draft.refs) != 0 {
				n := 1
				for _, segment := range draft.words {
					if segment.Text != nil {
						n += strings.Count(*segment.Text, "\n")
					}
				}
				right = fmt.Sprintf("draft kept · %d line", n)
				if n != 1 {
					right += "s"
				}
			}
		}
	} else {
		bottom, caret = p.paintComposer(bottom, typing, stage)
		bottom = p.paintPending(bottom, stage)
		footer = p.footerHint()
		if draftKeys && p.child == nil && !typing {
			footer = "shift+tab pending · ctrl+g switch to check · ctrl+] d leave"
		} else if typing && p.child == nil {
			destination := "messages"
			if p.hasOpenRequest() {
				destination = "answer"
			} else if len(p.painted) > 0 {
				destination = "pending"
			}
			footer = "shift+tab " + destination + " · "
			footer += "shift+enter newline · ctrl+g commands · ctrl+f find · "
			if p.previous != nil {
				footer += "ctrl+] b back · "
			}
			footer += "ctrl+] d leave"
			if p.note {
				footer = "esc main draft · " + footer
			}
		}
	}
	if p.child != nil && p.composerY >= 0 {
		p.panelFieldHits = slices.DeleteFunc(p.panelFieldHits, func(hit fieldHit) bool { return hit.y >= p.composerY })
		if caret == nil && ownsKeys {
			caret = p.ground.fieldCaret(p.panelFieldHits)
		}
	}
	if p.canGoLive() && footer != "" {
		verb := "live"
		if r := p.reading; r != nil {
			switch {
			case r.newBelow < 0:
				verb = "new below"
			case r.newBelow > 0:
				verb = fmt.Sprintf("%d new below", r.newBelow)
			}
		}
		footer = "ctrl+end " + verb + " · " + footer
	}
	if undo := p.triage.caption(); undo != "" && (overlay == noOverlay || overlay == messageQuestionOverlay) && p.terminalDrawer == nil && p.local.Switch == nil {
		footer = strings.TrimSuffix("ctrl+z "+undo+" · "+footer, " · ")
	}
	p.keysPaint = passageKeys{words: footer, right: right, rank: draftKeys && p.child == nil}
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
		if overlay != commandsOverlay && overlay != modelOverlay && overlay != messageQuestionOverlay && p.window.WorkInspection == nil {
			bottom = p.paintReadingActions(bottom, stage)
		}
		if p.window.OmittedBefore {
			stage(p.startY, "  unavailable text before this window")
			p.startY++
		}
		gaps := p.window.Gaps
		if p.following() && len(gaps) == 0 {
			gaps = p.latest.Gaps
		}
		if len(gaps) > 0 {
			stage(p.startY, "  conversation incomplete · "+displaytext.SingleLine(strings.ReplaceAll(strings.Join(gaps, ", "), "_", " ")))
			p.startY++
		}
		height := max(0, bottom-p.startY)
		p.rootPainted = height > 0 && p.window.WorkID == "" && p.window.WorkInspection == nil
		if inspection := p.window.WorkInspection; inspection != nil {
			p.inspectionHeight = height
			rows := workInspectionLines(inspection, p.textW-4)
			p.inspectionTop = min(p.inspectionTop, max(0, len(rows)-height))
			for i, row := range rows[p.inspectionTop:min(len(rows), p.inspectionTop+height)] {
				stage(p.startY+i, "  "+row)
			}
		} else if height > 0 {
			transcriptHeight = height
			p.paintRegion(height, ownsKeys && overlay != detailOverlay, place)
		}
	}
	if side > 0 {
		x := p.startX + p.textW - side
		for y := p.startY; y < bottom; y++ {
			place(x, y, 1, p.ground.renderLine(line{{text: "│", role: faintRole}}))
		}
		page, keys := p.ledgerPage(side - 2)
		p.keysPaint = passageKeys{words: keys}
		cursor, top := pagePosition(page, p.detail.top, p.detail.top, bottom-pageBody)
		for y, row := range pageFrame(page, cursor, top, side-2, bottom) {
			if len(row) != 0 {
				place(x+2, y, side-2, p.ground.renderLine(row))
			}
		}
	}
	return lines, caret
}

type passageKeys struct {
	words, right string
	rank         bool
}

func (p *passageView) keysLine(width, count int) line {
	footer, right := p.keysPaint.words, p.keysPaint.right
	room := width
	if right != "" {
		room -= 1 + min(ansi.StringWidth(right), width/2)
		if count > 0 && room < len(issuesHint) {
			right, room = "", width
		}
	}
	hintRoom := statusHintRoom(room, count)
	if p.keysPaint.rank {
		key, _, _ := strings.Cut(footer, " ")
		cells := ansi.StringWidth(key)
		if hintRoom < cells {
			count, hintRoom = 0, room
		}
		if hintRoom == cells {
			footer = key
		}
		footer = dropPhrases(footer, hintRoom)
	}
	footer = ansi.Truncate(footer, hintRoom, "…")
	hints := keyWords(footer)
	if b := p.figureButton; b.figure.Kind == "html" && ansi.StringWidth(footer) >= b.x+b.width {
		title := line{{text: ansi.Cut(footer, b.x, b.x+b.width), under: ansi.UnderlineSingle}}
		title.mark(pointerTarget{kind: pointerFigure, shown: p.browser.shown(), value: b.key()})
		hints = append(keyWords(ansi.Cut(footer, 0, b.x)), title...)
		hints = append(hints, span{text: ansi.Cut(footer, b.x+b.width, ansi.StringWidth(footer)), role: quietRole})
	}
	return frameLine(statusHints(hints, count, room), right, width)
}

func dropPhrases(text string, room int) string {
	for ansi.StringWidth(text) > room {
		cut := strings.LastIndex(text, " · ")
		if cut < 0 {
			break
		}
		text = text[:cut]
	}
	return text
}

func (p *passageView) footerHint() string {
	if p.focus == passagePending {
		for _, r := range p.painted {
			if r.id == p.item {
				if r.choices > 0 {
					return ""
				}
				return "↑↓ move · esc draft"
			}
		}
		return "↑ move · ↓/esc draft"
	} else if p.focus == passageConversation && p.local.Switch != nil {
		return "↑↓ move · esc draft"
	} else if p.focus == passageConversation && (p.book.caret != p.book.anchor || p.book.detached != nil) {
		editor := "draft"
		if p.child != nil {
			editor = "question"
		} else if p.note {
			editor = "quick message"
		}
		return "q to " + editor + " · a to stash · c copy · esc draft"
	} else if p.focus == passageConversation && p.window.WorkInspection != nil {
		return "↑↓/pgup/pgdn read · r refresh inspection · esc back"
	} else if p.focus == passageConversation && p.window.WorkID != "" {
		return "pgup/pgdn read · r latest work output · esc back"
	}
	if p.focus == passageConversation {
		depth := "1–4 depth"
		if p.book.depth != 0 {
			depth += fmt.Sprintf(" (%d)", p.book.depth)
		}
		footer := "↑↓ row · space fold · i inspect · " + depth
		if p.previous != nil {
			footer += " · ctrl+] b back"
		}
		return footer + " · esc draft"
	}
	return ""
}

func (p *passageView) composerMotionLayout() textedit.Layout {
	doc, _ := p.activeComposer().state()
	cells := make(textedit.Layout, 0, len(doc)+1)
	p.layoutComposer(max(1, p.textW-2), 0, func(cell textedit.Cell) { cells = append(cells, cell) })
	return cells
}

func (p *passageView) layoutComposer(width, height int, stop func(textedit.Cell)) ([]line, tea.Position, int) {
	editor := p.activeComposer()
	doc, caret := editor.state()
	start, end := min(caret.Anchor, caret.Caret), max(caret.Anchor, caret.Caret)
	var row line
	var rows []line
	var chips []passageChip
	var run strings.Builder
	selectedRun := false
	column, rowIndex, number, wordEnd := 0, 0, 0, 0
	var cell, previousEnd tea.Position
	flushRun := func() {
		if run.Len() != 0 {
			row = append(row, span{text: run.String(), inverse: selectedRun})
			run.Reset()
		}
	}
	newLine := func() {
		if stop == nil {
			flushRun()
			rows = append(rows, row)
		}
		rowIndex, row, column = rowIndex+1, nil, 0
	}
	record := func(i int) {
		// A full row has no insertion cell, even before a hard break.
		if column >= width {
			newLine()
		}
		if stop != nil {
			stop(textedit.Cell{Row: rowIndex, Col: column})
		}
		if i == caret.Caret {
			cell = tea.Position{X: column, Y: rowIndex}
			if caret.End && previousEnd.Y < rowIndex {
				cell = previousEnd
			}
		}
	}
	for i, atom := range doc {
		value, text := atom.Text()
		var cells int
		var segment api.ReviewSegment
		if text {
			kind := clusterCell(value, composerCellWidth(value))
			switch {
			case kind == lineBreak:
				record(i)
				newLine()
				previousEnd = tea.Position{Y: rowIndex}
				continue
			case value == " " && column == width:
				// This separator consumes an offset, with no painted cell.
				record(i)
				previousEnd = tea.Position{Y: rowIndex}
				continue
			case kind == tabCell:
				wordEnd = i + 1
				if column+cellWidth(kind, column) > width {
					newLine()
				}
			case value != " " && i >= wordEnd:
				var wordCells int
				wordEnd = i
				for ; wordEnd < len(doc); wordEnd++ {
					word, ok := doc[wordEnd].Text()
					if !ok || word == " " || word == "\t" || word == "\n" || word == "\r\n" {
						break
					}
					wordCells += cellWidth(clusterCell(word, composerCellWidth(word)), 0)
				}
				if wordCells <= width && column+wordCells > width {
					newLine()
				}
			}
			value, cells = displayCell(value, kind, column)
		} else {
			segment, _ = atom.Segment()
			value = composerChipLabel(segment, width, &number)
			cells = ansi.StringWidth(value)
		}
		if column+cells > width && column > 0 {
			newLine()
		}
		record(i)
		if stop == nil {
			selected := p.focus == passageEditor && i >= start && i < end
			if text {
				if selected != selectedRun {
					flushRun()
				}
				selectedRun = selected
				run.WriteString(value)
			} else {
				flushRun()
				part := span{text: value, inverse: selected}
				if segment.Citation != nil || segment.ReviewComment != nil {
					part.under = ansi.UnderlineSingle
					chip := passageChip{x: p.startX + 2 + column, y: rowIndex, width: cells, quote: segment.ReviewComment}
					if segment.Citation != nil {
						chip.citation = *segment.Citation
					}
					chips = append(chips, chip)
				}
				row = append(row, part)
			}
		}
		column += cells
		previousEnd = tea.Position{X: min(column, width-1), Y: rowIndex}
	}
	record(len(doc))
	if stop != nil {
		return nil, cell, 0
	}
	newLine()
	top := min(editor.field.scroll, max(0, len(rows)-height), cell.Y)
	top = max(top, cell.Y-height+1)
	editor.field.scroll = top
	for _, mark := range chips {
		if mark.y >= top && mark.y < top+height {
			mark.y -= top
			p.chips = append(p.chips, mark)
		}
	}
	cell.Y -= top
	return rows[top:min(len(rows), top+height)], cell, top
}

func composerCellWidth(cluster string) int {
	if len(cluster) == 1 && cluster[0] >= ' ' && cluster[0] <= '~' {
		return 1
	}
	return ansi.StringWidth(cluster)
}

// Reserve the reading on the right before fitting the variable text at the left.
func frameLine(left line, right string, width int) line {
	right = ansi.Truncate(displaytext.SingleLine(right), max(0, width/2), "…")
	return fitFrameLine(left, line{{text: right, role: quietRole}}, width)
}

func fitFrameLine(left, right line, width int) line {
	rightWidth := right.width()
	room := width
	if rightWidth != 0 {
		room -= rightWidth + 1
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
	if rightWidth != 0 {
		out = append(out, span{text: strings.Repeat(" ", max(1, width-out.width()-rightWidth))})
		out = append(out, right...)
	}
	return out
}

func keyWords(hint string) line {
	if hint == "" {
		return nil
	}
	var result line
	for i, phrase := range strings.Split(hint, "·") {
		if i > 0 {
			result = append(result, span{text: " · ", role: quietRole})
		}
		key, rest, _ := strings.Cut(strings.TrimSpace(phrase), " ")
		result = append(result, span{text: key, bold: true})
		if rest != "" {
			result = append(result, span{text: " " + rest, role: quietRole})
		}
	}
	return result
}

func (p *passageView) paintHeading(place func(int, int, int, string)) {
	x := p.startX
	if p.previous != nil {
		label := ansi.Truncate("← "+displaytext.SingleLine(p.previous.reader.name), p.textW/4, "…")
		w := ansi.StringWidth(label)
		place(x, 0, w, p.ground.renderLine(line{{text: label, role: quietRole}}))
		p.pointerHits = append(p.pointerHits, passageHit{x, 0, w, pointerTarget{kind: pointerPassageBack, ref: p.previous.reader.ref, source: p.ref}, p.previous})
		x += w + 1
	}
	status := api.SignReady
	words := ""
	switch {
	case p.latest.Activity == "offline":
		status, words = api.SignUnknown, "offline · "
	case p.latestFailure != "":
		status = api.SignUnknown
	case p.hasOpenRequest():
		status = api.SignRequest
		if p.pendingHidden() {
			words = "needs an answer · "
		}
	case p.latest.CurrentRoot != "":
		status = api.SignWorking
	case p.latest.Revision == "":
		status = api.SignUnknown
	}
	left := line{signSpan(status), {text: " " + words, role: quietRole}, {text: displaytext.SingleLine(p.name), bold: true}}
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
	profile := ""
	if c := p.latest.Conversation; c != nil {
		profile = identity.Provider(c.Provider).Mark()
	}
	if r, ok := p.currentRecipient(); ok {
		profile = p.browser.profileIdentity(p.ref.Machine, r.Conversation.Provider, r.Profile).Mark()
	} else if r := p.local.Recipient; r != nil && r.valid(p.ref) && (p.latest.Conversation == nil || r.Conversation == *p.latest.Conversation) {
		profile = "last used " + p.browser.profileIdentity(p.ref.Machine, r.Conversation.Provider, r.Profile).Mark()
	}
	width := p.textW - (x - p.startX)
	place(x, 0, width, p.ground.renderLine(frameLine(left, profile, width)))
}

type composerKey uint8

const (
	composerEnter composerKey = 1 << iota
	composerTab
)

type composerAddress struct {
	row         line
	ink         role
	keys        composerKey
	selection   string
	suggestionX int
}

func (p *passageView) fitAddress(contract sendContract, typing bool, width int) composerAddress {
	type phrase struct {
		row line
		key composerKey
	}
	var phrases []phrase
	say := func(text string) {
		if text != "" {
			phrases = append(phrases, phrase{row: line{{text: displaytext.SingleLine(text), role: quietRole}}})
		}
	}
	bind := func(binding composerKey, key, verb string) {
		phrases = append(phrases, phrase{row: line{{text: key, bold: true}, {text: " " + verb, role: quietRole}}, key: binding})
	}
	var delivery effect
	var scope draftScope
	switch c := contract.(type) {
	case contractChild:
		return composerAddress{row: line{{text: "  question", role: quietRole}}, ink: quietRole}
	case contractInFlight:
		scope = c.scope
		if c.claimed {
			say("next message")
		} else {
			say("sending…")
		}
	case contractBlocked:
		scope = c.scope
		say(c.reason)
		if typing {
			if key, verb, ok := strings.Cut(c.recover, " "); ok {
				bind(0, key, verb)
			}
		}
	case contractEmpty:
		scope = c.scope
		if typing {
			switch {
			case c.suggestion != nil && width >= len(usePromptLabel):
				key, verb, _ := strings.Cut(usePromptLabel, " ")
				bind(composerTab, key, verb)
				bind(0, "esc", "dismiss")
			default:
				if c.slash {
					bind(0, "/", "commands")
				}
				if c.history {
					bind(0, "↑", "history")
				}
			}
		}
	case contractReady:
		scope = c.scope
		if typing {
			delivery = c.enter
			verb := [...]string{
				effectSend: "send", effectSendFresh: "send fresh", effectSteer: "steer",
				effectQueueFresh: "queue fresh turn", effectCompactSend: "compact and send",
				effectRunGoal: "run goal command", effectRunCompact: "compact", effectOpenAside: "ask aside",
				effectClearNext: "clear for next message", effectOpenUsage: "show usage limits",
				effectOpenFeedback: "send feedback", effectCheckDelivery: "check delivery",
			}[c.enter]
			if c.enter == effectSteer && p.latest.Conversation != nil && strings.EqualFold(p.latest.Conversation.Provider, "Claude") {
				verb += " or wait for next turn"
			}
			if verb != "" {
				bind(composerEnter, "enter", verb)
			}
			if c.tab == effectQueue {
				bind(composerTab, "tab", "queue")
				if delivery == effectNone {
					delivery = c.tab
				}
			}
		}
	}
	ink := quietRole
	switch delivery {
	case effectSend, effectSendFresh, effectCompactSend:
		ink = goldRole
	case effectSteer, effectQueueFresh, effectQueue:
		ink = frostRole
	}

	prefix := "  "
	if scope == scopeNote {
		prefix += "note"
		if len(phrases) != 0 {
			prefix += " · "
		}
	}
	if len(phrases) == 0 && scope != scopeNote {
		prefix = ""
	} else if len(phrases) != 0 && ansi.StringWidth(prefix)+phrases[0].row.width() > width {
		prefix = ""
	}
	leftWidth := ansi.StringWidth(prefix)
	for i, phrase := range phrases {
		if i > 0 {
			leftWidth += 3
		}
		leftWidth += phrase.row.width()
	}
	selection := sessionselection.New(p.latest.Model, p.latest.Effort)
	limit := min(32, width/2)
	fit := func(room int) string {
		label := fitSelection(selection, max(0, min(limit, room)))
		if effort := selection.Effort(); label == "…" || effort != "" && label != "effort "+effort && !strings.HasSuffix(label, " · "+effort) {
			return ""
		}
		return label
	}
	right := fit(limit)
	room := width
	if right != "" {
		room -= 1 + ansi.StringWidth(right)
	}
	for len(phrases) > 1 && leftWidth > room {
		leftWidth -= 3 + phrases[len(phrases)-1].row.width()
		phrases = phrases[:len(phrases)-1]
	}
	right = fit(width - leftWidth - 1)
	left := line{{text: prefix, role: quietRole}}
	var keys composerKey
	for i, phrase := range phrases {
		if i > 0 {
			left = append(left, span{text: " · ", role: quietRole})
		}
		if phrase.key != 0 {
			cells := phrase.row.width()
			if phrase.key == composerEnter {
				cells = ansi.StringWidth(phrase.row[0].text) + 1 // Enter alone can keep a shortened verb.
			}
			if left.width()+cells <= width {
				keys |= phrase.key
			}
		}
		left = append(left, phrase.row...)
	}
	return composerAddress{
		row: frameLine(left, right, width), ink: ink, keys: keys,
		selection: right, suggestionX: ansi.StringWidth(prefix),
	}
}

func (p *passageView) paintComposer(bottom int, typing bool, stage func(int, string)) (int, *tea.Cursor) {
	lip := 0
	if p.height >= 24 {
		lip = 1
	}
	var suggestion *api.ReviewPromptSuggestion
	footY, ink := bottom-1, quietRole
	if p.modelOpen() {
		footY -= 2
		for i, row := range p.modelFoot(p.textW) {
			stage(footY+i, p.ground.renderLine(row.filled(p.ground.raise, p.textW)))
		}
	} else {
		contract := p.composerContract()
		address := p.fitAddress(contract, typing, p.textW)
		ink = address.ink
		if scope := p.modelScope(); address.selection != "" && scope.epoch != "" && p.terminalDrawer == nil {
			address.row[len(address.row)-1].under = ansi.UnderlineSingle
			cells := ansi.StringWidth(address.selection)
			p.pointerHits = append(p.pointerHits, passageHit{x: p.startX + p.textW - cells, y: footY, width: cells,
				target: pointerTarget{kind: pointerPassageModel, source: p.ref, modelScope: scope, value: address.selection}})
		}
		if c, ok := contract.(contractEmpty); ok && address.keys&composerTab != 0 {
			suggestion = c.suggestion
			p.pointerHits = append(p.pointerHits, passageHit{x: p.startX + address.suggestionX, y: footY, width: len(usePromptLabel),
				target: pointerTarget{kind: pointerUsePrompt, source: p.ref, value: suggestion.RunID}})
		}
		stage(footY, p.ground.renderLine(address.row.filled(p.ground.raise, p.textW)))
	}

	var names []string
	for _, file := range p.composerDraft().files {
		name := file.Descriptor.Name + preparationLabel(file.Descriptor, file.SourceName, file.FileOnly)
		if file.stashUsable(p.latest.EnvironmentID, p.now()) != nil {
			name += " (reattach)"
		}
		names = append(names, name)
	}
	attachments := 0
	if len(names) != 0 {
		attachments++
	}
	offer := p.currentPastedFiles()
	if footY <= 2+lip+attachments {
		// Keep the heading and a draft row before the transient invitation.
		offer = nil
	}
	if offer != nil {
		attachments++
	}
	width := p.textW - 2
	limit := max(1, p.height/3-lip-1-attachments)
	rows, cell, top := p.layoutComposer(width, limit, nil)
	if suggestion != nil {
		p.promptHit = promptHint{
			text: *suggestion, epoch: p.latest.Epoch,
			thread: api.ReviewThreadRef{EnvironmentID: p.latest.EnvironmentID, ThreadID: p.latest.Conversation.Thread},
		}
		text := displaytext.SingleLine(suggestion.Text)
		if p.ground.noColor {
			text = "suggestion · " + text
		}
		rows = []line{{{text: ansi.Truncate(text, width, "…"), role: faintRole, italic: true}}}
	}
	y := footY - len(rows)
	if !p.modelOpen() && (p.child == nil || p.child.editable()) {
		p.composerHit = composerHit{image.Rect(p.startX+2, y, p.startX+2+width, footY), top, p.activeComposer().segments}
	}
	p.composerY = y - attachments - lip
	if lip != 0 {
		pigment := p.ground.pigments[ink]
		if p.ground.raise != nil {
			pigment = mix(color.NRGBAModel.Convert(p.ground.raise).(color.NRGBA), color.NRGBAModel.Convert(pigment).(color.NRGBA), 40)
		}
		stage(p.composerY, p.ground.renderLine(line{{text: strings.Repeat("▔", p.textW), role: ink, foreground: pigment, background: p.ground.raise}}))
	}
	if offer != nil {
		label := "attach file"
		if len(offer.paths) > 1 {
			label = "attach files"
		}
		pos := y - attachments
		stage(pos, p.ground.renderLine(line{{text: "  "}, {text: label, under: ansi.UnderlineSingle}, {text: " · pasted as text", role: quietRole}}.filled(p.ground.raise, p.textW)))
		p.pointerHits = append(p.pointerHits, passageHit{x: p.startX + 2, y: pos, width: len(label),
			target: pointerTarget{kind: pointerAttachPasted, source: p.ref, paste: offer}})
	}
	if len(names) != 0 {
		stage(y-1, p.ground.renderLine(line{{text: "  " + displaytext.SingleLine(strings.Join(names, ", ")), role: quietRole}}.filled(p.ground.raise, p.textW)))
	}
	rail := "▏ "
	if typing {
		rail = "▌ "
	}
	for i, row := range rows {
		row = append(line{{text: rail, role: ink}}, row...)
		stage(y+i, p.ground.renderLine(row.filled(p.ground.raise, p.textW)))
	}
	for i := range p.chips {
		p.chips[i].y += y
	}
	if !typing {
		return p.composerY, nil
	}
	cell.X += p.startX + 2
	cell.Y += y
	var gold color.Color
	if !p.ground.noColor {
		gold = p.ground.pigments[goldRole]
	}
	return p.composerY, &tea.Cursor{Position: cell, Color: gold, Shape: tea.CursorBar}
}
