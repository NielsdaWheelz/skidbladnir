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

func (p *passageView) paintReaderField(stage func(int, string), y int, prefix string, input *field, rows int, editable bool, onPress ...func()) {
	width := ansi.StringWidth(prefix)
	var focus func()
	if len(onPress) > 0 {
		focus = onPress[0]
	}
	for i, row := range input.paint(p.textW-width, min(rows, p.height-y), editable, focus) {
		row = append(line{{text: prefix}}, row...)
		p.panelFieldHits = row.fieldHits(p.panelFieldHits, p.startX, y+i)
		stage(y+i, p.ground.renderLine(row))
		prefix = strings.Repeat(" ", width)
	}
}
