package sessionui

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	hostmachine "github.com/NielsdaWheelz/skidbladnir/internal/machine"
)

type usageHistoryView struct {
	machine           fleetclient.Machine
	days              int
	provider, account string
	accounts          []api.UsageHistoryAccount
	hasMachinePicker  bool
	byTime, showKeys  bool
	offset            int
	generation        uint64
	cancel            context.CancelFunc
	page              *api.UsageHistory
	failure           string
}

type usageHistoryMsg struct {
	view       *usageHistoryView
	generation uint64
	page       api.UsageHistory
	err        error
}

func (m *model) openUsageHistory() tea.Cmd {
	machine := m.client.DefaultMachine()
	if row := m.selectedRow(); row != nil {
		machine = fleetclient.Machine{Label: row.Label, Handle: row.Machine}
	} else if machines := m.client.Machines(); len(machines) > 0 && !slices.Contains(machines, machine) {
		machine = machines[0]
	}
	m.fold = fold{kind: foldUsageHistory, usageHistory: &usageHistoryView{machine: machine, days: 30, hasMachinePicker: len(m.client.Machines()) > 1}}
	return m.loadUsageHistory()
}

func (m *model) loadUsageHistory() tea.Cmd {
	v := m.fold.usageHistory
	if v.cancel != nil {
		v.cancel()
	}
	ctx, cancel := context.WithTimeout(m.ctx, 90*time.Second)
	v.cancel = cancel
	v.generation++
	generation, machine, client := v.generation, v.machine.Handle, m.client
	v.page, v.failure, v.offset = nil, "", 0
	q := url.Values{"days": {strconv.Itoa(v.days)}}
	if v.provider != "" {
		q.Set("provider", v.provider)
	}
	if v.account != "" {
		q.Set("account", v.account)
	}
	if location := hostmachine.TimeZone(); location.String() != "Local" {
		q.Set("timeZone", location.String())
	}
	path := api.UsageHistoryPath + "?" + q.Encode()
	return func() tea.Msg {
		defer cancel()
		msg := usageHistoryMsg{view: v, generation: generation}
		msg.err = client.Review(ctx, machine, http.MethodGet, path, nil, &msg.page)
		return msg
	}
}

func usageCost(t api.UsageHistoryTotals) string {
	if t.CostUSD == nil {
		return "cost unavailable"
	}
	amount := fmt.Sprintf("$%.2f", *t.CostUSD)
	if *t.CostUSD > 0 && *t.CostUSD < 0.01 {
		amount = "$" + strings.TrimRight(fmt.Sprintf("%.6f", *t.CostUSD), "0")
		if *t.CostUSD < 0.000001 {
			amount = "<$0.000001"
		}
	}
	source := "model estimate"
	if t.Reported == t.Records-t.Unpriced {
		source = "reported"
	} else if t.Reported > 0 {
		source = "reported + estimated"
	}
	if t.Unpriced > 0 {
		return fmt.Sprintf("%s %s subtotal · %d unpriced", amount, source, t.Unpriced)
	}
	return amount + " " + source
}

