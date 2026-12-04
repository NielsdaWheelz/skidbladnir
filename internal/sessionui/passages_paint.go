package sessionui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
	"github.com/clipperhouse/uax29/v2/graphemes"
)

func (p *passageView) View() tea.View {
	p.figureButton = passageFigureButton{}
	p.readPainted, p.appPainted = "", ""
	p.rootPainted = false
	if p.diff != nil {
		p.paintCodeQuotes()
		view := p.diff.View()
		view.ReportFocus = true
		return view
	}
	content := p.paint()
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
	button := p.figureButton
	hits := p.familyShelf.hits
	prompt := p.promptHit
	x, width, heading, files := p.shelfX, p.gitShelfWidth, p.gitHeadingY, p.gitFiles
	folder, generation := "", p.gitReview
	if p.checkout != nil {
		folder = p.checkout.Folder
	}
	var shell shellViewport
	if p.terminalDrawer != nil {
		shell = p.terminalDrawer.painted
	}
	view.OnMouse = func(msg tea.MouseMsg) tea.Cmd {
		p.shellHit = shell
		mouse := msg.Mouse()
		p.familyShelf.painted = hitFamily(hits, mouse.X, mouse.Y)
		p.gitHit = nil
		p.clickedFigure = nil
		click, ok := msg.(tea.MouseClickMsg)
		p.promptClick = promptHint{}
		if ok && click.Button == tea.MouseLeft && button.figure.Kind == "html" && click.Y == button.y && click.X >= button.x && click.X < button.x+button.width {
			p.clickedFigure = &button
			return nil
		}
		if ok && click.Button == tea.MouseLeft && prompt.width > 0 && click.Y == prompt.y &&
			click.X >= prompt.x && click.X < prompt.x+prompt.width {
			p.promptClick = prompt
		}
		if ok && click.Button == tea.MouseLeft && click.X >= x && click.X < x+width {
			if file, listed := files[click.Y]; listed || click.Y == heading {
				p.gitHit = &passageCheckoutHit{folder: folder, generation: generation, file: file}
			}
		}
		return nil
	}
	return view
}

