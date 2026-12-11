package sessionui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

func (p *passageView) currentMessageQuestion() bool {
	return p.workCurrent && p.latest.Activity != "offline" && p.candidatePage() && p.latest.Target != nil &&
		*p.latest.Target == p.answerTarget && p.latest.Epoch == p.answerEpoch &&
		slices.ContainsFunc(p.latest.Awaiting.MessageQuestions, func(q api.MessageQuestion) bool { return q.ID == p.answer.ID && q.Status == "" })
}

func (p *passageView) messageQuestionWritable() bool {
	// A selected live offer pins the original upload and answer binding even if
	// the writer closes. The gateway rechecks the saved group before reopening.
	return p.answer != nil && len(p.answer.Fields) > 0 && p.answer.Status == "" && p.answerBusy == "" && p.answerFeedback == "" &&
		p.answerAttempt() == nil && (p.currentMessageQuestion() || p.latest.Activity == "offline" || p.latestFailure == "offline")
}

func messageQuestionStatus(state api.MessageQuestionState) string {
	switch state {
	case api.MessageQuestionClaimed:
		return "sending answers"
	case api.MessageQuestionQueued:
		return "answer queued"
	case api.MessageQuestionSuperseded:
		return "answer edited before sending"
	case api.MessageQuestionRemoved:
		return "answer removed from queue"
	case api.MessageQuestionSent:
		return "answer sent"
	case api.MessageQuestionDismissed:
		return "dismissed without answering"
	case api.MessageQuestionRefused:
		return "answer not sent"
	default:
		return "check status"
	}
}

func messageQuestionCardLabel(q *api.MessageQuestion) string {
	if q.Status == "" {
		return "optional question"
	}
	label := messageQuestionStatus(q.Status)
	if q.Status == api.MessageQuestionRefused && q.Reason != "" {
		label += " · " + q.Reason
	}
	return label
}

func (p *passageView) messageInput(text string) *field {
	input := &p.answerInputs[p.answerField]
	if input.accept == nil || input.text() != text {
		*input = newField(text, textedit.Lines, validAnswerText)
	}
	return input
}

func (p *passageView) editMessageQuestion(d passageQuestionDraft, msg tea.Msg) (fieldInput, tea.Cmd) {
	v := &d.Fields[p.answerField]
	f := p.messageInput(v.Text)
	before := *f
	input := f.edit(msg)
	if key, ok := msg.(tea.KeyPressMsg); ok && key.String() == "ctrl+c" {
		input = fieldInput{handled: true, changed: f.clear()}
	}
	if input.changed {
		v.Text, v.Choice = f.text(), -1
		if !p.saveQuestion(d) {
			*f = before
			return fieldInput{handled: true}, nil
		}
		p.answerTop = -1
	}
	return input, p.browser.fieldEffect(f, input)
}

func (p *passageView) dismissMessageQuestion() tea.Cmd {
	if !p.messageQuestionWritable() {
		return nil
	}
	return p.sendAnswer(passageAnswerAttempt{QuestionID: p.answer.ID, Answer: api.MessageQuestionAnswer{
		SessionProtocol: api.ManagedSessionProtocol, Composer: true, Target: p.answerTarget,
		Epoch: p.answerEpoch, ActionID: newUUID(), Decision: api.MessageQuestionDismissDecision,
	}})
}

func (p *passageView) messageQuestionKey(key tea.KeyPressMsg) tea.Cmd {
	q := p.answer
	if len(q.Fields) == 0 {
		return nil
	}
	d := p.questionDraft()
	field := q.Fields[p.answerField]
	writable := p.messageQuestionWritable()
	if key.String() == "ctrl+p" || key.String() == "ctrl+n" {
		next := min(len(q.Fields)-1, p.answerField+1)
		if key.String() == "ctrl+p" {
			next = max(0, p.answerField-1)
		}
		if next == p.answerField {
			return nil
		}
		d.Field = next
		if !writable || p.saveQuestion(d) {
			p.answerField, p.answerTop = next, 0
			p.browser.selectField(nil)
		}
		return nil
	}
	if !writable {
		if key.String() == "r" {
			return p.read(passageLatest, "", nil)
		}
		return nil
	}

	v := &d.Fields[p.answerField]
	if k := key.String(); k != "enter" && k != "tab" && (v.Choice == -1 || key.Text != "") {
		if input, command := p.editMessageQuestion(d, key); input.handled && input.edge == 0 {
			return command
		}
	}
	switch key.String() {
	case "up", "down":
		// Free text is always available. Arrows cycle through the offered
		// choices and back to the user's existing text.
		n := len(field.Choices) + 1
		if n == 1 {
			return nil
		}
		if key.String() == "down" {
			v.Choice = (v.Choice+2)%n - 1
		} else {
			v.Choice = (v.Choice+n)%n - 1
		}
		if p.saveQuestion(d) {
			p.answerTop = -1
		}
	case "ctrl+x":
		return p.dismissMessageQuestion()
	case "enter", "tab":
		attempt := passageAnswerAttempt{QuestionID: q.ID, Answer: api.MessageQuestionAnswer{
			SessionProtocol: api.ManagedSessionProtocol, Composer: true, Target: p.answerTarget,
			Epoch: p.answerEpoch, ActionID: newUUID(), Decision: api.MessageQuestionAnswerDecision, Mode: api.MessageQuestionDirect,
		}}
		if key.String() == "tab" {
			attempt.Answer.Mode = api.MessageQuestionQueue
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
					p.fail("finish this answer first")
				}
				return nil
			}
			attempt.Answer.Fields = append(attempt.Answer.Fields, row)
		}
		if len(d.allFiles()) > 0 {
			return p.stageQuestion(attempt, d)
		}
		return p.sendAnswer(attempt)

	}
	return nil
}

