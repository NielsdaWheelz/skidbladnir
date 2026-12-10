package sessionui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/terminalclient"
	"github.com/charmbracelet/x/ansi"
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

type approvalURLResult struct {
	operation statusOperation
	err       error
}

type requestCardPanel uint8

const (
	requestOptions requestCardPanel = iota
	requestFormPanel
	requestNote
	requestDetails
	requestReceipt
)

type requestCardSurface struct {
	panel         requestCardPanel
	field, choice int
	entry         string
	check         bool
}

func (c passageRequestCard) surface(pick int) requestCardSurface {
	switch {
	case c.locked:
		return requestCardSurface{panel: requestReceipt, check: c.check}
	case c.edit.details:
		return requestCardSurface{panel: requestDetails}
	case c.request.Question != nil && !c.edit.exiting:
		return requestCardSurface{panel: requestFormPanel, field: c.form.field, choice: c.form.choice, entry: c.form.entry}
	}
	choice := pick - 1
	if options := c.options(); pick == 0 && len(options) != 0 && options[0].Kind.Leads() {
		choice = 0
	}
	if c.edit.editing {
		return requestCardSurface{panel: requestNote, choice: choice}
	}
	return requestCardSurface{panel: requestOptions, choice: choice}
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
	if a, ok := p.local.RequestAttempts.forHandle(request.Handle); ok {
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
			c.locked = !a.retryable()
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

func (c passageRequestCard) view(width, height int, focused bool, pick int) cardFrame {
	d := c.request.Display
	summary := d.Summary
	if c.request.Requester.Work != "" {
		summary += " · " + c.request.Requester.Label
	}
	title := func(right string) cardRow {
		return cardRow{frameLine(line{{text: "? ", role: emberRole}, {text: summary, bold: true}}, right, width), -1}
	}
	if !focused {
		return cardFrame{rows: []cardRow{title(c.receipt)}}
	}
	input := cardInput{surface: c.surface(pick)}
	choice := input.surface.choice
	if input.surface.panel == requestReceipt {
		next := "esc draft"
		if c.check {
			next = "r check · " + next
		}
		result := cardRow{frameLine(line{{text: c.receipt, bold: true}}, next, width), -1}
		if height == 1 {
			return cardFrame{rows: []cardRow{result}, input: input}
		}
		return cardFrame{rows: []cardRow{title(c.position), result}, input: input}
	}
	var rows []cardRow
	add := func(text string, id int) {
		for _, part := range wrapped(text, width) {
			rows = append(rows, cardRow{line{{text: part, bold: id >= 0 && id == choice}}, id})
		}
	}
	addVerbatim := func(text string, id int) {
		var safe strings.Builder
		for _, r := range text {
			if r != '\n' && displaytext.ReplacedOnDisplay(r) {
				fmt.Fprintf(&safe, "\\u{%x}", r)
			} else {
				safe.WriteRune(r)
			}
		}
		hit := id
		if input.surface.panel != requestOptions {
			hit = -1
		}
		for part := range strings.SplitSeq(ansi.Hardwrap(safe.String(), max(1, width), true), "\n") {
			rows = append(rows, cardRow{line{{text: part, bold: id >= 0 && id == choice}}, hit})
		}
	}
	operation := ""
	link := c.request.Approval != nil && c.request.Approval.Operation.URL != nil
	if a := c.request.Approval; a != nil {
		switch a.Operation.Kind {
		case api.OperationCommand:
			operation = a.Operation.Command.Text
		case api.OperationStdin:
			operation = a.Operation.Stdin.Text
		case api.OperationNetwork:
			operation = a.Operation.Network.Command
		case api.OperationURL:
			operation = a.Operation.URL.URL
		}
	}
	if input.surface.panel == requestFormPanel {
		rows = append(rows, title(c.position))
		if c.receipt != "" {
			add(c.receipt, -1)
		}
		lines, selected := c.form.lines(*c.request.Question)
		header, active := len(rows), len(rows)
		for i, line := range lines {
			if i == selected {
				active = len(rows)
			}
			add(line, -1)
		}
		if len(rows) > height {
			if height <= 2 {
				return cardFrame{rows: rows[active : active+1], input: input}
			}
			header = min(header+1, height-2)
			end, room := len(rows)-1, height-header-1
			start := min(max(header, active), end-room)
			shown := append([]cardRow(nil), rows[:header]...)
			shown = append(shown, rows[start:start+room]...)
			rows = append(shown, rows[end])
		}
		return cardFrame{rows: rows, input: input}
	}
	if input.surface.panel == requestDetails {
		if operation != "" {
			addVerbatim(operation, -1)
		}
		if d.Details != "" && d.Details != operation {
			addVerbatim(d.Details, -1)
		}
		if q := c.request.Question; q != nil && !c.edit.exiting {
			field := q.Fields[c.form.field]
			if field.Choice != nil {
				addVerbatim(field.Prompt, -1)
				for i, option := range field.Choice.Choices {
					addVerbatim(fmt.Sprintf("%d %s", i+1, option.Label), -1)
				}
			}
		} else {
			for i, option := range c.options() {
				addVerbatim(fmt.Sprintf("%d %s", i+1, option.Label), -1)
			}
		}
		keys := []string{"↑↓ line", "pgup/pgdn page", "home/end", "space back", "esc draft"}
		if link {
			keys = append([]string{"o open link", "y copy link"}, keys...)
		}
		hints := keyHintRows(width, keys...)
		hints = hints[:min(len(hints), max(0, height-1))]
		visible := max(1, height-len(hints))
		end := max(0, len(rows)-visible)
		start := min(c.edit.scroll, end)
		rows = rows[start:min(start+visible, len(rows))]
		for _, hint := range hints {
			rows = append(rows, cardRow{line{{text: hint, role: quietRole}}, -1})
		}
		if len(rows) == 0 {
			rows = append(rows, title(""))
		}
		input.scroll = &cardScroll{end: end, page: max(1, visible-1)}
		return cardFrame{rows: rows, input: input}
	}
	rows = append(rows, title(c.position))
	for _, text := range append([]string{d.Context}, d.Preview...) {
		if text != "" {
			add(text, -1)
		}
	}
	if operation != "" && !strings.Contains(summary, operation) {
		addVerbatim(operation, -1)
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
		addVerbatim(fmt.Sprintf("%s%d %s", mark, i+1, option.Label), i)
	}
	if c.edit.editing {
		add("note · "+c.edit.note, -1)
		add("enter send · esc back", -1)
		focus = len(rows) - 1
	} else {
		hints := "↑↓ move · 1–9 pick · space details · esc draft"
		if link {
			hints = "o open link · y copy link · " + hints
		}
		if choice >= 0 && choice < len(options) {
			option := options[choice]
			label := option.Label
			if ansi.StringWidth(label) > width/3 {
				label = "choose"
			}
			hints = "enter " + label + " · " + hints
			if option.Note {
				hints = "tab note · " + hints
			}
		}
		add(hints, -1)
	}
	if len(rows) > height {
		if height == 1 {
			if c.edit.editing {
				return cardFrame{rows: rows[focus-1 : focus], input: input}
			}
			at := min(max(choice, 0), len(options)-1)
			row := title(c.position)
			if at >= 0 {
				row.text = frameLine(line{{text: "? ", role: emberRole}, {text: summary, bold: true}},
					options[at].Label+" · "+c.position, width)
				row.choice = at
			}
			return cardFrame{rows: []cardRow{row}, choices: len(options), input: input}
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
	return cardFrame{rows: rows, choices: len(options), input: input}
}

func (c passageRequestCard) key(raw tea.Msg, pick int, input cardInput) (cardEffect, bool) {
	surface := c.surface(pick)
	if _, clicked := raw.(tea.MouseClickMsg); clicked {
		if input.surface.panel != requestOptions {
			return nil, true
		}
		input.surface.choice = surface.choice // The hit identifies the visible option, not the highlight.
		raw = tea.KeyPressMsg{Code: tea.KeyEnter}
	}
	if input.surface != surface {
		return nil, true
	}
	if surface.panel == requestFormPanel {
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
	if surface.panel == requestReceipt {
		if name == "r" && c.check {
			return func(p *passageView) tea.Cmd { return p.observeCard(handle) }, true
		}
		return nil, name == "enter" || len(name) == 1 && name[0] >= '1' && name[0] <= '9'
	}
	options := c.options()
	choice := surface.choice
	if surface.panel == requestNote && choice >= 0 && choice < len(options) {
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
	if a := c.request.Approval; a != nil && a.Operation.URL != nil {
		url := a.Operation.URL.URL
		switch name {
		case "o":
			return func(p *passageView) tea.Cmd {
				op, ctx := p.browser.status.beginEffect(), p.ctx
				return func() tea.Msg { return approvalURLResult{op, terminalclient.OpenApplicationURL(ctx, url)} }
			}, true
		case "y":
			return func(p *passageView) tea.Cmd { return p.browser.status.copy(p.ctx, url, "link") }, true
		}
	}
	if name == "space" {
		return func(p *passageView) tea.Cmd {
			p.requestEdit = requestCardEdit{handle: handle, details: !c.edit.details, exiting: c.edit.exiting}
			return nil
		}, true
	}
	if surface.panel == requestDetails {
		return func(p *passageView) tea.Cmd {
			if name == "esc" {
				p.requestEdit = requestCardEdit{}
				p.readerFocus = readerFocus{focus: passageEditor}
				return nil
			}
			scroll := input.scroll
			if scroll == nil {
				return nil
			}
			at := min(p.requestEdit.scroll, scroll.end)
			switch name {
			case "up":
				at--
			case "down":
				at++
			case "pgup":
				at -= scroll.page
			case "pgdown":
				at += scroll.page
			case "home":
				at = 0
			case "end":
				at = scroll.end
			}
			p.requestEdit.scroll = min(max(0, at), scroll.end)
			return nil
		}, true
	}
	if name == "esc" && c.edit.exiting {
		return func(p *passageView) tea.Cmd { p.requestEdit = requestCardEdit{}; return nil }, true
	}
	if name == "tab" && choice >= 0 && choice < len(options) && options[choice].Note {
		return func(p *passageView) tea.Cmd {
			p.requestEdit = requestCardEdit{handle: handle, editing: true}
			return nil
		}, true
	}
	if len(name) == 1 && name[0] >= '1' && int(name[0]-'1') < min(9, len(options)) {
		choice = int(name[0] - '1')
	} else if name != "enter" || choice < 0 || choice >= len(options) {
		return nil, name == "enter"
	}
	option := options[choice]
	return func(p *passageView) tea.Cmd {
		return p.answerCard(c.request, api.Answer{Kind: api.AnswerOption, Option: &api.OptionAnswer{ID: option.ID}}, option.Label)
	}, true
}
