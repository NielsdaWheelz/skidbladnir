package sessionui

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

func (p *passageView) currentMessageQuestion() bool {
	return p.workCurrent && p.latest.Activity != "offline" && p.candidatePage() && p.latest.Target != nil &&
		*p.latest.Target == p.answerTarget && p.latest.Epoch == p.answerEpoch &&
		slices.ContainsFunc(p.latest.PendingInteractions, func(q api.ReviewInteraction) bool { return reflect.DeepEqual(q, *p.answer) })
}

func (p *passageView) messageQuestionWritable() bool {
	// A selected live offer pins the original upload and answer binding even if
	// the writer closes. The gateway rechecks the saved group before reopening.
	return p.answerManaged && len(p.answer.Fields) > 0 && p.answer.Status == "" && p.answer.AnswerUnavailableReason == "" &&
		p.answerBusy == "" && p.answerFeedback == "" && p.answerAttempt() == nil &&
		(p.currentMessageQuestion() || p.latest.Activity == "offline" || p.latestFailure == "offline")
}

func messageQuestionStatus(state string) string {
	switch state {
	case "claimed":
		return "sending answers"
	case "queued":
		return "answer queued"
	case "superseded":
		return "answer edited before sending"
	case "removed":
		return "answer removed from queue"
	case "sent":
		return "answer sent"
	case "dismissed":
		return "dismissed without answering"
	case "refused":
		return "answer not sent"
	default:
		return "check status"
	}
}

func questionQueueChanged(state string) bool {
	return state == "superseded" || state == "removed"
}

func messageQuestionCardLabel(q *api.ReviewInteraction) string {
	if q.Status == "" {
		return "optional question"
	}
	label := messageQuestionStatus(q.Status)
	if q.Status == "refused" && q.AnswerUnavailableReason != "" {
		label += " · " + q.AnswerUnavailableReason
	}
	return label
}

func (p *passageView) writeMessageQuestionText(d passageQuestionDraft, text string) {
	if text == "" {
		return
	}
	v := &d.Fields[p.answerField]
	if strings.ContainsRune(text, 0) || len(text)+len(v.Text) > api.ReviewTextLimit {
		p.notice = "text does not fit this answer"
		return
	}
	v.Text += text
	v.Choice = -1
	if p.saveQuestion(d) {
		p.answerTop = -1
	}
}

func (p *passageView) messageQuestionKey(key tea.KeyPressMsg) tea.Cmd {
	q := p.answer
	if len(q.Fields) == 0 {
		return nil
	}
	d := p.questionDraft()
	field := q.Fields[p.answerField]
	writable := p.messageQuestionWritable()
	if key.String() == "left" || key.String() == "right" {
		next := min(len(q.Fields)-1, p.answerField+1)
		if key.String() == "left" {
			next = max(0, p.answerField-1)
		}
		d.Field = next
		if !writable || p.saveQuestion(d) {
			p.answerField, p.answerTop, p.notice = next, 0, ""
		}
		return nil
	}
	if !writable {
		if key.String() == "r" {
			return p.read(passageLatest, "", nil)
		}
		return nil
	}
	p.notice = ""
	v := &d.Fields[p.answerField]
	switch key.String() {
	case "up", "down":
		// Free text is always available. Arrows cycle through the offered
		// choices and back to the user's existing text.
		n := len(field.Choices) + 1
		if key.String() == "down" {
			v.Choice = (v.Choice+2)%n - 1
		} else {
			v.Choice = (v.Choice+n)%n - 1
		}
		if p.saveQuestion(d) {
			p.answerTop = -1
		}
	case "backspace":
		if v.Choice == -1 {
			v.Text = v.Text[:prevByte(v.Text, len(v.Text))]
			p.saveQuestion(d)
		}
	case "enter", "tab", "alt+d":
		answer := api.ReviewInteractionAnswer{SessionProtocol: api.ManagedSessionProtocol,
			Target: p.answerTarget, Epoch: p.answerEpoch, ActionID: newUUID(), ResponseMode: "message", Decision: "dismiss"}
		attempt := passageAnswerAttempt{InteractionID: q.ID, WorkID: q.WorkID, Label: q.Fields[0].Question, Answer: answer}
		if key.String() == "alt+d" {
			return p.sendAnswer(attempt)
		}
		attempt.Answer.Decision, attempt.Answer.Mode = "answer", "direct"
		if key.String() == "tab" {
			attempt.Answer.Mode = "queue"
		}
		for i, field := range q.Fields {
			v := d.Fields[i]
			text := v.Text
			if v.Choice >= 0 && v.Choice < len(field.Choices) {
				text = field.Choices[v.Choice]
			}
			row := api.ReviewQuestionAnswer{Ordinal: field.Ordinal, Values: []string{}, Attachments: attachmentDescriptors(v.Files)}
			if strings.TrimSpace(text) != "" {
				row.Values = []string{text}
			}
			if len(row.Values) == 0 && len(v.Files) == 0 || len(v.Files) > 0 && !field.AllowsAttachments {
				d.Field = i
				if p.saveQuestion(d) {
					p.answerField, p.answerTop = i, 0
					p.notice = "finish this answer first"
				}
				return nil
			}
			attempt.Answer.Fields = append(attempt.Answer.Fields, row)
		}
		if len(d.allFiles()) > 0 {
			return p.stageQuestion(attempt, d)
		}
		return p.sendAnswer(attempt)
	default:
		p.writeMessageQuestionText(d, key.Text)
	}
	return nil
}

