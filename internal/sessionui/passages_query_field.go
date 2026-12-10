package sessionui

import (
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/textedit"
	"github.com/charmbracelet/x/ansi"
)

func validReaderQuery(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsFunc(value, displaytext.IsControl)
}

func readerQuery(value string, maxBytes int) field {
	return newField(value, textedit.Line, func(next string) bool {
		return (maxBytes == 0 || len(next) <= maxBytes) && validReaderQuery(next)
	})
}

func readerPageField(prefix string, input *field, width int, editable bool) line {
	lead := line{{text: prefix}}
	if rows := input.paint(width-1-ansi.StringWidth(prefix), 1, editable, nil); len(rows) != 0 {
		lead = append(lead, rows[0]...)
	}
	return lead
}

func (p *passageView) paintReaderField(stage func(int, string), y int, prefix string, input *field, rows int, editable bool) {
	p.paintStageField(stage, p.startX, y, p.textW, prefix, input, rows, editable, nil)
}

func (p *passageView) paintStageField(stage func(int, string), x, y, width int, prefix string, input *field, rows int, focused bool, focus func() bool) {
	prefixWidth := ansi.StringWidth(prefix)
	for i, row := range input.paint(width-prefixWidth, min(rows, p.height-y), focused, focus) {
		row = append(line{{text: prefix}}, row...)
		p.panelFieldHits = row.fieldHits(p.panelFieldHits, x, y+i)
		stage(y+i, p.ground.renderLine(row))
		prefix = strings.Repeat(" ", prefixWidth)
	}
}
