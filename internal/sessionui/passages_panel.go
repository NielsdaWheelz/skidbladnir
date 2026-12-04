package sessionui

import (
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"image/color"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

// The pointer refers to the offer whose bytes were actually painted. Reusing
// its screen row for another request cannot transfer the user's click.
type answerHit struct {
	offer  *api.ReviewInteraction
	choice int
}

type passagePanel struct {
	title, hint, status string
	rows                []line
	cursor              int
	fill                color.Color
	choices             map[int]answerHit
}

func (p *passageView) bottomPanel() *passagePanel {
	if p.shortcutsOpen {
		panel := &passagePanel{title: "actions", hint: "↑↓ choose · enter run · esc back", fill: p.ground.raise}
		actions := p.shortcuts()
		selected := slices.IndexFunc(actions, func(a passageShortcut) bool { return a.id() == p.panelChoice })
		if selected < 0 && len(actions) > 0 {
			selected = 0
			p.panelChoice = actions[0].id()
		}
		for i, a := range actions {
			lead := "  "
			if i == selected {
				lead = "› "
			}
			letter := "  "
			if a.key != 0 {
				letter = string(a.key) + " "
			}
			panel.rows = append(panel.rows, frameLine(line{{text: lead + letter, role: quietRole}, {text: a.label, bold: i == selected}}, a.chord, p.textW))
		}
		panel.cursor = selected
		return panel
	}
	q := p.answer
	if q == nil {
		return nil
	}
	if p.answerForm != nil {
		panel := p.answerForm.panel(p.answerFormOffer(), p.textW)
		panel.title = "? " + panel.title
		panel.fill = p.ground.ask
		return panel
	}
	if q.ResponseMode == "message" {
		return p.messageQuestionPanel()
	}
	title, details, _ := strings.Cut(q.Message, "\n")
	heading := wrapped(displaytext.SingleLine(title), max(1, p.textW-3))
	panel := &passagePanel{title: "? " + heading[0], hint: "option+i draft", fill: p.ground.ask, choices: make(map[int]answerHit)}
	for _, row := range heading[1:] {
		panel.rows = append(panel.rows, line{{text: "  " + row, bold: true}})
	}
	for _, part := range []string{details, q.Instructions} {
		for _, para := range strings.Split(part, "\n") {
			if para != "" {
				for _, row := range wrapped(displaytext.SingleLine(para), max(1, p.textW-2)) {
					panel.rows = append(panel.rows, line{{text: "  " + row, role: quietRole}})
				}
			}
		}
	}
	if q.WorkID != "" {
		panel.rows = append(panel.rows, line{{text: "  work " + displaytext.SingleLine(q.WorkID), role: quietRole}})
	}
	attempt := p.answerAttempt()
	writable := p.answerManaged && q.AnswerUnavailableReason == "" && p.answerBusy == "" && attempt == nil && p.answerFeedback == ""
	for i, choice := range q.Choices {
		sel := i == p.answerChoice && !p.noteField
		lead := "  "
		if sel {
			lead = "› "
			panel.cursor = len(panel.rows)
		}
		prefix := fmt.Sprintf("%s%d ", lead, i+1)
		for _, row := range wrapped(displaytext.SingleLine(choice), max(1, p.textW-ansi.StringWidth(prefix))) {
			if writable {
				panel.choices[len(panel.rows)] = answerHit{q, i}
			}
			panel.rows = append(panel.rows, line{{text: prefix, role: quietRole}, {text: row, bold: sel}})
			prefix = strings.Repeat(" ", ansi.StringWidth(prefix))
		}
	}
	if q.AllowsNote || q.Form == nil && q.AllowsText {
		label := "note"
		if !q.AllowsNote || p.answerChoice == len(q.Choices) {
			label = "answer"
		}
		lead := "  "
		if p.noteField || len(q.Choices) == 0 {
			lead = "› "
			panel.cursor = len(panel.rows)
		}
		panel.rows = append(panel.rows, line{{text: lead + label + "  ", role: quietRole}, {text: displaytext.SingleLine(p.answerText)}})
	}
	if files := p.questionDraft().Files; len(files) > 0 {
		panel.rows = append(panel.rows, line{{text: "  files · " + displaytext.SingleLine(questionFileNames(files))}})
	}
	status := p.answerFeedback
	switch {
	case status != "":
	case attempt != nil:
		switch {
		case p.answerBusy == attempt.Answer.ActionID:
			status = "checking answer…"
		case attempt.Recorded:
			status = "answer recorded · full response unconfirmed"
			if p.workCurrent && p.candidatePage() && p.latest.Epoch != "" && p.latest.Epoch != attempt.Answer.Epoch && p.latest.Target != nil && sameAnswerConversation(attempt.Answer.Target, *p.latest.Target) {
				status += " after worker replacement"
			}
		default:
			status = "answer outcome unknown"
		}
	case q.AnswerUnavailableReason != "":
		status = q.AnswerUnavailableReason
	case !p.answerManaged:
		status = "reconnect to the live conversation to answer"
	}
	var hints []string
	if writable {
		if len(q.Choices) > 0 && !p.noteField {
			if q.Form == nil {
				hints = append(hints, "digit answers")
			}
			hints = append(hints, "↑↓ choice")
		}
		if q.Form != nil {
			if actionFormSupported(p.answerFormOffer()) {
				panel.rows = append(panel.rows, line{{text: "  f fill form · " + displaytext.SingleLine(q.Form.Label), role: quietRole}})
				hints = append([]string{"f fill form"}, hints...)
			} else {
				status = "unsupported form"
			}
		}
		if len(q.Choices) > 0 && (q.AllowsNote || q.Form == nil && q.AllowsText) {
			hints = append(hints, "tab field")
		}
		hints = append(hints, "enter confirms")
		if p.questionAllowsFiles() {
			hints = append(hints, "option+f files")
		}
		if q.AllowsSkip {
			hints = append(hints, "option+s skip")
		}
	}
	if status != "" {
		panel.cursor = len(panel.rows)
		panel.rows = append(panel.rows, line{{text: "  " + displaytext.SingleLine(status), role: emberRole}})
	}
	if attempt != nil && p.workCurrent && p.candidatePage() && p.answerBusy == "" && p.latest.Target != nil && sameAnswerConversation(attempt.Answer.Target, *p.latest.Target) {
		hints = append(hints, "r check receipt")
	}
	if len(p.answerPanels()) > 1 {
		hints = append(hints, "ctrl+n next request")
	}
	hints = append(hints, panel.hint)
	panel.hint = strings.Join(hints, " · ")
	return panel
}

func (p *passageView) paintPanel(panel *passagePanel, bottom int, stage func(int, string)) (int, string) {
	room := max(0, min(bottom-2, p.height/2-1))
	hasStatus := panel.status != "" && room > 1
	if hasStatus {
		bottom--
		room--
		stage(bottom, p.ground.renderLine(line{{text: "  " + panel.status, role: quietRole}}.filled(panel.fill, p.textW)))
	}
	n := min(room, len(panel.rows))
	start := min(max(0, panel.cursor-n+1), len(panel.rows)-n)
	if !p.shortcutsOpen && p.answer != nil && p.answerTop >= 0 {
		start = min(p.answerTop, len(panel.rows)-n)
	}
	top := bottom - n - 1
	color := quietRole
	if !p.shortcutsOpen && p.answer != nil {
		color = emberRole
	}
	title := line{{text: " " + panel.title, role: color, bold: true}}
	if n > 0 && n < len(panel.rows) {
		title = append(title, span{text: fmt.Sprintf(" · %d–%d of %d", start+1, start+n, len(panel.rows)), role: quietRole})
	}
	stage(top, p.ground.renderLine(title.filled(panel.fill, p.textW)))
	p.panelHits = make(map[int]answerHit)
	for i, row := range panel.rows[start : start+n] {
		y := top + i + 1
		stage(y, p.ground.renderLine(row.filled(panel.fill, p.textW)))
		if hit, ok := panel.choices[start+i]; ok {
			p.panelHits[y] = hit
		}
	}
	return top, panel.hint
}

func (p *passageView) observeRequest() {
	if !p.visible() || !p.workCurrent || p.latest.Target == nil || p.latest.Epoch == "" {
		return
	}
	offers := p.pageInteractions()
	first := slices.IndexFunc(offers, func(q api.ReviewInteraction) bool { return q.ResponseMode != "message" })
	if p.answer != nil && p.answer.ResponseMode != "message" && !slices.ContainsFunc(offers, func(q api.ReviewInteraction) bool { return q.ID == p.answer.ID }) && (p.answerAttempt() == nil || first >= 0) {
		p.answer = nil
	}
	if first < 0 {
		return
	}
	q := offers[first]
	if p.requestSeen == nil {
		p.requestSeen = make(map[string]bool)
	}
	id := p.latest.Epoch + "/" + q.ID
	if p.requestSeen[id] {
		return
	}
	p.requestSeen[id] = true
	switch {
	case p.answer != nil, p.focus != passageEditor, p.child != nil, p.note, p.localUnavailable:
		return
	case p.linkedFile != nil, p.diff != nil, p.terminalDrawer != nil, p.attachmentPreview != nil, p.attachmentPicker != nil, p.stashPicker != nil, p.threadPicker != nil, p.workspacePicker != nil, p.inputHistory != nil, p.work != nil, p.outputActions != nil, p.detail != nil, p.promptEdit != nil, p.shortcutsOpen, p.lifecycle != nil:
		return
	case p.speechConfirm, p.speech != nil, p.speechText != "", p.familyShelf.tree != nil, len(p.switchChoices) > 0, p.local.Switch != nil, p.transcript != nil && p.transcript.mode != "", p.window.WorkID != "", p.reveal != nil, p.searching, p.jumpBack:
		return
	}
	draft, _ := p.editorText()
	if passageDraftSize(*draft) == 0 && len(*p.composerAttachments(false)) == 0 && len(*p.threadReferences(false)) == 0 {
		p.selectAnswer(q)
	}
}
