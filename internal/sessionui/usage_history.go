package sessionui

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetview/identity"
)

func usageDollars(amount float64) string {
	if amount > 0 && amount < 0.01 {
		return "<$0.01"
	}
	// Intl rounds decimal ties up. Nudge an exact decimal half-cent above the binary rounding boundary.
	if _, fraction, _ := strings.Cut(strconv.FormatFloat(amount, 'f', -1, 64), "."); len(fraction) == 3 && fraction[2] == '5' {
		amount = math.Nextafter(amount, math.Inf(1))
	}
	return fmt.Sprintf("$%.2f", amount)
}

func usageCost(t api.UsageHistoryTotals) string {
	amount := "cost unavailable"
	if t.CostUSD != nil {
		source := "estimated"
		if t.Reported == t.Records-t.Unpriced {
			source = "reported"
		} else if t.Reported > 0 {
			source = "reported + estimated"
		}
		amount = usageDollars(*t.CostUSD)
		if t.Unpriced > 0 {
			amount += " priced subtotal ·"
		}
		amount += " " + source
	}
	if t.Unpriced > 0 {
		return fmt.Sprintf("%s · no known rate for %d of %d records", amount, t.Unpriced, t.Records)
	}
	return amount
}

// Cutoffs bound what the reporting machines could observe. Bucket labels are
// local calendar dates for day views and elapsed hours for the rolling window.
type usageCoverage struct {
	first, full time.Time
	missing     bool
}

func (c *usageCoverage) add(start time.Time) {
	if c.first.IsZero() || start.Before(c.first) {
		c.first = start
	}
	if c.full.IsZero() || c.full.Before(start) {
		c.full = start
	}
}
func (c usageCoverage) bucket(p *api.UsageHistory, i int, zone *time.Location) string {
	if !c.full.After(p.From) && !c.missing {
		return ""
	}
	var unretained, partial bool
	if p.Days == 1 {
		start := p.From.Add(time.Duration(len(p.Periods)-1-i) * time.Hour)
		unretained = !start.Add(time.Hour).After(c.first)
		partial = start.Before(c.full)
	} else {
		date := p.Periods[i].Label
		unretained = date < c.first.In(zone).Format(time.DateOnly)
		// Exclude the cutoff instant: a midnight cutoff still covers that whole date.
		partial = date <= c.full.Add(-time.Nanosecond).In(zone).Format(time.DateOnly)
	}
	if unretained {
		return "outside retained history"
	}
	if partial || c.missing {
		return "partial coverage"
	}
	return ""
}

