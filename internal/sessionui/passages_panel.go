package sessionui

import (
	"fmt"
	"image/color"
	"reflect"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// The pointer refers to the offer whose bytes were actually painted. Reusing
// its screen row for another request cannot transfer the user's click.
type answerHit struct {
	command     string
	menu        *passageCommandMenu
	nativeOffer *api.ReviewAvailableAction
}

func (hit answerHit) same(other answerHit) bool {
	return hit.menu == other.menu && hit.command == other.command && reflect.DeepEqual(hit.nativeOffer, other.nativeOffer)
}

type passagePanel struct {
	title, hint, status string
	titleField          *field
	statusFailed        bool
	rows                []line
	cursor              int
	fill                color.Color
	choices             map[int]answerHit
}

func (p *passageView) bottomPanel() *passagePanel {
	if p.commandsMenu != nil {
		return p.commandPanel()
	}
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
	if p.commandsMenu == nil && !p.modelOpen() && p.answer != nil && p.answerTop >= 0 {
		start = min(p.answerTop, len(panel.rows)-n)
	}
	top := bottom - n - 1
	color := quietRole
	if p.commandsMenu == nil && !p.modelOpen() && p.answer != nil {
		color = emberRole
	}
	title := line{{text: " " + panel.title, role: color, bold: true}}
	if panel.titleField != nil {
		title = append(title, panel.titleField.paint(max(1, p.textW-title.width()), 1, true, nil)[0]...)
	} else if n > 0 && n < len(panel.rows) {
		title = append(title, span{text: fmt.Sprintf(" · %d–%d of %d", start+1, start+n, len(panel.rows)), role: quietRole})
	}
	stage(top, p.ground.renderLine(title.filled(panel.fill, p.textW)))
	p.panelHits = make(map[int]answerHit)
	p.panelFieldHits = title.fieldHits(nil, p.startX, top)
	for i, row := range panel.rows[start : start+n] {
		y := top + i + 1
		p.panelFieldHits = row.fieldHits(p.panelFieldHits, p.startX, y)
		stage(y, p.ground.renderLine(row.filled(panel.fill, p.textW)))
		if hit, ok := panel.choices[start+i]; ok {
			p.panelHits[y] = hit
		}
	}
	return top, panel.hint
}
