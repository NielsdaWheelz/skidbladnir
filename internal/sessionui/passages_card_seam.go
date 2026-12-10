package sessionui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
)

type cardRow struct {
	text   line
	choice int // -1 for a line that cannot be chosen.
}

type pendingCard interface {
	// A collapsed card returns one line. A focused card receives the available
	// width and height and keeps the selected choice visible. It returns the
	// full choice count even when some choice lines are offscreen.
	view(width, height int, focused bool, choice int) (rows []cardRow, choices int)
	key(tea.Msg, int) (cardEffect, bool)
}

type cardEffect func(*passageView) tea.Cmd

func (p *passageView) questionCard(question api.MessageQuestion) pendingCard {
	label := "optional · "
	if n := len(question.Fields); n > 1 {
		label += fmt.Sprintf("%d questions · ", n)
	}
	return summaryCard{
		label: label + displaytext.SingleLine(question.Fields[0].Question),
		open: func(p *passageView) tea.Cmd {
			if p.pendingPageCurrent() {
				p.focusMessageQuestion(question, *p.latest.Target, p.latest.Epoch)
			}
			return nil
		},
	}
}

type summaryCard struct {
	label, position string
	open            cardEffect
}

func (c summaryCard) view(width, _ int, focused bool, _ int) ([]cardRow, int) {
	position := ""
	if focused {
		position = "enter answer · esc draft"
	}
	return []cardRow{{text: frameLine(line{{text: "? ", role: emberRole}, {text: c.label, bold: true}}, position, width), choice: -1}}, 0
}

func (c summaryCard) key(msg tea.Msg, _ int) (cardEffect, bool) {
	key, ok := msg.(tea.KeyPressMsg)
	if ok && key.String() == "enter" {
		return c.open, true
	}
	return nil, false
}
