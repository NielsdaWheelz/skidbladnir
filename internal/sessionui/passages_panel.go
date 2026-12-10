package sessionui

import (
	"fmt"
	"image/color"
	"reflect"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

// The pointer refers to the offer whose bytes were actually painted. Reusing
// its screen row for another request cannot transfer the user's click.
type answerHit struct {
	offer       *api.ReviewInteraction
	choice      int
	command     string
	menu        *passageCommandMenu
	nativeOffer *api.ReviewAvailableAction
	activity    passageActivity
}

func (hit answerHit) same(other answerHit) bool {
	if hit.activity.kind != "" || other.activity.kind != "" {
		return reflect.DeepEqual(hit.activity, other.activity)
	}
	if hit.menu == nil || other.menu == nil {
		return hit == other
	}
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
	if p.waiting != nil {
		panel := &passagePanel{title: "waiting for you", hint: "↑↓ choose · enter open · esc back", cursor: p.waitingRow, fill: p.ground.ask, choices: make(map[int]answerHit)}
		for i, row := range p.waiting {
			lead := "  "
			if i == p.waitingRow {
				lead = "› "
			}
			panel.rows = append(panel.rows, line{{text: lead + displaytext.SingleLine(row.label), role: frostRole}})
			panel.choices[i] = answerHit{activity: row}
		}
		return panel
	}
	q := p.answer
	if q == nil {
		return nil
	}
	if p.answerForm != nil {
		panel := p.answerForm.panel(p.answerFormOffer(), p.textW)
		panel.title = "? " + panel.title
		panel.fill = p.ground.ask
		return panel
	}
	if q.ResponseMode == "message" {
		return p.messageQuestionPanel()
	}
	title, details, _ := strings.Cut(q.Message, "\n")
	heading := wrapped(displaytext.SingleLine(title), max(1, p.textW-3))
	panel := &passagePanel{title: "? " + heading[0], hint: "esc back", fill: p.ground.ask, choices: make(map[int]answerHit)}
	for _, row := range heading[1:] {
		panel.rows = append(panel.rows, line{{text: "  " + row, bold: true}})
	}
	for _, part := range []string{details, questionInstructions(q)} {
		for _, para := range strings.Split(part, "\n") {
			if para != "" {
				for _, row := range wrapped(displaytext.SingleLine(para), max(1, p.textW-2)) {
					panel.rows = append(panel.rows, line{{text: "  " + row, role: quietRole}})
				}
			}
		}
	}
	if q.WorkID != "" {
		panel.rows = append(panel.rows, line{{text: "  work " + displaytext.SingleLine(q.WorkID), role: quietRole}})
	}
	attempt := p.answerAttempt()
	writable := p.answerManaged && q.AnswerUnavailableReason == "" && p.answerBusy == "" && attempt == nil && p.answerFeedback == ""
	for i, choice := range q.Choices {
		sel := i == p.answerChoice && !p.noteField
		lead := "  "
		if sel {
			lead = "› "
			panel.cursor = len(panel.rows)
		}
		prefix := fmt.Sprintf("%s%d ", lead, i+1)
		for _, row := range wrapped(displaytext.SingleLine(choice), max(1, p.textW-ansi.StringWidth(prefix))) {
			if writable {
				panel.choices[len(panel.rows)] = answerHit{offer: q, choice: i}
			}
			panel.rows = append(panel.rows, line{{text: prefix, role: quietRole}, {text: row, bold: sel}})
			prefix = strings.Repeat(" ", ansi.StringWidth(prefix))
		}
	}
	if q.AllowsNote || q.Form == nil && q.AllowsText {
		label := "note"
		if !q.AllowsNote || p.answerChoice == len(q.Choices) {
			label = "answer"
		}
		lead := "  "
		if p.noteField || len(q.Choices) == 0 {
			lead = "› "
			panel.cursor = len(panel.rows)
		}
		var focus func()
		if writable {
			focus = func() { p.focusCallbackText() }
		}
		panel.rows = appendAnswerRows(panel.rows, p.answerEditor(), lead+label+"  ", p.textW, 1, writable && p.editingAnswerText(), focus)
	}
	if files := p.questionDraft().Files; len(files) > 0 {
		panel.rows = append(panel.rows, line{{text: "  files · " + displaytext.SingleLine(questionFileNames(files))}})
	}
	status := p.answerFeedback
	switch {
	case status != "":
	case attempt != nil:
		switch {
		case p.answerBusy == attempt.Answer.ActionID:
			status = "checking answer…"
		case attempt.Recorded:
			status = "answer recorded · full response unconfirmed"
			if p.workCurrent && p.candidatePage() && p.latest.Epoch != "" && p.latest.Epoch != attempt.Answer.Epoch && p.latest.Target != nil && sameAnswerConversation(attempt.Answer.Target, *p.latest.Target) {
				status += " after worker replacement"
			}
		default:
			status = "answer outcome unknown"
		}
	case q.AnswerUnavailableReason != "":
		status = q.AnswerUnavailableReason
	case !p.answerManaged:
		status = "reconnect to the live conversation to answer"
	}
	var hints []string
	if writable {
		if len(q.Choices) > 0 && !p.noteField {
			if q.Form == nil {
				hints = append(hints, "digit answers")
			}
			hints = append(hints, "↑↓ choose")
		}
		if q.Form != nil {
			if actionFormSupported(p.answerFormOffer()) {
				panel.rows = append(panel.rows, line{{text: "  f fill form · " + displaytext.SingleLine(q.Form.Label), role: quietRole}})
				hints = append([]string{"f fill form"}, hints...)
			} else {
				status = "unsupported form"
				panel.statusFailed = true
			}
		}
		if len(q.Choices) > 0 && (q.AllowsNote || q.Form == nil && q.AllowsText) {
			hints = append(hints, "tab field")
		}
		hints = append([]string{"enter confirms"}, hints...)
		if p.questionAllowsFiles() {
			hints = append(hints, ""+attachmentChord+" files")
		}
		if q.AllowsSkip {
			hints = append(hints, "ctrl+g then skip")
		}
	}
	panel.status = status
	panel.statusFailed = panel.statusFailed || p.answerFailed && p.answerFeedback != "" || q.AnswerUnavailableReason != "" || !p.answerManaged || attempt != nil && !attempt.Recorded && p.answerBusy == ""
	if attempt != nil && p.answerBusy == "" && p.receiptInReader(attempt.Answer.Target) {
		hints = append(hints, "r check result")
	}
	if len(p.answerPanels()) > 1 {
		hints = append(hints, "ctrl+n next request")
	}
	hints = append(hints, panel.hint)
	panel.hint = strings.Join(hints, " · ")
	return panel
}

func (p *passageView) paintPanel(panel *passagePanel, bottom int, stage func(int, string)) (int, string) {
	room := max(0, min(bottom-2, p.height/2-1))
	n := min(room, len(panel.rows))
	start := min(max(0, panel.cursor-n+1), len(panel.rows)-n)
	if p.commandsMenu == nil && !p.modelOpen() && p.waiting == nil && p.answer != nil && p.answerTop >= 0 {
		start = min(p.answerTop, len(panel.rows)-n)
	}
	top := bottom - n - 1
	color := quietRole
	if p.commandsMenu == nil && !p.modelOpen() && p.waiting == nil && p.answer != nil {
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