func (v *usageHistoryView) window(capacity, width int) ([]line, textWindow) {
	if v.priceScreen != "" {
		return v.priceWindow(capacity, width)
	}
	if v.picking != nil {
		text := []string{"space toggle · a all · n none · enter apply · esc cancel"}
		for i, machine := range v.machines {
			mark := "[ ]"
			if v.picking[machine.Handle] {
				mark = "[x]"
			}
			cursor := "  "
			if i == v.cursor {
				cursor = "› "
			}
			text = append(text, cursor+mark+" "+displaytext.SingleLine(machine.Label))
		}
		return usageWindowLines("select machines", text, capacity, width, v)
	}
	account := "all accounts"
	if v.account.ID != "" {
		account = displaytext.SingleLine(v.account.machine.Label) + " · " + identity.Configured(v.account.Provider, v.account.Label).Mark()
	}
	period := fmt.Sprintf("%dd", v.days)
	if v.days == 1 {
		period = "24h"
	}
	names := make([]string, 0, len(v.selected))
	for _, machine := range v.selected {
		names = append(names, displaytext.SingleLine(machine.Label))
	}
	title := "usage history · " + cmp.Or(strings.Join(names, ", "), "no machines selected")
	filters := period + " · " + cmp.Or(identity.Provider(v.provider).Mark(), "all providers") + " · " + account
	text := []string{filters, "m machines · c custom prices"}
	if v.showKeys {
		text = append(text, "1–4 range · tab model/time · p provider · a account", "↑↓ scroll · pgup/pgdown page · ctrl-r refresh · esc back")
	}
	var coverage usageCoverage
	for _, machine := range v.selected {
		if v.account.ID != "" && v.account.machine.Handle != machine.Handle {
			continue
		}
		msg, ok := v.sources[machine.Handle]
		label := displaytext.SingleLine(machine.Label)
		if !ok {
			coverage.missing = true
			text = append(text, label+" · reading local usage…")
			continue
		}
		if msg.err != nil {
			coverage.missing = true
			continue
		}
		p := msg.page
		if msg.windowMismatch {
			coverage.missing = true
			text = append(text, label+" · partial history · usage window differs")
			continue
		}
		if len(v.selected) > 1 {
			text = append(text, fmt.Sprintf("%s · %d tokens · %s", label, p.Totals.Tokens, usageCost(p.Totals)))
		}
		start := p.From
		if p.RetainedFrom != nil {
			start = *p.RetainedFrom
			text = append(text, label+" · retained from "+p.RetainedFrom.Format("Jan 02 2006 15:04 -07:00"))
		}
		coverage.add(start)
		if len(p.Incomplete) > 0 {
			coverage.missing = true
			var missing []string
			for _, a := range p.Accounts {
				if slices.Contains(p.Incomplete, a.ID) {
					missing = append(missing, identity.Configured(a.Provider, a.Label).Mark())
				}
			}
			text = append(text, label+" · partial history · "+strings.Join(missing, ", "))
		}
	}
	if v.page != nil {
		p := v.page
		dateFormat := time.DateOnly
		if v.days == 1 {
			dateFormat = "Jan 02 15:04 MST"
		}
		end := p.Until
		if v.days != 1 {
			end = end.Add(-time.Nanosecond)
		}
		dates := p.From.Format(dateFormat) + " – " + end.Format(dateFormat)
		partial := coverage.missing || coverage.full.After(p.From)
		if partial {
			dates = "partial · requested " + dates
		}
		text = append(text, dates+" · as of "+v.asOf.Format("15:04 MST"))
		t := p.Totals
		sessionNoun := "sessions"
		if t.Sessions == 1 {
			sessionNoun = "session"
		}
		text = append(text, fmt.Sprintf("%d tokens · %d %s", t.Tokens, t.Sessions, sessionNoun), usageCost(t))
		if t.PremiumUSD > 0 {
			text = append(text, "includes "+usageDollars(t.PremiumUSD)+" speed premium")
		}
		text = append(text, fmt.Sprintf("%d input · %d output (%d reasoning)", t.Input, t.Output, t.Reasoning), fmt.Sprintf("%d cache read · %d cache write", t.CacheRead, t.CacheWrite))
		rows := p.Models
		title := "by model"
		if v.byTime {
			rows = p.Periods
			title = "by day"
			if v.days == 1 {
				title = "by hour · bucket start"
			}
		}
		if t.Records == 0 {
			if partial {
				text = append(text, "no usage records in available history")
			} else {
				text = append(text, "no usage in this range")
			}
		} else {
			text = append(text, "", title)
			for i := 0; i < len(rows); i++ {
				row := rows[i]
				available := ""
				if v.byTime {
					available = coverage.bucket(p, i, v.asOf.Location())
				}
				if v.byTime && row.Totals.Records == 0 {
					first := i
					for i+1 < len(rows) && rows[i+1].Totals.Records == 0 && coverage.bucket(p, i+1, v.asOf.Location()) == available {
						i++
					}
					if i > first {
						status := "empty buckets"
						if available != "" {
							status = "buckets · " + available
						}
						text = append(text, fmt.Sprintf("%s – %s · %d %s", rows[i].Label, row.Label, i-first+1, status))
						continue
					}
				}
				label := identity.Model(row.Provider, row.Label).Mark()
				cost := usageCost(row.Totals)
				if row.Totals.Records == 0 {
					cost = "—"
				}
				if row.Totals.Records == 0 && available != "" {
					text = append(text, label+" · "+available)
					continue
				}
				if available != "" {
					cost += " · " + available
				}
				text = append(text, fmt.Sprintf("%s  %d tokens · %s", label, row.Totals.Tokens, cost))
			}
		}
	}
	return usageWindowLines(title, text, capacity, width, v)
}

