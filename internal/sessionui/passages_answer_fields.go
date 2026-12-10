package sessionui

import (
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/charmbracelet/x/ansi"
)

func validAnswerText(value string) bool {
	return len(value) <= api.ReviewTextLimit && !strings.ContainsRune(value, 0)
}

func (p *passageView) answerEditor() *field {
	if p.answerField >= len(p.answerEditors) {
		return nil
	}
	return &p.answerEditors[p.answerField]
}

func (p *passageView) focusCallbackText() bool {
	if !p.noteField && len(p.answer.Choices) != 0 {
		if p.answer.AllowsNote {
			p.noteField = true
		} else if p.answer.Form == nil && p.answer.AllowsText {
			p.noteField = true
			p.answerChoice = len(p.answer.Choices)
		}
	}
	return p.editingAnswerText()
}

func (p *passageView) editAnswerValue(edit func(*field) fieldInput) fieldInput {
	f := p.answerEditor()
	before := *f
	input := edit(f)
	if input.changed {
		message := p.answer.ResponseMode == "message"
		if message || p.answer.AllowsAttachments {
			d := p.questionDraft()
			v := d.value(p.answerField)
			v.Text, v.Choice = f.text(), p.answerChoice
			if message {
				v.Choice = -1
			}
			if !p.saveQuestion(d) {
				*f = before
				return fieldInput{handled: true}
			}
		}
		p.answerTop = -1
	}
	return input
}

func (p *passageView) answerHasText() bool {
	for i := range p.answerEditors {
		if len(p.answerEditors[i].doc) != 0 {
			return true
		}
	}
	return false
}

func (p *passageView) closeAnswer() {
	p.answer, p.answerEditors, p.answerFeedback = nil, nil, ""
}

func (p *passageView) cancelAnswer() {
	d := p.questionDraft()
	if p.answerForm != nil {
		offer := p.answerFormOffer()
		if p.answerForm.clearText(offer) {
			p.browser.selectField(nil)
			p.receipt("cleared · cmd+z restores")
			return
		}
		if p.answerForm.hasText(offer) {
			p.receipt("esc closes")
			return
		}
		if !p.answerHasText() && len(d.allFiles()) == 0 {
			p.answerForm = nil
			return
		}
	}
	if p.answerForm == nil {
		focused := p.editingAnswerText()
		if p.answer.ResponseMode == "message" {
			focused = p.messageQuestionWritable() && d.Fields[p.answerField].Choice == -1
		}
		if f := p.answerEditor(); focused && f != nil && len(f.doc) != 0 {
			input := p.editAnswerValue(func(f *field) fieldInput {
				return fieldInput{handled: true, changed: f.clear()}
			})
			if input.changed {
				p.browser.selectField(nil)
				p.receipt("cleared · cmd+z restores")
			}
			return
		}
	}
	if p.answerHasText() || len(d.allFiles()) != 0 {
		p.receipt("esc closes")
		return
	}
	p.closeAnswer()
}

func (p *passageView) answerFileProblem() string {
	q := p.answer
	allowed := q.AllowsAttachments && q.AllowsText
	if q.ResponseMode == "message" {
		allowed = p.answerField < len(q.Fields) && q.Fields[p.answerField].AllowsAttachments
	}
	if !allowed {
		return "this question takes no files"
	}
	if !p.questionAllowsFiles() || p.answerBusy != "" {
		return "files unavailable right now"
	}
	return ""
}

func appendAnswerRows(rows []line, f *field, label string, width, height int, focused bool, focus func() bool) []line {
	prefix, indent := label, ansi.StringWidth(label)
	for _, row := range f.paint(width-indent, height, focused, focus) {
		rows = append(rows, append(line{{text: prefix, role: quietRole}}, row...))
		prefix = strings.Repeat(" ", indent)
	}
	return rows
}
