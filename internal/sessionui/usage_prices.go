package sessionui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/charmbracelet/x/ansi"
)

var usageDecimal = regexp.MustCompile(`(?i)^(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:e[+-]?[0-9]+)?$`)

var usagePriceFields = [4]string{"input", "output", "cache read", "cache write"}

type priceFold interface{ priceFold() }
type priceClosed struct{}
type priceEditing struct{ draft usagePriceDraft }
type priceWriting struct{ save *usagePriceSave } // in flight, saved or failed per machine

func (priceClosed) priceFold()  {}
func (priceEditing) priceFold() {}
func (priceWriting) priceFold() {}

type usagePriceDraft struct {
	model     string
	fields    [4]string
	touched   [4]bool
	mixed     [4]bool
	field     int
	clear     bool
	targets   []fleetclient.Machine
	originals map[string]map[string]api.UsagePrice // captured when the fold opened
	error     string
}
type usagePriceSave struct {
	draft    usagePriceDraft
	edits    api.UsagePrice
	prepared map[string]api.UsagePriceChange // retain the exact request after dispatch
	results  map[string]error                // absent while a machine is in flight
}
type usagePriceMsg struct {
	save     *usagePriceSave
	machine  fleetclient.Machine
	prepared *api.UsagePriceChange
	err      error
}

// editPrice opens the fold on the model's price as the filter's machines hold
// it: a field shows the value they share, and stays empty where they differ or
// one was not read.
func (v *usageHistoryView) editPrice(model string) {
	d := usagePriceDraft{model: model, targets: slices.Clone(v.selected), originals: make(map[string]map[string]api.UsagePrice)}
	var first [4]string
	for i, machine := range d.targets {
		s, ok := v.sources[machine.Handle].(sourceReady)
		if !ok {
			continue
		}
		d.originals[machine.Handle] = s.page.PriceOverrides
		price := s.page.PriceOverrides[model]
		for j, r := range []*float64{price.Input, price.Output, price.CacheRead, price.CacheWrite} {
			rate := ""
			if r != nil {
				rate = strconv.FormatFloat(*r, 'g', -1, 64)
			}
			if i == 0 {
				first[j] = rate
			}
			d.mixed[j] = d.mixed[j] || first[j] != rate
		}
	}
	for i, value := range first {
		if !d.mixed[i] && len(d.originals) == len(d.targets) {
			d.fields[i] = value
		}
	}
	v.price = priceEditing{d}
}

func (d usagePriceDraft) parseEdits() (api.UsagePrice, error) {
	var edits api.UsagePrice
	fields := []**float64{&edits.Input, &edits.Output, &edits.CacheRead, &edits.CacheWrite}
	for i, p := range fields {
		if !d.touched[i] {
			continue
		}
		raw := strings.TrimSpace(d.fields[i])
		if raw == "" && i >= 2 {
			continue
		}
		raw = strings.Replace(raw, ",", ".", 1)
		n, err := strconv.ParseFloat(raw, 64)
		if !usageDecimal.MatchString(raw) || err != nil || math.IsInf(n, 0) {
			return edits, fmt.Errorf("%s needs a nonnegative price", usagePriceFields[i])
		}
		*p = &n
	}
	return edits, nil
}

func (s *usagePriceSave) change(original api.UsagePrice) (api.UsagePriceChange, error) {
	change := api.UsagePriceChange{Model: s.draft.model}
	if s.draft.clear {
		return change, nil
	}
	if s.draft.touched[0] {
		original.Input = s.edits.Input
	}
	if s.draft.touched[1] {
		original.Output = s.edits.Output
	}
	if s.draft.touched[2] {
		original.CacheRead = s.edits.CacheRead
	}
	if s.draft.touched[3] {
		original.CacheWrite = s.edits.CacheWrite
	}
	if original.Input == nil {
		return change, errors.New("input needs a nonnegative price")
	}
	if original.Output == nil {
		return change, errors.New("output needs a nonnegative price")
	}
	change.Price = &original
	return change, nil
}

// saveUsagePrice writes the draft to its targets, or refuses it on the fold's
// problem line.
func (m *model) saveUsagePrice(d usagePriceDraft) tea.Cmd {
	v := m.fold.usageHistory
	edits, err := d.parseEdits()
	if err != nil {
		d.error = err.Error()
		v.price = priceEditing{d}
		return nil
	}
	save := &usagePriceSave{draft: d, edits: edits, prepared: make(map[string]api.UsagePriceChange), results: make(map[string]error)}
	v.price = priceWriting{save}
	return m.writeUsagePrices(save)
}