func usageWindowLines(title string, text []string, capacity, width int, v *usageHistoryView) ([]line, textWindow) {
	header := []line{{{text: title, bold: true}}}
	if strings.HasPrefix(title, "usage history · ") {
		header[0] = append(usageTabs("history"), span{text: strings.TrimPrefix(title, "usage history · "), role: quietRole})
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
	if v.priceScreen != "" {
		return m.usagePriceKeys()
	}
	if v.picking != nil {
		return m.usageMachineKeys()
	}
	scroll := func(step int) tea.Cmd {
		f := m.chrome()
		_, window := v.window(m.fold.capacity(f.body), max(0, f.rowWidth-rowNameStart))
		v.offset = max(0, min(v.offset+step, window.last()))
		return nil
	}
	keys := []key{
		{keys: []string{"n"}, show: "n", label: "now", rank: 1, act: func(m *model) tea.Cmd { return m.openUsageTab("now") }},
		{keys: []string{"?"}, show: "?", label: "keys", keep: true, act: func(*model) tea.Cmd { v.showKeys = !v.showKeys; v.offset = 0; return nil }},
		{keys: []string{"esc", "q"}, show: "esc", label: "back", keep: true, act: func(m *model) tea.Cmd {
			if v.cancel != nil {
				v.cancel()
			}
			m.fold = fold{}
			return nil
		}},
		{keys: []string{"tab"}, keepsResult: true, show: "tab", label: "model/time", rank: 1, act: func(*model) tea.Cmd { v.byTime = !v.byTime; v.offset = 0; return nil }},
		{keys: []string{"p"}, show: "p", label: "provider", rank: 2, act: func(m *model) tea.Cmd {
			providers := []string{"", "Codex", "Claude"}
			v.provider = providers[(slices.Index(providers, v.provider)+1)%len(providers)]
			v.account = usageAccount{}
			return m.loadUsageHistory()
		}},
		{keys: []string{"a"}, show: "a", label: "account", rank: 3, act: func(m *model) tea.Cmd {
			accounts := v.accounts()
			v.account = accounts[(slices.Index(accounts, v.account)+1)%len(accounts)]
			return m.loadUsageHistory()
		}},
		{keys: []string{"up", "k"}, keepsResult: true, show: "↑↓", label: "scroll", act: func(*model) tea.Cmd { return scroll(-1) }},
		{keys: []string{"down", "j"}, keepsResult: true, act: func(*model) tea.Cmd { return scroll(1) }},
		{keys: []string{"pgup"}, keepsResult: true, act: func(*model) tea.Cmd { return scroll(-max(1, m.height/2)) }},
		{keys: []string{"pgdown"}, keepsResult: true, act: func(*model) tea.Cmd { return scroll(max(1, m.height/2)) }},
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
	keys = append(keys, key{keys: []string{"m"}, show: "m", label: "machines", act: func(*model) tea.Cmd {
		v.picking = make(map[string]bool)
		for _, machine := range v.selected {
			v.picking[machine.Handle] = true
		}
		v.offset = 0
		v.cursor = 0
		return nil
	}}, key{keys: []string{"c"}, show: "c", label: "custom prices", act: func(*model) tea.Cmd {
		v.priceScreen = "list"
		if v.save != nil {
			v.priceScreen = "results"
		}
		v.offset = 0
		return nil
	}})
	return keys
}

func (m *model) usageMachineKeys() []key {
	v := m.fold.usageHistory
	return []key{
		{keys: []string{"esc", "q"}, show: "esc", label: "cancel", act: func(*model) tea.Cmd { v.picking = nil; v.offset = 0; return nil }},
		{keys: []string{"up", "k"}, keepsResult: true, act: func(*model) tea.Cmd { v.cursor = max(0, v.cursor-1); v.offset = max(0, v.cursor-3); return nil }},
		{keys: []string{"down", "j"}, keepsResult: true, act: func(*model) tea.Cmd {
			v.cursor = min(len(v.machines)-1, v.cursor+1)
			v.offset = max(0, v.cursor-3)
			return nil
		}},
		{keys: []string{"space", " "}, show: "space", label: "toggle", act: func(*model) tea.Cmd {
			if len(v.machines) == 0 {
				return nil
			}
			h := v.machines[v.cursor].Handle
			v.picking[h] = !v.picking[h]
			return nil
		}},
		{keys: []string{"a"}, show: "a", label: "all", act: func(*model) tea.Cmd {
			for _, machine := range v.machines {
				v.picking[machine.Handle] = true
			}
			return nil
		}},
		{keys: []string{"n"}, show: "n", label: "none", act: func(*model) tea.Cmd { clear(v.picking); return nil }},
		{keys: []string{"enter"}, show: "enter", label: "apply", act: func(m *model) tea.Cmd {
			v.selected = nil
			for _, machine := range v.machines {
				if v.picking[machine.Handle] {
					v.selected = append(v.selected, machine)
				}
			}
			v.allMachines = len(v.selected) > 0 && len(v.selected) == len(v.machines)
			if !v.picking[v.account.machine.Handle] {
				v.account = usageAccount{}
			}
			v.picking = nil
			return m.loadUsageHistory()
		}},
	}
}
