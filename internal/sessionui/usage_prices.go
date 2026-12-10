package sessionui

import (
	"context"
	"errors"
	"fmt"
	"maps"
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
)

var usageDecimal = regexp.MustCompile(`(?i)^(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:e[+-]?[0-9]+)?$`)

var usagePriceFields = [5]string{"model", "input", "output", "cache read (optional)", "cache write (optional)"}

type usagePriceDraft struct {
	fields          [5]string
	touched         [5]bool
	mixed           [4]bool
	field           int
	existing, clear bool
	targets         []fleetclient.Machine
	originals       map[string]map[string]api.UsagePrice // captured when the editor opened
	note, error     string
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

func (v *usageHistoryView) priceModels() []string {
	names := map[string]bool{}
	for _, m := range v.selected {
		ready, ok := v.sources[m.Handle].(sourceReady)
		if !ok {
			continue
		}
		s := ready.page
		for name := range s.PriceOverrides {
			names[name] = true
		}
		for _, row := range s.Models {
			names[row.Label] = true
		}
	}
	return slices.Sorted(maps.Keys(names))
}

func priceFields(price api.UsagePrice) [4]string {
	var fields [4]string
	for i, r := range []*float64{price.Input, price.Output, price.CacheRead, price.CacheWrite} {
		if r != nil {
			fields[i] = strconv.FormatFloat(*r, 'g', -1, 64)
		}
	}
	return fields
}

func (v *usageHistoryView) editPrice(name string) {
	d := &usagePriceDraft{existing: name != "", targets: slices.Clone(v.selected), originals: make(map[string]map[string]api.UsagePrice)}
	d.fields[0] = name
	var first [4]string
	for i, machine := range d.targets {
		s, ok := v.sources[machine.Handle].(sourceReady)
		if !ok {
			d.note = "some prices unavailable · each machine keeps its untouched rates"
			continue
		}
		d.originals[machine.Handle] = s.page.PriceOverrides
		rates := priceFields(s.page.PriceOverrides[name])
		if i == 0 {
			first = rates
		}
		for j := range rates {
			d.mixed[j] = d.mixed[j] || first[j] != rates[j]
		}
	}
	if d.existing {
		d.field = 1
		for i, value := range first {
			if !d.mixed[i] && len(d.originals) == len(d.targets) {
				d.fields[i+1] = value
			}
		}
	}
	v.draft = d
	v.priceScreen = "edit"
	v.offset = 0
}

func (d *usagePriceDraft) parseEdits() (api.UsagePrice, error) {
	var edits api.UsagePrice
	if strings.TrimSpace(d.fields[0]) == "" || strings.ContainsFunc(d.fields[0], displaytext.IsControl) {
		return edits, errors.New("enter an exact model name")
	}
	fields := []**float64{&edits.Input, &edits.Output, &edits.CacheRead, &edits.CacheWrite}
	for i, p := range fields {
		if !d.touched[i+1] {
			continue
		}
		raw := strings.TrimSpace(d.fields[i+1])
		if raw == "" && i >= 2 {
			continue
		}
		raw = strings.Replace(raw, ",", ".", 1)
		n, err := strconv.ParseFloat(raw, 64)
		if !usageDecimal.MatchString(raw) || err != nil || math.IsInf(n, 0) {
			return edits, fmt.Errorf("%s needs a nonnegative price", usagePriceFields[i+1])
		}
		*p = &n
	}
	return edits, nil
}

func (s *usagePriceSave) change(original api.UsagePrice) (api.UsagePriceChange, error) {
	change := api.UsagePriceChange{Model: strings.TrimSpace(s.draft.fields[0])}
	if s.draft.clear {
		return change, nil
	}
	if s.draft.touched[1] {
		original.Input = s.edits.Input
	}
	if s.draft.touched[2] {
		original.Output = s.edits.Output
	}
	if s.draft.touched[3] {
		original.CacheRead = s.edits.CacheRead
	}
	if s.draft.touched[4] {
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

func (s *usagePriceSave) matches(d *usagePriceDraft) bool {
	return s != nil && d != nil && s.draft.fields == d.fields && s.draft.touched == d.touched && s.draft.clear == d.clear && slices.Equal(s.draft.targets, d.targets) && reflect.DeepEqual(s.draft.originals, d.originals)
}

func (m *model) saveUsagePrice(d *usagePriceDraft) tea.Cmd {
	v := m.fold.usageHistory
	if len(d.targets) == 0 {
		d.error = "select at least one machine"
		return nil
	}
	if !v.save.matches(d) {
		edits, err := d.parseEdits()
		if err != nil {
			d.error = err.Error()
			return nil
		}
		v.save = &usagePriceSave{draft: *d, edits: edits, prepared: make(map[string]api.UsagePriceChange), results: make(map[string]error)}
	}
	return m.writeUsagePrices(false)
}

func (m *model) writeUsagePrices(retry bool) tea.Cmd {
	v := m.fold.usageHistory
	save := v.save
	v.priceScreen = "results"
	v.offset = 0
	var commands []tea.Cmd
	for _, machine := range save.draft.targets {
		err, done := save.results[machine.Handle]
		if done && err == nil || retry && !done {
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
				original, exists := originals[strings.TrimSpace(save.draft.fields[0])]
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

func (m *model) acceptUsagePrice(msg usagePriceMsg) tea.Cmd {
	v := m.usageHistory
	if v == nil || v.save != msg.save {
		return nil
	}
	save := v.save
	if msg.prepared != nil {
		save.prepared[msg.machine.Handle] = *msg.prepared
	}
	save.results[msg.machine.Handle] = msg.err
	if len(save.results) != len(save.draft.targets) {
		return nil
	}
	complete := true
	for _, err := range save.results {
		if err != nil {
			complete = false
			break
		}
	}
	if complete {
		v.save = nil
		if save.matches(v.draft) {
			v.draft = nil
		}
		name := strings.TrimSpace(save.draft.fields[0])
		v.priceModel.choice = &name
		if v.priceScreen == "results" {
			v.priceScreen = "list"
		}
	}

	if m.fold.usageHistory == v {
		return m.loadUsageHistory()
	}
	return nil
}

func (s *usagePriceSave) failure(machine fleetclient.Machine) string {
	err := s.results[machine.Handle]
	if err == nil {
		return ""
	}
	status := "price change unconfirmed"
	var f *fleetclient.Failure
	_, prepared := s.prepared[machine.Handle]
	switch {
	case errors.As(err, &f) && f.Dispatch == "not_sent" && f.HTTPStatus >= 400:
		status = "price change rejected"
	case !prepared || f != nil && f.Dispatch == "not_sent":
		status = "price change not sent"
	}
	return machine.Label + " · " + status + " · " + reviewError(err)
}

func (v *usageHistoryView) priceWindow(capacity, width int) ([]line, textWindow) {
	title := "custom model prices"
	var text []string
	switch v.priceScreen {
	case "edit":
		var names []string
		for _, machine := range v.draft.targets {
			names = append(names, displaytext.SingleLine(machine.Label))
		}
		text = append(text, "usd per million tokens · tab field · ctrl-s save · esc back", "machines · "+strings.Join(names, ", "), "without a cache rate, each machine uses its input rate")
		if !v.draft.existing && slices.ContainsFunc(v.draft.targets, func(m fleetclient.Machine) bool {
			_, exists := v.draft.originals[m.Handle][strings.TrimSpace(v.draft.fields[0])]
			return exists
		}) {
			text = append(text, "existing model · untouched fields keep their per-machine rates")
		}
		if v.draft.note != "" {
			text = append(text, v.draft.note)
		}
		for i, label := range usagePriceFields {
			cursor := "  "
			if v.draft.field == i {
				cursor = "› "
			}
			value := v.draft.fields[i]
			if i > 0 && v.draft.existing && !v.draft.touched[i] {
				if len(v.draft.originals) < len(v.draft.targets) {
					value = "unavailable · keep per machine"
				} else if v.draft.mixed[i-1] {
					value = "mixed · keep per machine"
				}
			}
			if i >= 3 && v.draft.touched[i] && value == "" {
				value = "clear · use each machine’s input rate"
			}
			text = append(text, cursor+label+"  "+displaytext.SingleLine(value))
		}
	case "results":
		title = "saving custom price · " + displaytext.SingleLine(v.save.draft.fields[0])
		text = append(text, "r retry remaining machines · esc back")
		for _, m := range v.save.draft.targets {
			status := "saving…"
			if err, done := v.save.results[m.Handle]; done {
				status = "saved"
				if err != nil {
					continue // Display the failed write above the footer.
				}
			}
			text = append(text, displaytext.SingleLine(m.Label)+" · "+status)
		}
	default:
		if len(v.selected) == 0 {
			text = append(text, "select machines to add, edit or clear a price · esc back")
		} else {
			text = append(text, "n add · enter edit · x clear · esc back")
		}
		if v.draft != nil {
			text = append(text, "e resume draft")
		}
		if v.save != nil {
			text = append(text, "r view write results")
		}
		models := v.priceModels()
		_, index, _ := v.priceModel.current(models)
		for i, name := range models {
			cursor := "  "
			if i == index {
				cursor = "› "
			}
			text = append(text, cursor+displaytext.SingleLine(name))
			if i != index {
				continue
			}
			for _, m := range v.selected {
				s, ok := v.sources[m.Handle].(sourceReady)
				status := "default"
				if !ok {
					status = "unavailable"
				} else if price, ok := s.page.PriceOverrides[name]; ok {
					rates := priceFields(price)
					status = "input " + rates[0] + " · output " + rates[1]
					if rates[2] != "" {
						status += " · cache read " + rates[2]
					}
					if rates[3] != "" {
						status += " · cache write " + rates[3]
					}
				}
				text = append(text, "  "+displaytext.SingleLine(m.Label)+" · "+status)
			}
		}
		if len(models) == 0 {
			text = append(text, "no models listed")
		}
	}
	header := []line{{{text: title, bold: true}}}
	window := textWindow{rows: wrappedParagraphs(text, width), room: max(0, capacity-len(header))}
	if window.last() > 0 && window.room > 0 {
		start := min(v.offset, window.last())
		header[0] = append(header[0], span{text: fmt.Sprintf("  ↑↓ %d–%d/%d", start+1, start+window.room, len(window.rows)), role: quietRole})
	}
	return header, window
}

func (m *model) usagePriceKeys() []key {
	v := m.fold.usageHistory
	back := key{keys: []string{"esc"}, show: "esc", label: "back", keep: true, act: func(*model) tea.Cmd {
		if v.priceScreen == "list" {
			v.priceScreen = ""
		} else {
			v.priceScreen = "list"
		}
		v.offset = 0
		return nil
	}}
	switch v.priceScreen {
	case "results":
		keys := []key{back}
		if len(v.save.results) == len(v.save.draft.targets) {
			keys = append(keys, key{keys: []string{"r"}, show: "r", label: "retry remaining machines", act: func(m *model) tea.Cmd { return m.writeUsagePrices(true) }})
		}
		return keys
	case "edit":
		d := v.draft
		move := func(step int) tea.Cmd {
			first := 0
			if d.existing {
				first = 1
			}
			count := len(d.fields) - first
			d.field = first + (d.field-first+count+step)%count
			return nil
		}
		return []key{back,
			{keys: []string{"tab", "down"}, keepsResult: true, show: "tab", label: "next field", act: func(*model) tea.Cmd { return move(1) }},
			{keys: []string{"shift+tab", "up"}, keepsResult: true, act: func(*model) tea.Cmd { return move(-1) }},
			{keys: []string{"backspace"}, keepsResult: true, act: (*model).backspace},
			{keys: []string{"ctrl+u"}, show: "ctrl-u", label: "clear field", act: func(*model) tea.Cmd { d.fields[d.field] = ""; d.touched[d.field] = true; d.error = ""; return nil }},
			{keys: []string{"ctrl+s"}, show: "ctrl-s", label: "save", keep: true, act: func(m *model) tea.Cmd {
				return m.saveUsagePrice(d)
			}},
		}
	}
	keys := []key{back}
	if v.save != nil {
		keys = append(keys, key{keys: []string{"r"}, show: "r", label: "write results", act: func(*model) tea.Cmd { v.priceScreen = "results"; v.offset = 0; return nil }})
		if len(v.save.results) < len(v.save.draft.targets) {
			return keys
		}
	}
	if v.draft != nil {
		keys = append(keys, key{keys: []string{"e"}, show: "e", label: "resume draft", act: func(*model) tea.Cmd { v.priceScreen = "edit"; v.offset = 0; return nil }})
	}
	if len(v.selected) == 0 {
		return keys
	}
	keys = append(keys, key{keys: []string{"n"}, show: "n", label: "add", act: func(*model) tea.Cmd { v.editPrice(""); return nil }})
	models := v.priceModels()
	if len(models) == 0 {
		return keys
	}
	if _, _, ok := v.priceModel.current(models); !ok && (v.priceModel.choice == nil || v.settled()) {
		v.priceModel.choice = &models[0]
	}
	for _, nav := range []struct {
		keys     []string
		previous bool
	}{{[]string{"up", "k"}, true}, {[]string{"down", "j"}, false}} {
		keys = append(keys, key{keys: nav.keys, act: func(*model) tea.Cmd {
			v.priceModel.cycle(models, nav.previous)
			_, index, _ := v.priceModel.current(models)
			v.offset = max(0, index-2)
			return nil
		}})
	}
	name, _, ok := v.priceModel.current(models)
	if !ok {
		return keys
	}
	return append(keys, key{keys: []string{"enter"}, show: "enter", label: "edit", act: func(*model) tea.Cmd { v.editPrice(name); return nil }},
		key{keys: []string{"x"}, show: "x", label: "clear", act: func(m *model) tea.Cmd {
			return m.saveUsagePrice(&usagePriceDraft{fields: [5]string{name}, clear: true, targets: slices.Clone(v.selected)})
		}})
}