func (m *model) writeUsagePrices(save *usagePriceSave) tea.Cmd {
	var commands []tea.Cmd
	for _, machine := range save.draft.targets {
		if err, done := save.results[machine.Handle]; done && err == nil {
			continue
		}
		delete(save.results, machine.Handle)
		ctx, client := m.ctx, m.client
		prepared, wasSent := save.prepared[machine.Handle]
		originals, known := save.draft.originals[machine.Handle]
		commands = append(commands, func() tea.Msg {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			msg := usagePriceMsg{save: save, machine: machine}
			if !wasSent {
				if !known && !save.draft.clear {
					var page api.UsageHistory
					if err := client.Review(ctx, machine.Handle, http.MethodGet, api.UsageHistoryPath+"?days=1", nil, &page); err != nil {
						msg.err = fmt.Errorf("could not read current prices: %s", reviewError(err))
						return msg
					}
					originals = page.PriceOverrides
				}
				original, exists := originals[save.draft.model]
				var err error
				prepared, err = save.change(original)
				if err != nil {
					msg.err = err
					return msg
				}
				if exists && reflect.DeepEqual(prepared.Price, &original) {
					return msg
				}
			}
			msg.prepared = &prepared
			var got api.UsagePriceChange
			msg.err = client.Review(ctx, machine.Handle, http.MethodPut, api.UsagePricePath, prepared, &got)
			if msg.err == nil && !reflect.DeepEqual(got, prepared) {
				msg.err = errors.New("price acknowledgement differs from request")
			}
			return msg
		})
	}
	return tea.Batch(commands...)
}

// acceptUsagePrice takes a reply for the save the fold shows. Once every
// machine has saved, the fold closes and the page reads again; a failure keeps
// the fold on its lines and the page as it was read.
func (m *model) acceptUsagePrice(msg usagePriceMsg) tea.Cmd {
	v := m.fold.usageHistory
	if v == nil {
		return nil
	}
	writing, ok := v.price.(priceWriting)
	if !ok || writing.save != msg.save {
		return nil
	}
	save := writing.save
	if msg.prepared != nil {
		save.prepared[msg.machine.Handle] = *msg.prepared
	}
	save.results[msg.machine.Handle] = msg.err
	if len(save.results) != len(save.draft.targets) {
		return nil
	}
	for _, err := range save.results {
		if err != nil {
			return nil
		}
	}
	v.price = priceClosed{}
	text := "price saved · "
	if save.draft.clear {
		text = "price cleared · "
	}
	m.receipt(text + save.draft.model)
	return m.loadUsageHistory()
}

// failure is a failed machine's outcome and its reason, "" while the machine
// is in flight or saved.
func (s *usagePriceSave) failure(machine fleetclient.Machine) (outcome, reason string) {
	err := s.results[machine.Handle]
	if err == nil {
		return "", ""
	}
	outcome = "unconfirmed"
	var f *fleetclient.Failure
	_, prepared := s.prepared[machine.Handle]
	switch {
	case errors.As(err, &f) && f.Dispatch == "not_sent" && f.HTTPStatus >= 400:
		outcome = "rejected"
	case !prepared || f != nil && f.Dispatch == "not_sent":
		outcome = "not sent"
	}
	return outcome, reviewError(err)
}

