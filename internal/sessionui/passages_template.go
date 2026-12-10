package sessionui

import (
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
)

func (p *passageView) useOutputTemplate(t api.ReviewTemplate) tea.Cmd {
	if p.child != nil || p.latest.Editor == nil || p.localUnavailable || t.Text == "" {
		return nil
	}
	p.note = false
	current, _ := p.editorText()
	var field strings.Builder
	for _, s := range *current {
		if s.Text != nil {
			field.WriteString(*s.Text)
		} else {
			field.WriteRune('\uFFFC') // an inline citation occupies one field position
		}
	}
	draft := field.String()
	promptSpace := func(r rune) bool { return api.TrimPromptText(string(r)) == "" }
	trimmed := strings.TrimRightFunc(draft, promptSpace)
	if prior, found := strings.CutSuffix(trimmed, t.Text); found {
		last, _ := utf8.DecodeLastRuneInString(prior)
		if prior == "" || promptSpace(last) {
			p.focus = passageEditor
			return nil
		}
	}
	add := t.Text
	if last, _ := utf8.DecodeLastRuneInString(draft); draft != "" && !promptSpace(last) {
		add = " " + add
	}
	end := textedit.SegmentsSize(*current)
	cmd, ok := p.replaceEditor(end, end, []api.ReviewSegment{{Text: &add}})
	if ok {
		p.focus = passageEditor
	}
	return cmd
}
