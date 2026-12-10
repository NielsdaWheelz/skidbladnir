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

type cardFrame struct {
	rows    []cardRow
	choices int
	input   cardInput
}

// cardInput is the keyboard surface published by the last paint, not a
// reconstruction from what would be painted now.
type cardInput struct {
	request  *api.Request
	surface  requestCardSurface
	revision uint64
	scroll   *cardScroll
}

type cardScroll struct {
	end, page int
}

type pendingCard interface {
	// A collapsed card returns one line. A focused card receives the available
	// width and height and keeps the selected choice visible. It returns the
	// full choice count even when some choice lines are offscreen, and the
	// scroll bounds if it displayed details.
	view(width, height int, focused bool, choice int) cardFrame
	key(tea.Msg, int, cardInput) (cardEffect, bool)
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

func (c summaryCard) view(width, _ int, focused bool, _ int) cardFrame {
	position := ""
	if focused {
		position = "enter answer · esc draft"
	}
	return cardFrame{rows: []cardRow{{text: frameLine(line{{text: "? ", role: emberRole}, {text: c.label, bold: true}}, position, width), choice: -1}}}
}

func (c summaryCard) key(msg tea.Msg, _ int, _ cardInput) (cardEffect, bool) {
	key, ok := msg.(tea.KeyPressMsg)
	if ok && key.String() == "enter" {
		return c.open, true
	}
	return nil, false
}
