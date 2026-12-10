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

var priceDecimal = regexp.MustCompile(`(?i)^(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:e[+-]?[0-9]+)?$`)

var priceFields = [4]string{"input", "output", "cache read", "cache write"}

type priceFold interface{ priceFold() }
type priceClosed struct{}
type priceEditing struct{ draft priceDraft }
type priceWriting struct{ save *priceSave } // in flight, saved or failed per machine

func (priceClosed) priceFold()  {}
func (priceEditing) priceFold() {}
func (priceWriting) priceFold() {}

type priceDraft struct {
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
type priceSave struct {
	draft    priceDraft
	edits    [4]*float64
	prepared map[string]api.UsagePriceChange // retain the exact request after dispatch
	results  map[string]error                // absent while a machine is in flight
}
type priceMsg struct {
	save     *priceSave
	machine  fleetclient.Machine
	prepared *api.UsagePriceChange
	err      error
}

func priceRates(p *api.UsagePrice) [4]**float64 {
	return [4]**float64{&p.Input, &p.Output, &p.CacheRead, &p.CacheWrite}
}

// editPrice opens the fold on the model's price as the filter's machines hold
// it: a field shows the value they share, and stays empty where they differ or
// one was not read.
func (v *spendView) editPrice(model string) {
	d := priceDraft{model: model, targets: slices.Clone(v.selected), originals: make(map[string]map[string]api.UsagePrice)}
	var first [4]string
	for i, machine := range d.targets {
		s, ok := v.sources[machine.Handle].(sourceReady)
		if !ok {
			continue
		}
		d.originals[machine.Handle] = s.page.PriceOverrides
		price := s.page.PriceOverrides[model]
		for j, field := range priceRates(&price) {
			rate := ""
			if r := *field; r != nil {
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

func (d priceDraft) parseEdits() ([4]*float64, error) {
	var edits [4]*float64
	for i, touched := range d.touched {
		if !touched {
			continue
		}
		raw := strings.TrimSpace(d.fields[i])
		if raw == "" && i >= 2 {
			continue
		}
		raw = strings.Replace(raw, ",", ".", 1)
		n, err := strconv.ParseFloat(raw, 64)
		if !priceDecimal.MatchString(raw) || err != nil || math.IsInf(n, 0) {
			return edits, fmt.Errorf("%s needs a nonnegative price", priceFields[i])
		}
		edits[i] = &n
	}
	return edits, nil
}

func (s *priceSave) change(original api.UsagePrice) (api.UsagePriceChange, error) {
	change := api.UsagePriceChange{Model: s.draft.model}
	if s.draft.clear {
		return change, nil
	}
	for i, field := range priceRates(&original) {
		if s.draft.touched[i] {
			*field = s.edits[i]
		}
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

func (m *model) askPrice(d priceDraft) tea.Cmd {
	if len(d.targets) == 0 {
		return nil
	}
	p, v, row := m.page(), m.spend, m.spend.cursor
	var targets, routes, values []string
	for _, host := range d.targets {
		targets = append(targets, host.Label)
		routes = append(routes, m.client.CurrentRoute(host.Handle))
	}
	verb := "set price"
	if d.clear {
		verb = "clear price"
	}
	for i, changed := range d.touched {
		if changed {
			values = append(values, priceFields[i]+" "+d.fields[i])
		}
	}
	evidence := strings.Join(append(values, "on "+strings.Join(targets, ", ")), " · ")
	m.ask(&question{verb: verb, destructive: d.clear, check: func(m *model) barFacts {
		if p == nil || p != m.page() || m.pageSpend() != v || v.cursor != row || !slices.Equal(d.targets, v.selected) {
			return barFacts{ended: statusFailure{"price selection changed"}}
		}
		rows, at := m.spendRows()
		if at < 0 || rows[at].row != row || rows[at].price == nil || rows[at].price.model != d.model {
			return barFacts{ended: statusFailure{"price selection changed"}}
		}
		for i, host := range d.targets {
			if m.client.CurrentRoute(host.Handle) != routes[i] {
				return barFacts{ended: statusFailure{"machine changed · review the price again"}}
			}
		}
		facts := barFacts{subject: d.model, evidence: []string{evidence}}
		if _, err := d.parseEdits(); err != nil {
			facts.why = err.Error()
		}
		return facts
	}, perform: func(m *model) tea.Cmd { return m.savePrice(d) }})
	return nil
}

// savePrice writes the draft to its targets, or refuses it on the fold's
// problem line.
func (m *model) savePrice(d priceDraft) tea.Cmd {
	v := m.spend
	edits, err := d.parseEdits()
	if err != nil {
		d.error = err.Error()
		v.price = priceEditing{d}
		return nil
	}
	save := &priceSave{draft: d, edits: edits, prepared: make(map[string]api.UsagePriceChange), results: make(map[string]error)}
	v.price = priceWriting{save}
	return m.writePrices(save)
}

func (m *model) writePrices(save *priceSave) tea.Cmd {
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
			msg := priceMsg{save: save, machine: machine}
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

// acceptPrice takes a reply for the save the fold shows. Once every
// machine has saved, the fold closes and the page reads again; a failure keeps
// the fold on its lines and the page as it was read.
func (m *model) acceptPrice(msg priceMsg) tea.Cmd {
	v := m.pageSpend()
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
	return m.loadSpend()
}

// failure is a failed machine's outcome and its reason, "" while the machine
// is in flight or saved.
func (s *priceSave) failure(machine fleetclient.Machine) (outcome, reason string) {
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
	var d priceDraft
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
	lines = appendUsagePacked(nil, head, width, pad)
	// The gap after the bold title is the head's, quiet.
	if at := slices.IndexFunc(lines[0], func(s span) bool { return s.text == " · " }); at >= 0 {
		lines[0][at] = span{text: " · ", role: quietRole}
	}

	indent := pad + pad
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
			lines = append(lines, spendRowNote(line{{text: indent + label + "  "}, status}, width, wide, " · ", indent+"  ", span{text: reason, role: emberRole})...)
		}
		return lines, len(lines) - 1
	}
	for i, label := range priceFields {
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
		lines = append(lines, spendRowNote(l, width, wide, "  ", indent+"  ", span{text: note, role: faintRole})...)
	}
	return lines, focus
}

// priceKeys are the fold's keys, the only keys while it is open. Typing
// reaches the focused field through editText.
func (m *model) priceKeys() []key {
	v := m.spend
	// Unbound, ctrl-r would fall through to the browser's refresh.
	keys := []key{{keys: []string{"ctrl+r"}, keepsResult: true, act: func(*model) tea.Cmd { return nil }}}
	if writing, ok := v.price.(priceWriting); ok {
		save := writing.save
		keys = append(keys, key{keys: []string{"esc"}, show: "esc", label: "close", keep: true, act: func(m *model) tea.Cmd {
			v.price = priceClosed{}
			return m.loadSpend()
		}})
		if len(save.results) == len(save.draft.targets) {
			keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "retry", rank: 1, act: func(m *model) tea.Cmd { return m.writePrices(save) }})
		}
		return keys
	}
	d := v.price.(priceEditing).draft
	move := func(step int) tea.Cmd {
		d.field = (d.field + step + len(d.fields)) % len(d.fields)
		v.price = priceEditing{d}
		return nil
	}
	return append(keys,
		key{keys: []string{"enter"}, show: "enter", label: "save", rank: 1, act: func(m *model) tea.Cmd { return m.askPrice(d) }},
		key{keys: []string{"tab", "down"}, keepsResult: true, show: "tab", label: "next field", rank: 2, act: func(*model) tea.Cmd { return move(1) }},
		key{keys: []string{"shift+tab", "up"}, keepsResult: true, act: func(*model) tea.Cmd { return move(-1) }},
		key{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace},
		key{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear field", rank: 3, act: func(*model) tea.Cmd {
			d.fields[d.field], d.touched[d.field], d.error = "", true, ""
			v.price = priceEditing{d}
			return nil
		}},
		key{keys: []string{"esc"}, show: "esc", label: "cancel", keep: true, act: func(*model) tea.Cmd { v.price = priceClosed{}; return nil }})
}
