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

type usageHistoryView struct {
	machines, selected   []fleetclient.Machine
	picking              map[string]bool
	cursor, days, offset int
	provider             string
	account              usageAccount
	byTime, showKeys     bool
	asOf                 time.Time
	generation           uint64
	cancel               context.CancelFunc
	sources              map[string]usageHistoryMsg
	page                 *api.UsageHistory
	priceScreen          string
	priceModel           fieldSelection[string]
	allMachines          bool
	draft                *usagePriceDraft
	save                 *usagePriceSave
}

type usageHistoryMsg struct {
	view           *usageHistoryView
	generation     uint64
	machine        fleetclient.Machine
	page           api.UsageHistory
	err            error
	windowMismatch bool
}

func (m *model) openUsageHistory() tea.Cmd {
	machines := m.client.Machines()
	if len(machines) == 0 {
		if fallback := m.client.DefaultMachine(); fallback.Handle != "" {
			machines = []fleetclient.Machine{fallback}
		}
	}
	if m.usageHistory == nil {
		m.usageHistory = &usageHistoryView{days: 30, allMachines: true}
	}
	v := m.usageHistory
	old := v.selected
	v.machines = nil
	v.selected = nil
	var accountMachine fleetclient.Machine
	seen := make(map[string]bool)
	for _, machine := range machines {
		if machine.Handle == "" || seen[machine.Handle] {
			continue
		}
		seen[machine.Handle] = true
		v.machines = append(v.machines, machine)
		if v.allMachines || slices.ContainsFunc(old, func(m fleetclient.Machine) bool { return m.Handle == machine.Handle }) {
			v.selected = append(v.selected, machine)
			if machine.Handle == v.account.machine.Handle {
				accountMachine = machine
			}
		}
	}
	if accountMachine.Handle == "" {
		v.account = usageAccount{}
	} else {
		v.account.machine = accountMachine
	}
	m.fold = fold{kind: foldUsageHistory, usageHistory: m.usageHistory}
	return m.loadUsageHistory()
}

func (m *model) loadUsageHistory() tea.Cmd {
	v := m.fold.usageHistory
	if v.cancel != nil {
		v.cancel()
	}
	v.generation++
	v.sources = make(map[string]usageHistoryMsg)
	v.page = nil
	v.offset = 0
	if len(v.selected) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(m.ctx, 90*time.Second)
	v.cancel = cancel
	generation, client := v.generation, m.client
	zone := hostmachine.TimeZone()
	if zone.String() == "Local" {
		zone = time.UTC
	}
	v.asOf = time.Now().In(zone)
	at := v.asOf.UTC().Format(time.RFC3339Nano)
	var commands []tea.Cmd
	for _, machine := range v.selected {
		q := url.Values{"days": {strconv.Itoa(v.days)}, "at": {at}, "timeZone": {zone.String()}}
		if v.provider != "" {
			q.Set("provider", v.provider)
		}
		if v.account.ID != "" && v.account.machine.Handle == machine.Handle {
			q.Set("account", v.account.ID)
		}
		commands = append(commands, func() tea.Msg {
			msg := usageHistoryMsg{view: v, generation: generation, machine: machine}
			read := func() error {
				return client.Review(ctx, machine.Handle, http.MethodGet, api.UsageHistoryPath+"?"+q.Encode(), nil, &msg.page)
			}
			msg.err = read()
			var failure *fleetclient.Failure
			if errors.As(msg.err, &failure) && failure.Code == "InvalidRequest" {
				// Earlier gateways only accept the original date, account and zone filters.
				q.Del("at")
				msg.err = read()
			}
			return msg
		})
	}
	return tea.Batch(commands...)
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

func (v *usageHistoryView) accept(msg usageHistoryMsg) {
	if v.generation != msg.generation {
		return
	}
	v.sources[msg.machine.Handle] = msg
	if len(v.sources) == len(v.selected) {
		v.cancel()
	}
	v.page = nil
	models := make(map[[2]string]int)
	for _, machine := range v.selected {
		s, ok := v.sources[machine.Handle]
		if !ok || s.err != nil || v.account.ID != "" && v.account.machine.Handle != machine.Handle {
			continue
		}
		p := s.page
		if v.page == nil {
			v.page = &api.UsageHistory{From: p.From, Until: p.Until, TimeZone: p.TimeZone, Days: p.Days}
			for _, row := range p.Periods {
				v.page.Periods = append(v.page.Periods, api.UsageHistoryRow{Label: row.Label})
			}
		}
		// Aligned reads share the viewer's anchor and zone. A stale host must not mix windows.
		s.windowMismatch = p.Days != v.page.Days || p.TimeZone != v.page.TimeZone || !p.From.Equal(v.page.From) || !p.Until.Equal(v.page.Until) || !slices.EqualFunc(p.Periods, v.page.Periods, func(a, b api.UsageHistoryRow) bool { return a.Label == b.Label })
		v.sources[machine.Handle] = s
		if s.windowMismatch {
			continue
		}
		addUsage(&v.page.Totals, p.Totals)
		for i, row := range p.Periods {
			addUsage(&v.page.Periods[i].Totals, row.Totals)
		}
		for _, row := range p.Models {
			k := [2]string{row.Provider, row.Label}
			i, ok := models[k]
			if !ok {
				i = len(v.page.Models)
				models[k] = i
				v.page.Models = append(v.page.Models, api.UsageHistoryRow{Provider: row.Provider, Label: row.Label})
			}
			addUsage(&v.page.Models[i].Totals, row.Totals)
		}
	}
	if v.page != nil {
		slices.SortFunc(v.page.Models, func(a, b api.UsageHistoryRow) int {
			return cmp.Or(cmp.Compare(b.Totals.Tokens, a.Totals.Tokens), cmp.Compare(a.Provider, b.Provider), cmp.Compare(a.Label, b.Label))
		})
	}
}

func (v *usageHistoryView) accounts() []usageAccount {
	accounts := []usageAccount{{}}
	for _, machine := range v.selected {
		source, ok := v.sources[machine.Handle]
		if !ok || source.err != nil {
			continue
		}
		for _, a := range source.page.Accounts {
			if v.provider == "" || v.provider == a.Provider {
				accounts = append(accounts, usageAccount{machine, a})
			}
		}
	}
	return accounts
}