func (p *passageView) paintMessageQuestion(stage func(int, string)) {
	q := p.answer
	writable := p.messageQuestionWritable()
	if !writable && p.latest.Target != nil && sameAnswerConversation(*p.latest.Target, p.answerTarget) {
		for _, block := range p.latest.Blocks {
			if current := block.MessageQuestion; current != nil && current.ID == q.ID {
				q = current
				break
			}
		}
	}
	status := p.answerFeedback
	hints := []string{"esc collapse"}
	if len(p.answerPanels()) > 1 {
		hints = append(hints, "ctrl+n next request")
	}
	var rows []string
	selected := 0
	if p.answerField < len(q.Fields) {
		f := q.Fields[p.answerField]
		rows = wrapped(f.Question, p.textW)
		progress := fmt.Sprintf("%d of %d", p.answerField+1, len(q.Fields))
		if len(q.Fields) > 1 {
			progress += " · ←→ field"
		}
		rows = append(rows, progress)
		if writable {
			d := p.questionDraft()
			v := d.Fields[p.answerField]
			for i, choice := range f.Choices {
				prefix := "  "
				if i == v.Choice {
					prefix = "› "
					selected = len(rows)
				}
				rows = append(rows, wrapped(prefix+choice, p.textW)...)
			}
			label := "write  "
			if v.Choice == -1 {
				label = "› write  "
			}
			rows = append(rows, wrapped(label+v.Text, p.textW)...)
			if v.Choice == -1 && v.Text != "" {
				selected = len(rows) - 1
			}
			if len(v.Files) > 0 {
				rows = append(rows, wrapped("files · "+questionFileNames(v.Files), p.textW)...)
			}
			hints = []string{"enter send answers", "tab queue", "alt+d dismiss without answering", "esc collapse"}
			if len(f.Choices) != 0 {
				hints = append(hints, "↑↓ choice")
			}
			if p.questionAllowsFiles() {
				hints = append(hints, "alt+f files")
			}
			if len(p.answerPanels()) > 1 {
				hints = append(hints, "ctrl+n next request")
			}
		} else {
			answers := q.Answers
			if len(answers) == 0 {
				answers = p.answer.Answers
			}
			for _, row := range answers {
				if row.Ordinal == f.Ordinal {
					rows = append(rows, wrappedParagraphs(row.Values, p.textW)...)
					for _, a := range row.Attachments {
						rows = append(rows, wrapped("file · "+a.Name, p.textW)...)
					}
				}
			}
		}
	} else {
		rows = wrapped(q.Message, p.textW)
	}
	if !writable {
		switch {
		case p.answerBusy != "":
			status = "working…"
		case p.answerAttempt() != nil:
			if questionQueueChanged(q.Status) {
				status = messageQuestionCardLabel(q)
			} else if status == "" {
				status = messageQuestionStatus(p.answerAttempt().Status)
			}
			hints = append([]string{"r check status"}, hints...)
		case status == "" && q.Status != "":
			status = messageQuestionCardLabel(q)
			if q.Status == "claimed" || q.Status == "queued" || q.Status == "unknown" {
				hints = append([]string{"r check status"}, hints...)
			}
		case status == "" && q.AnswerUnavailableReason != "":
			status = q.AnswerUnavailableReason
		case status == "":
			status = "question unavailable"
		}
	}
	if p.notice != "" && !(p.notice == "source offline" && (p.answerBusy != "" || p.answerAttempt() != nil || p.answerFeedback != "")) {
		status = p.notice
	}
	if status == "check status" && slices.Contains(hints, "r check status") {
		status = ""
	}
	footer := keyHintRows(p.textW, hints...)
	room := max(1, p.height-3-len(footer))
	if p.answerTop < 0 {
		p.answerTop = max(0, selected-room+1)
	}
	p.answerTop = min(p.answerTop, max(0, len(rows)-room))
	top := p.answerTop
	for i, row := range rows[top:min(len(rows), top+room)] {
		stage(2+i, row)
	}
	for i, row := range footer {
		stage(p.height-1-len(footer)+i, ansi.Style{}.Faint().Styled(row))
	}
	stage(p.height-1, displaytext.SingleLine(status))
}
