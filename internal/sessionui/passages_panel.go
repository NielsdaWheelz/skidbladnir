package sessionui

import (
	"fmt"
	"image/color"
)

type passagePanel struct {
	title, hint, status string
	statusFailed        bool
	rows                []line
	cursor              int
	fill                color.Color
}

func (p *passageView) bottomPanel() *passagePanel {
	if p.modelOpen() {
		return nil
	}
	if p.answer != nil {
		return p.messageQuestionPanel()
	}
	return nil
}

func (p *passageView) paintPanel(panel *passagePanel, bottom int, stage func(int, string)) (int, string) {
	room := max(0, min(bottom-2, p.height/2-1))
	n := min(room, len(panel.rows))
	start := min(max(0, panel.cursor-n+1), len(panel.rows)-n)
	if p.answer != nil && p.answerTop >= 0 {
		start = min(p.answerTop, len(panel.rows)-n)
	}
	top := bottom - n - 1
	color := quietRole
	if p.answer != nil {
		color = emberRole
	}
	title := line{{text: " " + panel.title, role: color, bold: true}}
	if n > 0 && n < len(panel.rows) {
		title = append(title, span{text: fmt.Sprintf(" · %d–%d of %d", start+1, start+n, len(panel.rows)), role: quietRole})
	}
	stage(top, p.ground.renderLine(title.filled(panel.fill, p.textW)))
	p.panelFieldHits = title.fieldHits(nil, p.startX, top)
	for i, row := range panel.rows[start : start+n] {
		y := top + i + 1
		p.panelFieldHits = row.fieldHits(p.panelFieldHits, p.startX, y)
		stage(y, p.ground.renderLine(row.filled(panel.fill, p.textW)))
	}
	return top, panel.hint
}