func (v *usageHistoryView) window(capacity, width int) ([]line, textWindow) {
	account := "all accounts"
	for _, a := range v.accounts {
		if a.ID == v.account {
			account = a.Label
			break
		}
	}
	period := fmt.Sprintf("%dd", v.days)
	if v.days == 1 {
		period = "24h"
	}
	header := []line{{{text: "usage history · " + displaytext.SingleLine(v.machine.Label), bold: true}}}
	filters := period + " · " + cmp.Or(v.provider, "all providers") + " · " + account
	text := []string{filters}
	if v.showKeys {
		text = append(text, "1–4  range     tab  model/time", "p  provider     a  account", "↑↓  scroll     pgup/pgdown  page", "ctrl-r  refresh     esc  back")
		if v.hasMachinePicker {
			text = append(text, "m  machine")
		}
	}
	switch {
	case v.failure != "":
		text = append(text, v.failure)
	case v.page == nil:
		text = append(text, "reading local usage…")
	default:
		p := v.page
		dateFormat := time.DateOnly
		if v.days == 1 {
			dateFormat = "Jan 02 15:04 MST"
		}
		end := p.Until
		if v.days != 1 {
			end = end.Add(-time.Nanosecond)
		}
		text = append(text, p.From.Format(dateFormat)+" – "+end.Format(dateFormat))
		if p.RetainedFrom != nil {
			text = append(text, "retained from "+p.RetainedFrom.Format("Jan 02 2006 15:04 -07:00"))
		}
		if len(p.Incomplete) > 0 {
			var missing []string
			for _, a := range p.Accounts {
				if slices.Contains(p.Incomplete, a.ID) {
					missing = append(missing, a.Label)
				}
			}
			text = append(text, "partial history · "+strings.Join(missing, ", "))
		}
		t := p.Totals
		sessionNoun := "sessions"
		if t.Sessions == 1 {
			sessionNoun = "session"
		}
		text = append(text, fmt.Sprintf("%d tokens · %d %s", t.Tokens, t.Sessions, sessionNoun), usageCost(t))
		if t.PremiumUSD > 0 {
			text = append(text, fmt.Sprintf("includes $%.4f speed premium", t.PremiumUSD))
		}
		text = append(text, fmt.Sprintf("%d input · %d output (%d reasoning)", t.Input, t.Output, t.Reasoning), fmt.Sprintf("%d cache read · %d cache write", t.CacheRead, t.CacheWrite))
		rows := p.Models
		title := "by model"
		if v.byTime {
			rows = p.Periods
			title = "by day"
			if v.days == 1 {
				title = "by hour"
			}
		}
		if t.Records == 0 {
			text = append(text, "no usage in this range")
		} else {
			text = append(text, "", title)
			for _, row := range rows {
				label := row.Label
				if row.Provider != "" {
					label = row.Provider + " · " + label
				}
				cost := usageCost(row.Totals)
				if row.Totals.Records == 0 {
					cost = "—"
				}
				text = append(text, fmt.Sprintf("%s  %d tokens · %s", label, row.Totals.Tokens, cost))
			}
		}
	}
	window := textWindow{rows: wrappedParagraphs(text, width), room: max(0, capacity-len(header))}
	if window.last() > 0 && window.room > 0 {
		start := min(v.offset, window.last())
		header[0] = append(header[0], span{text: fmt.Sprintf("  ↑↓ %d–%d/%d", start+1, start+window.room, len(window.rows)), role: quietRole})
	}
	return header, window
}

func (m *model) usageHistoryKeys() []key {
	v := m.fold.usageHistory
	scroll := func(step int) tea.Cmd {
		f := m.chrome()
		_, window := v.window(m.fold.capacity(f.body), max(0, f.rowWidth-rowNameStart))
		v.offset = max(0, min(v.offset+step, window.last()))
		return nil
	}
	keys := []key{
		{keys: []string{"?"}, show: "?", label: "keys", keep: true, act: func(*model) tea.Cmd { v.showKeys = !v.showKeys; v.offset = 0; return nil }},
		{keys: []string{"esc", "q"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd { v.cancel(); m.fold = fold{}; return nil }},
		{keys: []string{"tab"}, show: "tab", label: "model/time", rank: 1, act: func(*model) tea.Cmd { v.byTime = !v.byTime; v.offset = 0; return nil }},
		{keys: []string{"p"}, show: "p", label: "provider", rank: 2, act: func(m *model) tea.Cmd {
			providers := []string{"", "Codex", "Claude"}
			v.provider = providers[(slices.Index(providers, v.provider)+1)%len(providers)]
			v.account = ""
			return m.loadUsageHistory()
		}},
		{keys: []string{"a"}, show: "a", label: "account", rank: 3, act: func(m *model) tea.Cmd {
			ids := []string{""}
			for _, a := range v.accounts {
				if v.provider == "" || a.Provider == v.provider {
					ids = append(ids, a.ID)
				}
			}
			v.account = ids[(slices.Index(ids, v.account)+1)%len(ids)]
			return m.loadUsageHistory()
		}},
		{keys: []string{"up", "k"}, show: "↑↓", label: "scroll", act: func(*model) tea.Cmd { return scroll(-1) }},
		{keys: []string{"down", "j"}, act: func(*model) tea.Cmd { return scroll(1) }},
		{keys: []string{"pgup"}, act: func(*model) tea.Cmd { return scroll(-max(1, m.height/2)) }},
		{keys: []string{"pgdown"}, act: func(*model) tea.Cmd { return scroll(max(1, m.height/2)) }},
		{keys: []string{"ctrl+r"}, show: "ctrl-r", label: "refresh", act: (*model).loadUsageHistory},
	}
	for i, days := range []int{1, 7, 30, 90} {
		k := key{keys: []string{strconv.Itoa(i + 1)}, act: func(m *model) tea.Cmd { v.days = days; return m.loadUsageHistory() }}
		if i == 0 {
			k.show = "1–4"
			k.label = "24h/7d/30d/90d"
			k.keep = true
		}
		keys = append(keys, k)
	}
	if machines := m.client.Machines(); len(machines) > 1 {
		keys = append(keys, key{keys: []string{"m"}, show: "m", label: "machine", act: func(m *model) tea.Cmd {
			v.machine = machines[(slices.Index(machines, v.machine)+1)%len(machines)]
			v.account = ""
			v.accounts = nil
			return m.loadUsageHistory()
		}})
	}
	return keys
}