func (p *passageView) paint() string {
	p.promptHit = promptHint{}
	p.shelfX, p.copyY, p.composerY = -1, -1, -1
	p.familyShelf.hits = nil // the last flushed view retains its own hit map
	p.rows, p.chips, p.shelfRows = nil, nil, 0
	p.gitFiles, p.gitHeadingY, p.gitShelfWidth = nil, -1, 0
	p.startX, p.startY = 1, 2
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
		p.startX = 1
		p.shelfX = -1
	}
	p.textW = max(1, p.width-rail-2)
	if p.height < 8 || p.width < 12 {
		return ""
	}

	lines := make([]string, p.height)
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
	}
	stage := func(y int, s string) { place(p.startX, y, p.textW, s) }
	bold := ansi.Style{}.Bold()
	dim := ansi.Style{}.Faint()
	title, compactIdentity := "", ""
	if c := p.latest.Conversation; c != nil {
		title = c.Provider
	}
	if r, ok := p.currentRecipient(); ok {
		title, compactIdentity = r.Conversation.Provider+" · "+r.Label, r.Profile
	} else if r := p.local.Recipient; r != nil && r.valid(p.ref) && (p.latest.Conversation == nil || r.Conversation == *p.latest.Conversation) {
		title, compactIdentity = r.Conversation.Provider+" · last used "+r.Label, "last used "+r.Profile
	}
	status := ""
	if inspection := p.window.WorkInspection; inspection != nil {
		status = inspection.Kind + " inspection"
	} else if p.window.WorkID != "" {
		status = "work output " + p.window.WorkID
	} else if p.latestFailure != "" {
		status = p.latestFailure
	} else if p.latest.Activity == "offline" {
		status = "offline"
	} else if p.workCurrent && p.hasBlockingInteraction() {
		status = "needs an answer"
	} else if !p.workCurrent && p.latest.Revision == "" {
		status = "opening…"
	} else if p.latest.Activity != "" && p.workCurrent {
		status = p.latest.Activity
	}
	if status != "" {
		status = ansi.Truncate(displaytext.SingleLine(status), max(15, p.textW/2), "…")
		room := max(0, p.textW-ansi.StringWidth(status)-3)
		if compactIdentity != "" && ansi.StringWidth(title) > room {
			title = compactIdentity
		}
		title = ansi.Truncate(displaytext.SingleLine(title), room, "…")
		if title != "" {
			title += " · "
		}
		title += status
	}
	if s := p.latest.Lifecycle; s != nil && s.State != "active" {
		title += " · " + lifecycleLabel(s)
	}
	if p.name != "" {
		if title != "" {
			title += " · "
		}
		title += p.name
	}
	if issues := p.latest.Issues; len(issues) > 0 {
		title += " · " + issues[0].Scope + issues[0].DisplayKey + " " + issues[0].Title
		if len(issues) > 1 {
			title += fmt.Sprintf(" (+%d)", len(issues)-1)
		}
	}
	stage(0, bold.Styled(displaytext.SingleLine(title)))
	if p.previous != nil {
		label := "← " + displaytext.SingleLine(p.previous.reader.name)
		stage(1, dim.Styled(label))
		p.familyShelf.hits = append(p.familyShelf.hits, passageHit{p.startX, 1, min(p.textW, ansi.StringWidth(label)), pointerTarget{kind: pointerPassageBack, ref: p.previous.reader.ref, source: p.ref}, p.previous})
	} else if rail != compositor.SideColumns && p.browser != nil {
		parent, _, _ := p.browser.familyLines(p.ref)
		if len(parent) > 0 {
			p.drawFamily(p.startX, 1, p.textW, parent, place, false)
		}
	}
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
		stage(p.height-2, hint)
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
		stage(p.height-1, "↑↓ scroll · esc back")
		return strings.Join(lines, "\n")
	}
	if p.attachmentPicker != nil {
		p.paintAttachments(stage)
		return strings.Join(lines, "\n")
	}
	if p.answer != nil {
		if p.answerForm != nil {
			p.answerForm.paint(p.answerFormOffer(), stage, p.height-2, p.textW)
			return strings.Join(lines, "\n")
		}
		if p.answer.ResponseMode == "message" {
			p.paintMessageQuestion(stage)
			return strings.Join(lines, "\n")
		}
		heading, details, _ := strings.Cut(p.answer.Message, "\n")
		titleLines := wrapped(heading, p.textW)
		stage(3, bold.Styled(titleLines[0]))
		content := strings.TrimSpace(details + "\n" + p.answer.Instructions)
		answerRow := p.height - 3
		if p.editingChoiceNote() {
			answerRow--
		}
		files := p.questionDraft().Files
		if len(files) != 0 {
			answerRow--
		}
		choices := p.answer.Choices
		room := max(0, answerRow-4)
		// Keep the selectable options in view even when a request has lengthy instructions.
		row := 4
		detailLines := titleLines[1:]
		if content != "" {
			detailLines = append(detailLines, wrapped(content, p.textW)...)
		}
		detailRoom := room - min(len(choices), (room+1)/2)
		p.answerTop = min(p.answerTop, max(0, len(detailLines)-detailRoom))
		summary := ""
		if len(detailLines) > detailRoom {
			if detailRoom > 0 {
				summary = fmt.Sprintf("details %d–%d of %d", p.answerTop+1, p.answerTop+detailRoom, len(detailLines))
			} else {
				summary = "enlarge terminal for details"
			}
		}
		if p.answer.WorkID != "" {
			if summary != "" {
				summary += " · "
			}
			summary += "work " + displaytext.SingleLine(p.answer.WorkID)
		}
		stage(2, dim.Styled(ansi.Truncate(summary, p.textW, "…")))
		for _, line := range detailLines[p.answerTop:min(len(detailLines), p.answerTop+detailRoom)] {
			stage(row, line)
			row++
		}
		visible := min(len(choices), max(0, answerRow-row))
		first := min(max(0, p.answerChoice-visible+1), len(choices)-visible)
		for i, choice := range choices[first : first+visible] {
			label := ansi.Truncate(displaytext.SingleLine(choice), max(1, p.textW-2), "…")
			if first+i == p.answerChoice {
				stage(row, bold.Styled("› "+label))
			} else {
				stage(row, "  "+label)
			}
			row++
		}
		hints := "esc returns"
		if len(detailLines) > detailRoom {
			hints = "pgup/pgdn details · " + hints
		}
		if len(p.answerPanels()) > 1 {
			hints += " · ctrl+n next request"
		}
		if attempt := p.answerAttempt(); attempt != nil || p.answerFeedback != "" {
			label := p.answerFeedback
			if label == "" {
				switch {
				case p.answerBusy == attempt.Answer.ActionID:
					label = "checking answer…"
				case attempt.Recorded:
					label = "answer recorded · full response unconfirmed"
					if p.workCurrent && p.candidatePage() && p.latest.Epoch != "" && p.latest.Epoch != attempt.Answer.Epoch &&
						p.latest.Target != nil && sameAnswerConversation(attempt.Answer.Target, *p.latest.Target) {
						label = "answer recorded · full response unconfirmed after worker replacement"
					}
				default:
					label = "answer outcome unknown"
				}
			}
			if attempt != nil && p.workCurrent && p.candidatePage() && p.answerBusy == "" &&
				p.latest.Target != nil && sameAnswerConversation(attempt.Answer.Target, *p.latest.Target) {
				hints = "r checks original receipt · " + hints
			}
			stage(p.height-3, displaytext.SingleLine(label))
			stage(p.height-2, hints)
			return strings.Join(lines, "\n")
		}
		if p.answer.AnswerUnavailableReason != "" {
			stage(p.height-3, displaytext.SingleLine(p.answer.AnswerUnavailableReason))
			stage(p.height-2, hints)
			return strings.Join(lines, "\n")
		}
		if !p.answerManaged {
			stage(p.height-3, "reconnect to the live conversation to answer")
			stage(p.height-2, hints)
			return strings.Join(lines, "\n")
		}
		label, answer := "answer", "no answer options available"
		if p.editingAnswerText() {
			answer = p.answerText
		}
		if len(p.answer.Choices) != 0 {
			switch {
			case p.editingAnswerText() && !p.editingChoiceNote():
				label = "custom answer"
			case p.answerChoice >= 0:
				answer = p.answer.Choices[p.answerChoice]
			default:
				answer = "choose an answer"
				if p.answer.Form == nil && p.answer.AllowsText {
					answer += " or write a custom answer"
				}
			}
			hints = "↑↓ choice · " + hints
		}
		if p.editingAnswerText() && (strings.TrimSpace(p.answerText) != "" || len(files) > 0) || p.answerChoice >= 0 && p.answerChoice < len(p.answer.Choices) {
			hints = "enter confirms · " + hints
		}
		if p.questionAllowsFiles() {
			hints = "alt+f question files · " + hints
		}
		if p.answer.AllowsSkip && len(files) == 0 {
			hints = "alt+s skips · " + hints
		}
		if len(files) != 0 {
			stage(answerRow+1, ansi.Truncate("files · "+displaytext.SingleLine(questionFileNames(files)), p.textW, "…"))
		}
		if p.notice != "" {
			stage(p.height-1, displaytext.SingleLine(p.notice))
		} else if p.answerBusy != "" {
			stage(p.height-1, "uploading question files…")
		}
		if p.answer.Form != nil {
			label = displaytext.SingleLine(p.answer.Form.Label)
			if actionFormSupported(p.answerFormOffer()) {
				hints = "f fill form · " + hints
			} else {
				answer = "unsupported form"
			}
		}
		stage(answerRow, label+"  "+displaytext.SingleLine(answer))
		if p.editingChoiceNote() {
			stage(p.height-3, "optional note  "+displaytext.SingleLine(p.answerText))
		}
		stage(p.height-2, hints)
		return strings.Join(lines, "\n")
	}
	if selected := p.promptEdit; selected != nil {
		stage(2, bold.Styled("edit from here?"))
		row := 4
		choices := []string{"rewind chat to before this message. its prompt and attachments return to your draft.", "enter  rewind chat and keep files"}
		if selected.restoreFiles {
			choices = append(choices, "r  restore files too, including your edits. restored changes become unstaged.")
		}
		choices = append(choices, "esc  cancel")
		for _, line := range choices {
			for _, part := range wrapped(line, max(1, p.textW)) {
				stage(row, part)
				row++
			}
			row++
		}
		return strings.Join(lines, "\n")
	}
	if p.speechConfirm || p.speech != nil {
		stage(2, bold.Styled("dictate on this mac"))
		if p.speechConfirm {
			stage(4, "apple speech transcribes locally. the first use may download a language model.")
			stage(p.height-2, "enter starts the microphone · esc returns")
		} else if p.speech.cleaning {
			stage(4, "cleaning the transcript on this mac…")
			stage(p.height-2, "esc keeps the original")
		} else if p.speech.finishing {
			stage(4, "transcribing on this mac…")
			stage(p.height-2, "esc discards")
		} else if p.speech.recording {
			stage(4, "recording · five minute limit")
			stage(p.height-2, "enter finishes · esc discards")
		} else {
			stage(4, "preparing local speech and microphone access…")
			stage(p.height-2, "esc cancels")
		}
		return strings.Join(lines, "\n")
	}
	if p.speechText != "" {
		stage(2, bold.Styled("review dictation"))
		rows := wrapped(displaytext.SingleLine(p.speechText), p.textW)
		hint := p.dictationHint()
		room := max(1, p.height-8-len(hint))
		start := min(p.speechTop, max(0, len(rows)-room))
		for i, row := range rows[start:min(len(rows), start+room)] {
			stage(4+i, row)
		}
		for i, line := range hint {
			stage(p.height-3-len(hint)+i, line)
		}
		stage(p.height-2, "enter inserts at caret · esc discards · ↑↓ scroll")
		stage(p.height-1, displaytext.SingleLine(p.notice))
		return strings.Join(lines, "\n")
	}
	if p.lifecycle != nil {
		for i, v := range p.lifecycle.lines() {
			stage(2+i, v)
		}
		return strings.Join(lines, "\n")
	}
	if len(p.switchChoices) != 0 {
		stage(2, bold.Styled("switch provider"))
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
		stage(p.height-1, "↑↓ profile · enter switch · esc cancel")
		return strings.Join(lines, "\n")
	}
	if p.detail != nil {
		p.paintDetail(stage)
		return strings.Join(lines, "\n")
	}
	if p.work != nil && p.threadPicker == nil {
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
	if p.shortcutsOpen {
		stage(2, bold.Styled("conversation actions"))
		choices := p.shortcuts()
		for i, choice := range choices {
			stage(4+i, string(choice.key)+"   "+choice.label)
		}
		if p.workCurrent && slices.Contains(p.latest.Capabilities, api.ReviewSideChatCapability) {
			stage(5+len(choices), "type /side in the composer to start a side chat")
		}
		stage(p.height-2, "press a letter to select · esc returns")
		return strings.Join(lines, "\n")
	}
	caption := "message"
	if p.note {
		caption = "main draft kept · send or queue this note to the agent"
		if !p.workCurrent {
			caption = "follow-up note · main draft kept"
			if (len(p.local.Note) != 0 || len(p.local.NoteAttachments) != 0) && p.journalSaved && !p.localUnavailable {
				caption = "follow-up note · saved on this device"
			}
		}
	} else if editor := p.latest.Editor; editor != nil && editor.PendingClaimed || p.local.WaitRevision != 0 ||
		p.local.Delivery != nil && p.local.Delivery.Scope == "main" {
		caption = "next message"
	}
	if p.child != nil && p.focus == passageEditor {
		stage(2, bold.Styled("new session"))
		child := p.childLines()
		if p.child.preview || p.child.Trust != nil {
			for i, text := range child {
				if 4+i >= p.height-2 {
					break
				}
				stage(4+i, displaytext.SingleLine(text))
			}
			if p.notice != "" {
				stage(p.height-1, p.notice)
			}
			return strings.Join(lines, "\n")
		}
		for i, text := range child {
			stage(4+i, displaytext.SingleLine(text))
		}
		caption = "question"
	} else {
		if files := *p.composerAttachments(p.note); len(files) != 0 {
			names := make([]string, 0, len(files))
			for _, file := range files {
				name := file.Descriptor.Name + preparationLabel(file.Descriptor, file.SourceName, file.FileOnly)
				if file.stashUsable(p.latest.EnvironmentID, time.Now()) != nil {
					name += " (reattach)"
				}
				names = append(names, name)
			}
			caption += " · " + strings.Join(names, ", ")
		}
		if p.workCurrent && p.cwd != "" && rail != compositor.SideColumns {
			stage(p.startY, dim.Styled(displaytext.SingleLine(p.cwd)))
			p.startY++
		}
		if p.window.OmittedBefore {
			stage(p.startY, "unavailable text before this window")
			p.startY++
		}
		gaps := p.window.Gaps
		if p.follow && len(gaps) == 0 {
			gaps = p.latest.Gaps
		}
		if len(gaps) != 0 {
			stage(p.startY, displaytext.SingleLine("conversation incomplete · "+strings.ReplaceAll(strings.Join(gaps, ", "), "_", " ")))
			p.startY++
		}
		height := max(0, p.height-8-p.startY)
		p.rootPainted = height > 0 && p.window.WorkID == "" && p.window.WorkInspection == nil
		if inspection := p.window.WorkInspection; inspection != nil {
			lines := workInspectionLines(inspection, p.textW)
			p.inspectionTop = min(p.inspectionTop, max(0, len(lines)-height))
			for i, line := range lines[p.inspectionTop:min(len(lines), p.inspectionTop+height)] {
				stage(p.startY+i, line)
			}
		} else if len(p.book.page.Blocks) > 0 && height > 0 {
			window := p.book.window(p.textW-p.speakerWidth(), p.book.top, height-1)
			top := window.rowOf(p.book.top)
			if p.follow {
				top = max(0, len(window)-height)
			}
			// Card captions map to the end of the source span. They never
			// enter the selectable text or move a later conversation item.
			var captions map[int]string
			for _, span := range window[top:min(len(window), top+height)] {
				p.rows = append(p.rows, span)
				block := p.book.page.Blocks[span.block]
				if q := block.MessageQuestion; q != nil && !block.MoreInItem && span.end == len(block.VisibleText) {
					if captions == nil {
						captions = make(map[int]string)
					}
					captions[len(p.rows)] = messageQuestionCardLabel(q)
					p.rows = append(p.rows, blockSpan{span.block, span.end, span.end})
				}
			}
			skipped := 0
			if p.follow {
				skipped = max(0, len(p.rows)-height)
			}
			p.rows = p.rows[skipped:min(len(p.rows), skipped+height)]
			if p.follow {
				p.startY += height - len(p.rows)
			}
			if len(p.rows) > 0 && !p.blurred && p.window.WorkID == "" && p.follow {
				p.readPainted = p.window.ReadRevision
				if lifecycle := p.window.Lifecycle; lifecycle != nil && lifecycle.Read != nil {
					for _, span := range p.rows {
						block := p.book.page.Blocks[span.block]
						if block.Sealed && block.Source.Turn == lifecycle.LatestRunID && (block.Source.ItemKind == "assistant" || block.Source.ItemKind == "agentMessage" || block.Source.ItemKind == "plan") {
							p.appPainted = lifecycle.CompletedRevision
							break
						}
					}
				}
			}
			for row, span := range p.rows {
				y := p.startY + row
				gutter := p.speakerWidth()
				if caption := captions[skipped+row]; caption != "" {
					place(p.startX+gutter, y, p.textW-gutter, dim.Styled(caption))
					continue
				}
				if gutter > 0 && span.start == 0 {
					block := p.book.page.Blocks[span.block]
					source := block.Source
					label := ""
					switch {
					case block.Warning:
						label = "warning"
					case source.IsPrompt():
						label = "you"
					case source.IsReply():
						label = strings.ToLower(source.Provider)
					case source.ItemKind == "warning" || source.ItemKind == "error":
						label = source.ItemKind
					}
					place(p.startX, y, gutter-1, dim.Styled(label))
				}
				place(p.startX+gutter, y, p.textW-gutter, p.line(span, y))
			}
		}
	}

	labelY := p.height - 6
	p.composerY = labelY
	stage(labelY, dim.Styled(displaytext.SingleLine(caption)))
	for i, text := range p.composer(p.textW, labelY+1, 3) {
		stage(labelY+1+i, text)
	}
	if p.copy != "" && p.window.WorkInspection == nil {
		p.copyY = p.height - 2
		hint := ansi.Style{}.UnderlineStyle(ansi.UnderlineSingle).Styled("copy")
		if p.focus == passageConversation && p.selectedOutputBlock() != nil {
			hint += " · o output actions"
		}
		stage(p.copyY, hint)
	} else if p.focus == passageShelf && p.familyShelf.tree == nil && p.familyShelf.selected.kind == 0 && len(p.shelf) > 0 {
		stage(p.height-2, dim.Styled("q quote  n note  a ask  j jump  x remove"))
	} else if p.focus == passageConversation && p.window.WorkInspection != nil {
		stage(p.height-2, dim.Styled("↑↓/pgup/pgdn read · r refresh inspection · esc back"))
	} else if app := p.selectedApp(); p.focus == passageConversation && app != nil {
		hint := "v open app · " + displaytext.SingleLine(app.Title)
		if !localAppViewerAvailable() {
			hint = "app · " + displaytext.SingleLine(app.Title) + " · no supported viewer"
		} else if p.appViewer != nil {
			hint = "v close app viewer"
		}
		stage(p.height-2, dim.Styled(hint))
	} else if p.focus == passageConversation && p.selectedForkTurn() != "" {
		hint := "f fork through this turn"
		if p.selectedOutputBlock() != nil {
			hint = "o output actions · " + hint
		}
		if p.selectedPrompt() != nil {
			hint = "e edit from here · " + hint
		}
		if p.selectedDetailBlock() != nil {
			hint = p.detailLabel(hint + " · d ")
		}
		stage(p.height-2, dim.Styled(hint))
	} else if p.focus == passageConversation && p.selectedOutputBlock() != nil {
		stage(p.height-2, dim.Styled("o output actions · pgup/pgdn read · esc back"))
	} else if p.focus == passageConversation && p.selectedDetailBlock() != nil {
		stage(p.height-2, dim.Styled(p.detailLabel("d ")+" · pgup/pgdn read · esc back"))
	} else if p.focus == passageConversation && p.window.WorkID != "" {
		stage(p.height-2, dim.Styled("pgup/pgdn read · r latest work output · esc back"))
	} else if p.focus == passageEditor && p.child == nil {
		hint := p.deliveryHints()
		if p.promptHit.text.RunID != "" {
			hint = usePromptLabel + " · esc dismiss"
			p.promptHit.x, p.promptHit.y, p.promptHit.width = p.startX, p.height-2, min(p.textW, len(usePromptLabel))
		}
		if p.latestFailure != "" || p.latest.Activity == "offline" {
			hint = "retrying · sending unavailable"
			if p.note {
				hint = "reconnect to send · option+n main draft"
			}
		}
		stage(p.height-2, dim.Styled(displaytext.SingleLine(hint)))
	}
	if caption := p.triage.caption(); caption != "" {
		stage(p.height-1, "ctrl-z  "+caption)
	} else if p.notice != "" {
		stage(p.height-1, displaytext.SingleLine(p.notice))
	} else if p.hasBlockingInteraction() {
		stage(p.height-1, "agent needs an answer · option+i")
	} else if len(p.pageInteractions()) != 0 {
		stage(p.height-1, "optional question · alt+i answer")
	} else if len(p.answerPanels()) != 0 {
		stage(p.height-1, "answer receipts · option+i")
	} else if editor := p.latest.Editor; editor != nil && editor.Pending != "" {
		if editor.PendingClaimed {
			stage(p.height-1, "sending…")
		} else {
			stage(p.height-1, "draft waiting to send · option+enter retry · option+x cancel")
		}
	}
	if p.shelfX >= 0 {
		width := p.shelfWidth()
		shelfLine := func(y int, text string) { place(p.shelfX, y, width, ansi.Truncate(text, width, "…")) }
		header, bottom := 1, labelY
		if rail == compositor.SideColumns {
			bottom = p.height
			if p.familyShelf.tree != nil && p.drawFamilyTree(width, place) {
				return strings.Join(lines, "\n")
			}
			header = p.drawCheckoutShelf(width, bottom, place)
		}
		if len(p.shelf) == 0 {
			return strings.Join(lines, "\n")
		}
		shelfLine(header, bold.Styled("selections"))
		p.shelfY = header + 2
		p.shelfRows = min(len(p.shelf), max(0, bottom-p.shelfY))
		p.shelfFirst = max(0, p.row-p.shelfRows+1)
		for i := range p.shelfRows {
			index := p.shelfFirst + i
			label := fmt.Sprintf("%d  %s", index+1, displaytext.SingleLine(p.shelf[index].Text))
			if index == p.row && p.focus == passageShelf && p.familyShelf.selected.kind == 0 {
				label = ansi.Style{}.Reverse(true).Styled(label)
				if p.browser != nil && p.browser.ground.noColor {
					place(p.shelfX-1, p.shelfY+i, 1, "▌")
				}
			}
			shelfLine(p.shelfY+i, label)
		}
	}
	return strings.Join(lines, "\n")
}

