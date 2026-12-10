package sessionui

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	hostmachine "github.com/NielsdaWheelz/skidbladnir/internal/machine"
)

type usageAccount struct {
	machine fleetclient.Machine
	api.UsageHistoryAccount
}

// usageHistoryView is the spend view's range, filters and reads, kept while
// the browser runs.
type usageHistoryView struct {
	days              int
	machine, provider string // "" is every machine, every provider
	account           usageAccount
	cursor            string // the row id the cursor rests on
	fleet, selected   []fleetclient.Machine
	asOf              time.Time // the read's clock in the viewer's zone
	generation        uint64
	cancel            context.CancelFunc
	sources           map[string]source // by machine handle, one per machine read
	price             priceFold
}

type source interface{ source() }
type sourceReading struct{}
type sourceReady struct{ page api.UsageHistory }
type sourceFailed struct{ err error }

func (sourceReading) source() {}
func (sourceReady) source()   {}
func (sourceFailed) source()  {}

type usageHistoryMsg struct {
	view       *usageHistoryView
	generation uint64
	machine    string
	source     source
}

// viewerZone is the zone spend's days are read in. A model reads it when it is
// built, so no key waits on the file it may read.
func viewerZone() *time.Location {
	if zone := hostmachine.TimeZone(); zone.String() != "Local" {
		return zone
	}
	return time.UTC
}

// loadUsageHistory reads every machine of the machine filter again. The page
// names the filters and marks each machine reading before any reply.
func (m *model) loadUsageHistory() tea.Cmd {
	v := m.fold.usageHistory
	if v.cancel != nil {
		v.cancel()
	}
	machines := m.client.Machines()
	if len(machines) == 0 {
		if fallback := m.client.DefaultMachine(); fallback.Handle != "" {
			machines = []fleetclient.Machine{fallback}
		}
	}
	v.fleet, v.selected = nil, nil
	for _, machine := range machines {
		if machine.Handle != "" && !slices.ContainsFunc(v.fleet, func(seen fleetclient.Machine) bool { return seen.Handle == machine.Handle }) {
			v.fleet = append(v.fleet, machine)
		}
	}
	if !slices.ContainsFunc(v.fleet, func(machine fleetclient.Machine) bool { return machine.Handle == v.machine }) {
		v.machine = ""
	}
	for _, machine := range v.fleet {
		if v.machine == "" || v.machine == machine.Handle {
			v.selected = append(v.selected, machine)
		}
	}
	if at := slices.IndexFunc(v.selected, func(machine fleetclient.Machine) bool { return machine.Handle == v.account.machine.Handle }); at < 0 {
		v.account = usageAccount{}
	} else {
		v.account.machine = v.selected[at]
	}
	v.generation++
	v.asOf = m.now.In(m.zone)
	v.sources = make(map[string]source)
	for _, machine := range v.selected {
		v.sources[machine.Handle] = sourceReading{}
	}
	if len(v.selected) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(m.ctx, 90*time.Second)
	v.cancel = cancel
	generation, client, at := v.generation, m.client, v.asOf.UTC().Format(time.RFC3339Nano)
	var commands []tea.Cmd
	for _, machine := range v.selected {
		q := url.Values{"days": {strconv.Itoa(v.days)}, "at": {at}, "timeZone": {m.zone.String()}}
		if v.provider != "" {
			q.Set("provider", v.provider)
		}
		if v.account.ID != "" && v.account.machine.Handle == machine.Handle {
			q.Set("account", v.account.ID)
		}
		commands = append(commands, func() tea.Msg {
			var page api.UsageHistory
			read := func() error {
				return client.Review(ctx, machine.Handle, http.MethodGet, api.UsageHistoryPath+"?"+q.Encode(), nil, &page)
			}
			err := read()
			var failure *fleetclient.Failure
			if errors.As(err, &failure) && failure.Code == "InvalidRequest" {
				// Earlier gateways only accept the original date, account and zone filters.
				q.Del("at")
				err = read()
			}
			msg := usageHistoryMsg{view: v, generation: generation, machine: machine.Handle, source: sourceReady{page}}
			if err != nil {
				msg.source = sourceFailed{err}
			}
			return msg
		})
	}
	return tea.Batch(commands...)
}

