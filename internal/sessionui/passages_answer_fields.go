package sessionui

import (
	"slices"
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

func (p *passageView) editAnswerValue(edit func(*field) fieldInput) fieldInput {
	f := p.answerEditor()
	before := *f
	input := edit(f)
	if !input.changed {
		return input
	}
	d := p.questionDraft()
	v := &d.Fields[p.answerField]
	v.Text, v.Choice = f.text(), -1
	if !p.saveQuestion(d) {
		*f = before
		return fieldInput{handled: true}
	}
	p.answerTop = -1
	return input
}

func (p *passageView) closeAnswer() {
	p.browser.selectField(nil)
	p.answer, p.answerEditors, p.answerFeedback = nil, nil, ""
}

func (p *passageView) cancelAnswer() {
	d := p.questionDraft()
	if p.messageQuestionWritable() && d.Fields[p.answerField].Choice == -1 && len(p.answerEditor().doc) != 0 {
		input := p.editAnswerValue(func(f *field) fieldInput {
			return fieldInput{handled: true, changed: f.clear()}
		})
		if input.changed {
			p.browser.selectField(nil)
			p.receipt("cleared · cmd+z restores")
		}
		return
	}
	if len(d.allFiles()) != 0 || slices.ContainsFunc(p.answerEditors, func(f field) bool { return len(f.doc) != 0 }) {
		p.receipt("esc closes")
		return
	}
	p.closeAnswer()
}

func appendAnswerRows(rows []line, f *field, label string, width, height int, focused bool, focus func() bool) []line {
	prefix, indent := label, ansi.StringWidth(label)
	for _, row := range f.paint(width-indent, height, focused, focus) {
		rows = append(rows, append(line{{text: prefix, role: quietRole}}, row...))
		prefix = strings.Repeat(" ", indent)
	}
	return rows
}