func (p *passageView) messageQuestionPanel() *passagePanel {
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
	hints := []string{"esc pending"}
	var rows []line
	add := func(text []string) {
		for _, words := range text {
			rows = append(rows, line{{text: "  " + words}})
		}
	}
	selected := 0
	if p.answerField < len(q.Fields) {
		f := q.Fields[p.answerField]
		add(wrapped(f.Question, p.textW))
		progress := fmt.Sprintf("%d of %d", p.answerField+1, len(q.Fields))
		if len(q.Fields) > 1 {
			progress += " · ctrl+p / ctrl+n field"
		}
		add([]string{progress})
		if writable {
			d := p.questionDraft()
			v := d.Fields[p.answerField]
			for i, choice := range f.Choices {
				prefix := "  "
				if i == v.Choice {
					prefix = "› "
					selected = len(rows)
				}
				add(wrapped(prefix+choice, p.textW))
			}
			label := "write  "
			if v.Choice == -1 {
				label = "› write  "
			}
			start := len(rows)
			rows = appendAnswerRows(rows, p.messageInput(v.Text), "  "+label, p.textW, max(1, p.height/4),
				v.Choice == -1, func() bool {
					d := p.questionDraft()
					d.Fields[p.answerField].Choice = -1
					p.answerTop = -1
					return p.saveQuestion(d)
				})
			if v.Choice == -1 {
				selected = start + max(0, fieldCaretRow(rows[start:]))
			}
			if len(v.Files) > 0 {
				add(wrapped("files · "+questionFileNames(v.Files), p.textW))
			}
			hints = []string{"enter send answers", "tab queue", "ctrl+x dismiss", "esc pending"}
			if len(f.Choices) != 0 {
				hints = append(hints, "↑↓ choice")
			}
			if p.questionAllowsFiles() {
				hints = append(hints, "ctrl+o files", "ctrl+v image")
			}
		} else {
			answers := q.Answers
			if len(answers) == 0 {
				answers = p.answer.Answers
			}
			for _, row := range answers {
				if row.Ordinal == f.Ordinal {
					add(wrappedParagraphs(row.Values, p.textW))
					for _, a := range row.Attachments {
						add(wrapped("file · "+a.Name, p.textW))
					}
				}
			}
		}
	} else {
		add(wrapped(q.Message, p.textW))
	}
	if !writable {
		attempt := p.answerAttempt()
		switch {
		case p.answerBusy != "":
			status = "working…"
		case attempt != nil:
			if q.Status == api.MessageQuestionSuperseded || q.Status == api.MessageQuestionRemoved {
				status = messageQuestionCardLabel(q)
			} else if status == "" {
				status = messageQuestionStatus(attempt.Status)
			}
			hints = append([]string{"r check status"}, hints...)
		case status == "" && q.Status != "":
			status = messageQuestionCardLabel(q)
			if q.Status == api.MessageQuestionClaimed || q.Status == api.MessageQuestionQueued || q.Status == api.MessageQuestionUnknown {
				hints = append([]string{"r check status"}, hints...)
			}
		case status == "" && q.Reason != "":
			status = q.Reason
		case status == "":
			status = "question unavailable"
		}
	}
	if status == "check status" && slices.Contains(hints, "r check status") {
		status = ""
	}
	panel := &passagePanel{title: "? " + displaytext.SingleLine(q.Message), cursor: selected, fill: p.ground.ask, hint: strings.Join(hints, " · "), rows: rows}
	panel.status = status
	panel.statusFailed = p.answerBusy == "" && (p.answerFeedback != "" && p.answerFailed || q.Reason != "" || q.Status == "unknown" || q.Status == "refused")
	return panel
}
