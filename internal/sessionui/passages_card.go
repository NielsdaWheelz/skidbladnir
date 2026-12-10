package sessionui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type requestCardEdit struct {
	handle, note string
	editing      bool
	details      bool
	exiting      bool
	scroll       int
}

type passageRequestCard struct {
	request  api.Request
	position string
	receipt  string
	check    bool
	locked   bool
	edit     requestCardEdit
	form     requestForm
}

func (p *passageView) requestCard(request api.Request, index, total int) pendingCard {
	c := passageRequestCard{request: request, receipt: p.requestFailure[request.Handle]}
	if total > 1 {
		c.position = fmt.Sprintf("%d of %d", index+1, total)
	}
	if p.requestEdit.handle == request.Handle {
		c.edit = p.requestEdit
	}
	if form := p.requestForms[request.Handle]; form != nil {
		c.form = *form
	}
	if a, ok := p.local.RequestAttempts[request.Handle]; ok {
		c.locked = true
		provider := a.Target.Foreground.Provider
		switch {
		case p.requestFlight == a.Action:
			c.receipt = "sending " + defaultLabel(a.Label, "answer") + "…"
			if p.requestChecking {
				c.receipt = "checking…"
			}
		case a.Receipt == nil:
			c.check, c.receipt = true, fleetclient.RequestReplyLostWords(provider, false)
		default:
			c.receipt = fleetclient.RequestReceiptWords(*a.Receipt, provider, a.Label)
			c.check = a.Receipt.State == api.ReceiptRecorded || a.Receipt.State == api.ReceiptWriting
			c.locked = !(a.Receipt.State == api.ReceiptVoid || a.Receipt.State == api.ReceiptRefused && a.Receipt.Reason == api.ReasonInvalid)
		}
	}
	return c
}

func (c passageRequestCard) options() []api.Option {
	if approval := c.request.Approval; approval != nil {
		return approval.Options
	}
	return c.request.Question.Exits
}

func (c passageRequestCard) view(width, height int, focused bool, choice int) ([]cardRow, int) {
	d := c.request.Display
	summary := d.Summary
	if c.request.Requester.Work != "" {
		summary += " · " + c.request.Requester.Label
	}
	title := func(right string) cardRow {
		return cardRow{frameLine(line{{text: "? ", role: emberRole}, {text: summary, bold: true}}, right, width), -1}
	}
	if !focused {
		return []cardRow{title(c.receipt)}, 0
	}
	if c.locked {
		next := "esc draft"
		if c.check {
			next = "r check · " + next
		}
		result := cardRow{frameLine(line{{text: c.receipt, bold: true}}, next, width), -1}
		if height == 1 {
			return []cardRow{result}, 0
		}
		return []cardRow{title(c.position), result}, 0
	}
	var rows []cardRow
	add := func(text string, id int) {
		for _, part := range wrapped(text, width) {
			rows = append(rows, cardRow{line{{text: part, bold: id >= 0 && id == choice}}, id})
		}
	}
	operation := ""
	if c.request.Approval != nil && c.request.Approval.Operation.Command != nil {
		var command strings.Builder
		for _, r := range c.request.Approval.Operation.Command.Text {
			if r != '\n' && displaytext.ReplacedOnDisplay(r) {
				fmt.Fprintf(&command, "\\u{%x}", r)
			} else {
				command.WriteRune(r)
			}
		}
		operation = command.String()
	}
	if c.request.Question != nil && !c.edit.exiting && !c.edit.details {
		rows = append(rows, title(c.position))
		if c.receipt != "" {
			add(c.receipt, -1)
		}
		for _, line := range c.form.lines(*c.request.Question) {
			add(line, -1)
		}
		if len(rows) > height {
			rows = append(rows[:height-1], rows[len(rows)-1])
		}
		return rows, 0
	}
	if c.edit.details {
		if operation != "" {
			add(operation, -1)
		}
		add(d.Details, -1)
		visible := max(0, height-1)
		start := min(c.edit.scroll, max(0, len(rows)-visible))
		rows = rows[start:min(start+visible, len(rows))]
		return append(rows, title("↑↓ scroll · space back · esc draft")), 0
	}
	rows = append(rows, title(c.position))
	for _, text := range append([]string{d.Context}, d.Preview...) {
		if text != "" {
			add(text, -1)
		}
	}
	if operation != "" && !strings.Contains(summary, operation) {
		add(operation, -1)
	}
	if c.receipt != "" {
		add(c.receipt, -1)
	}
	options := c.options()
	focus := len(rows)
	for i, option := range options {
		mark := "  "
		if i == choice {
			focus, mark = len(rows), "› "
		}
		add(fmt.Sprintf("%s%d %s", mark, i+1, option.Label), i)
	}
	if c.edit.editing {
		add("note · "+c.edit.note, -1)
		add("enter send · esc back", -1)
		focus = len(rows) - 1
	} else if len(options) > 0 {
		option := options[min(max(choice, 0), len(options)-1)]
		hints := "↑↓ move · enter " + option.Label + " · space details · esc draft"
		if option.Note {
			hints = "tab note · " + hints
		}
		add(hints, -1)
	}
	if len(rows) > height {
		if height == 1 {
			at := min(max(choice, 0), len(options)-1)
			row := title(c.position)
			if at >= 0 {
				row.text = frameLine(line{{text: "? ", role: emberRole}, {text: summary, bold: true}},
					options[at].Label+" · "+c.position, width)
				row.choice = at
			}
			return []cardRow{row}, len(options)
		}
		end := len(rows)
		room := height - 1
		if height >= 4 && !c.edit.editing {
			end--
			room--
		}
		start := min(max(1, focus), end-room)
		shown := append([]cardRow{rows[0]}, rows[start:start+room]...)
		if end < len(rows) {
			shown = append(shown, rows[len(rows)-1])
		}
		rows = shown
	}
	return rows, len(options)
}