func (p *passageView) speakerWidth() int {
	if p.textW < 32 {
		return 0
	}
	return 8
}

func (p *passageView) line(row blockSpan, y int) string {
	block := p.book.page.Blocks[row.block]
	index := p.book.blockCells(row.block)
	lo, hi := p.book.sorted()
	selected := p.drag || p.copy != "" || p.reveal != nil || p.jumpBack || p.focus == passageConversation
	style := ansi.Style{}.Reverse(true)
	var text strings.Builder
	var binding api.ReviewBinding
	if p.window.WorkID == "" {
		binding = p.bindings[api.ReviewBindingItem{Turn: block.Source.Turn, Item: block.Source.Item}]
	}
	column := 0
	for start := row.start; start < row.end; {
		end := index.next(start)
		shown, width := displayCell(block.VisibleText[start:end], index[start], column)
		if selected && comparePos(lo, bookPos{row.block, start}) <= 0 && comparePos(bookPos{row.block, start}, hi) < 0 {
			shown = style.Styled(shown)
		}
		if len(binding.Markers) == len(binding.Citations) {
			for i, marker := range binding.Markers {
				relative := marker - block.StartByte
				if relative < 0 {
					continue
				}
				label := fmt.Sprintf("[%d]", i+1)
				if start >= relative && start < relative+len(label) && relative+len(label) <= len(block.VisibleText) &&
					block.VisibleText[relative:relative+len(label)] == label {
					shown = ansi.Style{}.UnderlineStyle(ansi.UnderlineSingle).Styled(shown)
					p.chips = append(p.chips, passageChip{x: p.startX + p.speakerWidth() + column, y: y, width: width, citation: binding.Citations[i]})
					break
				}
			}
		}
		text.WriteString(shown)
		column += width
		start = end
	}
	rendered := text.String()
	if block.Source.Kind == "pane-output" && block.Source.ItemKind == "sessionBoundary" {
		return ansi.Style{}.Faint().Italic(true).Styled(rendered)
	}
	if block.Source.IsPrompt() {
		return ansi.Style{}.Bold().Styled(rendered)
	}
	if block.Source.Kind == "item" && !block.Source.IsReply() {
		return ansi.Style{}.Faint().Styled(rendered)
	}
	return rendered
}