// acceptUsageHistory takes a reply for the current read. A price fold whose row
// it takes away closes. Once every machine has answered, a cursor whose row did
// not return takes the first row.
func (m *model) acceptUsageHistory(message usageHistoryMsg) {
	v := m.fold.usageHistory
	if v != message.view || v.generation != message.generation {
		return
	}
	v.sources[message.machine] = message.source
	rows, at := m.spendRows()
	if _, closed := v.price.(priceClosed); !closed && (at < 0 || rows[at] != v.cursor) {
		v.price = priceClosed{}
	}
	if !v.settled() {
		return
	}
	v.cancel()
	if at >= 0 {
		v.cursor = rows[at]
	}
}

func (v *usageHistoryView) settled() bool {
	return !slices.ContainsFunc(v.selected, func(machine fleetclient.Machine) bool {
		_, reading := v.sources[machine.Handle].(sourceReading)
		return reading
	})
}

// counting is the machines the filter counts: an account's machine alone,
// else every machine read. The others are read so that a can cycle.
func (v *usageHistoryView) counting() []fleetclient.Machine {
	if v.account.ID != "" {
		return []fleetclient.Machine{v.account.machine}
	}
	return v.selected
}

// counted totals the machines, in fleet order, that answered for the window
// of the first that answered; every other machine is marked with why it adds
// nothing. Models are ordered by cost, the unpriced last by tokens.
func counted(sources map[string]source, machines []fleetclient.Machine) (page api.UsageHistory, marks map[string]string) {
	marks = make(map[string]string)
	models := make(map[[2]string]int)
	windowed := false
	for _, machine := range machines {
		var p api.UsageHistory
		switch s := sources[machine.Handle].(type) {
		case sourceReady:
			p = s.page
		case sourceFailed:
			marks[machine.Handle] = "no answer"
			continue
		default:
			marks[machine.Handle] = "reading…"
			continue
		}
		if !windowed {
			windowed = true
			page = api.UsageHistory{From: p.From, Until: p.Until, TimeZone: p.TimeZone, Days: p.Days}
			for _, row := range p.Periods {
				page.Periods = append(page.Periods, api.UsageHistoryRow{Label: row.Label})
			}
		}
		// Aligned reads share the viewer's anchor and zone. A stale host must not mix windows.
		if p.Days != page.Days || p.TimeZone != page.TimeZone || !p.From.Equal(page.From) || !p.Until.Equal(page.Until) ||
			!slices.EqualFunc(p.Periods, page.Periods, func(a, b api.UsageHistoryRow) bool { return a.Label == b.Label }) {
			marks[machine.Handle] = "not counted"
			continue
		}
		addUsage(&page.Totals, p.Totals)
		for i, row := range p.Periods {
			addUsage(&page.Periods[i].Totals, row.Totals)
		}
		for _, row := range p.Models {
			k := [2]string{row.Provider, row.Label}
			i, ok := models[k]
			if !ok {
				i = len(page.Models)
				models[k] = i
				page.Models = append(page.Models, api.UsageHistoryRow{Provider: row.Provider, Label: row.Label})
			}
			addUsage(&page.Models[i].Totals, row.Totals)
		}
	}
	cost := func(row api.UsageHistoryRow) float64 {
		if row.Totals.CostUSD == nil {
			return -1
		}
		return *row.Totals.CostUSD
	}
	slices.SortFunc(page.Models, func(a, b api.UsageHistoryRow) int {
		return cmp.Or(cmp.Compare(cost(b), cost(a)), cmp.Compare(b.Totals.Tokens, a.Totals.Tokens), cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Label, b.Label))
	})
	return page, marks
}

func addUsage(t *api.UsageHistoryTotals, v api.UsageHistoryTotals) {
	t.Input += v.Input
	t.Output += v.Output
	t.CacheRead += v.CacheRead
	t.CacheWrite += v.CacheWrite
	t.Reasoning += v.Reasoning
	t.Tokens += v.Tokens
	t.Sessions += v.Sessions
	t.Records += v.Records
	t.Reported += v.Reported
	t.Unpriced += v.Unpriced
	t.PremiumUSD += v.PremiumUSD
	if v.CostUSD != nil {
		if t.CostUSD == nil {
			t.CostUSD = new(float64)
		}
		*t.CostUSD += *v.CostUSD
	}
}
