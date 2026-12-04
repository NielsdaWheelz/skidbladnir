package sessionui

import (
	"fmt"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
	"strings"
)

func (p *passageView) paintAnswer(stage func(int, string)) {
	bold := ansi.Style{}.Bold()
	dim := ansi.Style{}.Faint()
	if p.answer.ResponseMode == "message" {
		p.paintMessageQuestion(stage)
		return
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
		return
	}
	if p.answer.AnswerUnavailableReason != "" {
		stage(p.height-3, displaytext.SingleLine(p.answer.AnswerUnavailableReason))
		stage(p.height-2, hints)
		return
	}
	if !p.answerManaged {
		stage(p.height-3, "reconnect to the live conversation to answer")
		stage(p.height-2, hints)
		return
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
			if p.answer.AllowsText {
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
	stage(answerRow, label+"  "+displaytext.SingleLine(answer))
	if p.editingChoiceNote() {
		stage(p.height-3, "optional note  "+displaytext.SingleLine(p.answerText))
	}
	stage(p.height-2, hints)
	return
}
