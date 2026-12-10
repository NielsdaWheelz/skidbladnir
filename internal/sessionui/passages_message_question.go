package sessionui

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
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

func (p *passageView) messageQuestionKey(key tea.KeyPressMsg) tea.Cmd {
	q := p.answer
	if len(q.Fields) == 0 {
		return nil
	}
	d := p.questionDraft()
	writable := p.messageQuestionWritable()
	switch key.String() {
	case "ctrl+b", "ctrl+f":
		next := min(len(q.Fields)-1, p.answerField+1)
		if key.String() == "ctrl+b" {
			next = max(0, p.answerField-1)
		}
		d.Field = next
		if !writable || p.saveQuestion(d) {
			p.browser.selectField(nil)
			p.answerField, p.answerTop = next, 0
		}
		return nil
	case "r":
		if !writable {
			return p.read(passageLatest, "", nil)
		}
	}
	if !writable {
		return nil
	}
	v := &d.Fields[p.answerField]
	if v.Choice == -1 || key.Text != "" && key.String() != "enter" && key.String() != "tab" {
		input := p.editAnswerValue(func(f *field) fieldInput { return f.key(tea.Key(key)) })
		if input.handled && input.edge == 0 {
			return p.browser.fieldEffect(p.answerEditor(), input)
		}
	}
	switch key.String() {
	case "up", "down":
		n := len(q.Fields[p.answerField].Choices) + 1
		if key.String() == "down" {
			v.Choice = (v.Choice+2)%n - 1
		} else {
			v.Choice = (v.Choice+n)%n - 1
		}
		if p.saveQuestion(d) {
			p.browser.selectField(nil)
			p.answerTop = -1
		}
	case "enter":
		return p.sendMessageQuestion("answer", "direct")
	case "tab":
		return p.sendMessageQuestion("answer", "queue")
	}
	return nil
}

func (p *passageView) sendMessageQuestion(decision, mode string) tea.Cmd {
	if !p.messageQuestionWritable() {
		return nil
	}
	q, d := p.answer, p.questionDraft()
	attempt := passageAnswerAttempt{InteractionID: q.ID, WorkID: q.WorkID, Label: q.Fields[0].Question,
		Answer: api.ReviewInteractionAnswer{SessionProtocol: api.ManagedSessionProtocol, Composer: true,
			Target: p.answerTarget, Epoch: p.answerEpoch, ActionID: newUUID(), ResponseMode: "message", Decision: decision, Mode: mode}}
	if decision == "dismiss" {
		return p.sendAnswer(attempt)
	}
	for i, f := range q.Fields {
		v := d.Fields[i]
		text := v.Text
		if v.Choice >= 0 && v.Choice < len(f.Choices) {
			text = f.Choices[v.Choice]
		}
		row := api.ReviewQuestionAnswer{Ordinal: f.Ordinal, Values: []string{}, Attachments: attachmentDescriptors(v.Files)}
		if strings.TrimSpace(text) != "" {
			row.Values = []string{text}
		}
		if len(row.Values) == 0 && len(v.Files) == 0 || len(v.Files) > 0 && !f.AllowsAttachments {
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
	hints := []string{"esc back"}
	if len(p.answerPanels()) > 1 {
		hints = append(hints, "ctrl+n next request")
	}
	var rows []line
	add := func(text ...string) {
		for _, value := range text {
			rows = append(rows, line{{text: "  " + value}})
		}
	}
	selected := 0
	if p.answerField < len(q.Fields) {
		f := q.Fields[p.answerField]
		add(wrapped(f.Question, p.textW-2)...)
		progress := fmt.Sprintf("%d of %d", p.answerField+1, len(q.Fields))
		if len(q.Fields) > 1 {
			progress += " · ctrl+b previous question · ctrl+f next question"
		}
		add(progress)
		if writable {
			d := p.questionDraft()
			v := d.Fields[p.answerField]
			for i, choice := range f.Choices {
				prefix := "  "
				if i == v.Choice {
					prefix = "› "
					selected = len(rows)
				}
				add(wrapped(prefix+choice, p.textW-2)...)
			}
			label := "    write  "
			if v.Choice == -1 {
				label = "  › write  "
				selected = len(rows)
			}
			rows = appendAnswerRows(rows, p.answerEditor(), label, p.textW, max(1, p.height/4), v.Choice == -1, func() bool {
				draft := p.questionDraft()
				if draft.Fields[p.answerField].Choice == -1 {
					return true
				}
				draft.Fields[p.answerField].Choice = -1
				if !p.saveQuestion(draft) {
					return false
				}
				p.answerTop = -1
				return true
			})
			if v.Choice == -1 {
				for i := selected; i < len(rows); i++ {
					for _, span := range rows[i] {
						if span.field != nil && span.field.caret >= 0 {
							selected = i
						}
					}
				}
			}
			if len(v.Files) > 0 {
				add(wrapped("files · "+questionFileNames(v.Files), p.textW-2)...)
			}
			hints = []string{"enter send answers", "tab queue"}
			if len(f.Choices) != 0 {
				hints = append(hints, "↑↓ choose")
			}
			if p.questionAllowsFiles() {
				hints = append(hints, attachmentChord+" files")
			}
			hints = append(hints, "ctrl+g then dismiss")
			if len(p.answerPanels()) > 1 {
				hints = append(hints, "ctrl+n next request")
			}
			hints = append(hints, "esc back")
		} else {
			answers := q.Answers
			if len(answers) == 0 {
				answers = p.answer.Answers
			}
			for _, row := range answers {
				if row.Ordinal == f.Ordinal {
					add(wrappedParagraphs(row.Values, p.textW-2)...)
					for _, a := range row.Attachments {
						add(wrapped("file · "+a.Name, p.textW-2)...)
					}
				}
			}
		}
	} else {
		add(wrapped(q.Message, p.textW-2)...)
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
	if status == "check status" && slices.Contains(hints, "r check status") {
		status = ""
	}
	panel := &passagePanel{title: "? " + displaytext.SingleLine(q.Message), cursor: selected, fill: p.ground.ask, hint: strings.Join(hints, " · "), rows: rows, status: status}
	panel.statusFailed = p.answerBusy == "" && (p.answerFeedback != "" && p.answerFailed || q.AnswerUnavailableReason != "" || q.Status == "unknown" || q.Status == "refused")
	return panel
}