func (c passageRequestCard) key(raw tea.Msg, choice int) (cardEffect, bool) {
	if q := c.request.Question; q != nil && !c.locked && !c.edit.exiting && !c.edit.details {
		return c.formKey(raw)
	}
	key, ok := raw.(tea.KeyPressMsg)
	if !ok {
		if msg, pasted := raw.(tea.PasteMsg); pasted && c.edit.editing {
			return func(p *passageView) tea.Cmd { p.requestEdit.note += displaytext.SingleLine(msg.Content); return nil }, true
		}
		return nil, false
	}
	name, handle := key.String(), c.request.Handle
	if c.locked {
		if name == "r" && c.check {
			return func(p *passageView) tea.Cmd { return p.observeCard(handle) }, true
		}
		return nil, name == "enter" || len(name) == 1 && name[0] >= '1' && name[0] <= '9'
	}
	options := c.options()
	if c.edit.editing && choice < len(options) {
		return func(p *passageView) tea.Cmd {
			switch name {
			case "esc":
				p.requestEdit = requestCardEdit{}
			case "enter":
				note := p.requestEdit.note
				p.requestEdit = requestCardEdit{}
				option := options[choice]
				return p.answerCard(c.request, api.Answer{Kind: api.AnswerOption, Option: &api.OptionAnswer{ID: option.ID, Note: note}}, option.Label)
			case "backspace":
				runes := []rune(p.requestEdit.note)
				p.requestEdit.note = string(runes[:max(0, len(runes)-1)])
			default:
				p.requestEdit.note += key.Text
			}
			return nil
		}, true
	}
	if name == "esc" && c.edit.exiting {
		return func(p *passageView) tea.Cmd { p.requestEdit = requestCardEdit{}; return nil }, true
	}
	if name == "space" {
		return func(p *passageView) tea.Cmd {
			p.requestEdit = requestCardEdit{handle: handle, details: !c.edit.details}
			return nil
		}, true
	}
	if c.edit.details {
		return func(p *passageView) tea.Cmd {
			switch name {
			case "esc":
				p.requestEdit = requestCardEdit{}
				p.readerFocus = readerFocus{focus: passageEditor}
			case "up":
				p.requestEdit.scroll = max(0, p.requestEdit.scroll-1)
			case "down":
				p.requestEdit.scroll++
			}
			return nil
		}, true
	}
	if choice < 0 || choice >= len(options) {
		return nil, false
	}
	if name == "tab" && options[choice].Note {
		return func(p *passageView) tea.Cmd {
			p.requestEdit = requestCardEdit{handle: handle, editing: true}
			return nil
		}, true
	}
	if len(name) == 1 && name[0] >= '1' && int(name[0]-'1') < min(9, len(options)) {
		choice = int(name[0] - '1')
	} else if name != "enter" {
		return nil, false
	}
	option := options[choice]
	return func(p *passageView) tea.Cmd {
		return p.answerCard(c.request, api.Answer{Kind: api.AnswerOption, Option: &api.OptionAnswer{ID: option.ID}}, option.Label)
	}, true
}