func (p *passageView) composer(width, y, height int) []string {
	if hint := p.promptSuggestion(); hint != nil {
		p.promptHit = promptHint{
			text: *hint, epoch: p.latest.Epoch,
			thread: api.ReviewThreadRef{EnvironmentID: p.latest.EnvironmentID, ThreadID: p.latest.Conversation.Thread},
		}
		text := hint.Text
		if p.browser.ground.noColor {
			text = "suggestion · " + text
		}
		lines := wrapped(" "+text, width)
		lines = lines[:min(len(lines), height)]
		for i, line := range lines {
			if i == 0 {
				lines[i] = ansi.Style{}.Reverse(true).Styled(" ") + ansi.Style{}.Faint().Italic(true).Styled(strings.TrimPrefix(line, " "))
			} else {
				lines[i] = ansi.Style{}.Faint().Italic(true).Styled(line)
			}
		}
		return lines
	}
	current, caret := p.editorText()
	start, end := p.editorRange()
	var row strings.Builder
	var lines []string
	var chips []passageChip
	at, column, number, caretRow := 0, 0, 0, 0
	cursor := ansi.Style{}.Reverse(true)
	chip := ansi.Style{}.UnderlineStyle(ansi.UnderlineSingle)
	newLine := func() {
		lines = append(lines, row.String())
		row.Reset()
		column = 0
	}
	write := func(value string, cellWidth int, cite *api.ReviewCitation, quote *api.ReviewComment) {
		if column+cellWidth > width && column > 0 {
			newLine()
		}
		style := ansi.Style{}
		if cite != nil {
			style = chip
			chips = append(chips, passageChip{x: p.startX + column, y: len(lines), width: cellWidth, citation: *cite})
		} else if quote != nil {
			style = chip
			chips = append(chips, passageChip{x: p.startX + column, y: len(lines), width: cellWidth, quote: quote})
		}
		if p.focus == passageEditor && at >= start && at < end {
			style = style.Reverse(true)
		}
		if at == *caret {
			caretRow = len(lines)
			if p.focus == passageEditor {
				style = style.Reverse(true)
			}
		}
		row.WriteString(style.Styled(value))
		column += cellWidth
		at++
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
				if at == *caret {
					caretRow = len(lines)
					if p.focus == passageEditor {
						row.WriteString(cursor.Styled(" "))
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
			mark.y += y - top
			p.chips = append(p.chips, mark)
		}
	}
	return lines[top:min(len(lines), top+height)]
}