// priceLines paints the price fold under its model row: the head, then the
// four fields while editing, or a line per machine while writing. Wide, it
// indents as the row grammar; narrow, it starts at the body's first cell. focus
// is the line a short body keeps in view: the focused field, else the last.
func priceLines(p priceFold, width int, wide bool) (lines []line, focus int) {
	var d usagePriceDraft
	switch p := p.(type) {
	case priceEditing:
		d = p.draft
	case priceWriting:
		d = p.save.draft
	default:
		return nil, 0
	}
	pad := ""
	if wide {
		pad = "  "
	}
	var names []string
	for _, machine := range d.targets {
		names = append(names, machine.Label)
	}
	head := [][]span{{{text: "price", bold: true}}, usageWords("usd per million tokens", quietRole), usageWords("saves to "+strings.Join(names, ", "), quietRole)}
	if d.clear {
		head = [][]span{{{text: "clear", bold: true}, {text: "price", bold: true}}, head[2]}
	}
	for _, l := range usagePacked(head, width-len(pad)) {
		lines = append(lines, append(line{{text: pad}}, l...))
	}
	// The gap after the bold title is the head's, quiet.
	if at := slices.IndexFunc(lines[0], func(s span) bool { return s.text == " · " }); at >= 0 {
		lines[0][at] = span{text: " · ", role: quietRole}
	}

	indent := pad + pad
	follow := func(l line, gap, note string, style role) {
		if note != "" && wide && l.width()+ansi.StringWidth(gap+note) <= width {
			l, note = append(l, span{text: gap + note, role: style}), ""
		}
		lines = append(lines, l)
		for _, n := range usagePacked([][]span{usageWords(note, style)}, width-len(indent)-2) {
			lines = append(lines, append(line{{text: indent + "  "}}, n...))
		}
	}
	if writing, ok := p.(priceWriting); ok {
		for _, machine := range d.targets {
			_, done := writing.save.results[machine.Handle]
			outcome, reason := writing.save.failure(machine)
			status := span{text: "saved"}
			switch {
			case !done:
				status = span{text: "saving…", role: quietRole}
			case outcome != "":
				status = span{text: outcome, role: emberRole}
			}
			label := ansi.Truncate(displaytext.SingleLine(machine.Label), width-len(indent)-2-ansi.StringWidth(status.text), "…")
			follow(line{{text: indent + label + "  "}, status}, " · ", reason, emberRole)
		}
		return lines, len(lines) - 1
	}
	for i, label := range usagePriceFields {
		focused := i == d.field
		value, note := span{text: d.fields[i], bold: focused}, ""
		switch {
		case !d.touched[i] && len(d.originals) < len(d.targets):
			value = span{text: "unread", role: quietRole, bold: focused}
		case !d.touched[i] && d.mixed[i]:
			value = span{text: "mixed", role: quietRole, bold: focused}
		case d.fields[i] == "":
			if !focused {
				value.text, value.role = "—", quietRole
			}
			if i >= 2 {
				note = "uses the input price"
			}
		}
		room := width - len(indent) - 13
		if focused {
			room--
		}
		value.text = trimField(value.text, room, focused)
		l := line{{text: indent}, {text: cell(label, 13), role: quietRole, bold: focused}, value}
		if focused {
			l, focus = append(l, span{text: "▏", role: quietRole}), len(lines)
		}
		follow(l, "  ", note, faintRole)
	}
	return lines, focus
}

// priceKeys are the fold's keys, the only keys while it is open. Typing
// reaches the focused field through editText.
func (m *model) priceKeys() []key {
	v := m.fold.usageHistory
	// Unbound, ctrl-r would fall through to the browser's refresh.
	keys := []key{{keys: []string{"ctrl+r"}, keepsResult: true, act: func(*model) tea.Cmd { return nil }}}
	if writing, ok := v.price.(priceWriting); ok {
		save := writing.save
		keys = append(keys, key{keys: []string{"esc"}, show: "esc", label: "close", keep: true, act: func(m *model) tea.Cmd {
			v.price = priceClosed{}
			return m.loadUsageHistory()
		}})
		if len(save.results) == len(save.draft.targets) {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "retry", rank: 1, act: func(m *model) tea.Cmd { return m.writeUsagePrices(save) }})
		}
		return keys
	}
	d := v.price.(priceEditing).draft
	move := func(step int) tea.Cmd {
		d.field = (d.field + step + len(d.fields)) % len(d.fields)
		v.price = priceEditing{d}
		return nil
	}
	return append(keys, []key{
		{keys: []string{"enter"}, show: "enter", label: "save", rank: 1, act: func(m *model) tea.Cmd { return m.saveUsagePrice(d) }},
		{keys: []string{"tab", "down"}, keepsResult: true, show: "tab", label: "next field", rank: 2, act: func(*model) tea.Cmd { return move(1) }},
		{keys: []string{"shift+tab", "up"}, keepsResult: true, act: func(*model) tea.Cmd { return move(-1) }},
		{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace},
		{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear field", rank: 3, act: func(*model) tea.Cmd {
			d.fields[d.field], d.touched[d.field], d.error = "", true, ""
			v.price = priceEditing{d}
			return nil
		}},
		{keys: []string{"esc"}, show: "esc", label: "cancel", keep: true, act: func(*model) tea.Cmd { v.price = priceClosed{}; return nil }},
	}...)
}
