package sessionui

import (
	"context"
	"fmt"
	"math"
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

type spendAccount struct {
	machine fleetclient.Machine
	api.UsageHistoryAccount
}

// spendView is the spend view's range, filters and reads, kept while
// the browser runs.
type spendView struct {
	days              int
	machine, provider string // "" is every machine, every provider
	account           spendAccount
	cursor            string // the row id the cursor rests on
	fleet, selected   []fleetclient.Machine
	asOf              time.Time // the read's clock in the viewer's zone
	generation        uint64
	cancel            context.CancelFunc
	sources           map[string]source // by machine handle, one per machine read
	price             priceFold
}

type priceTarget struct {
	model  string
	priced bool
}

// spendLines paints the range and filters, then the total and sections, a
// blank line apart. A row carries its id and continues its section. The
// cursor rests on its row, or on the first row if that id is absent.
func spendLines(v spendView, width int) []usageBlock {
	zone, wide := v.asOf.Location(), width >= 68
	machines := v.counting()
	page, marks := counted(v.sources, machines)
	year, month, day := v.asOf.Date()
	from, until := time.Date(year, month, day+1-v.days, 0, 0, 0, 0, zone), time.Date(year, month, day+1, 0, 0, 0, 0, zone)
	if v.days == 1 {
		until = v.asOf.Truncate(time.Minute)
		from = until.Add(-24 * time.Hour)
	}
	// A gateway that predates `at` answers for its own clock: say the numbers'.
	if !page.From.IsZero() {
		from, until = page.From, page.Until
	}
	period, clock, last := "24h", true, until
	if v.days > 1 {
		period, clock, last = strconv.Itoa(v.days)+"d", false, until.Add(-time.Nanosecond)
	}
	parts := [][]span{{{text: period}, {text: " " + usageDate(from, v.asOf, clock), role: quietRole}, {text: "–", role: quietRole}, {text: usageDate(last, v.asOf, clock), role: quietRole}}}
	switch {
	case v.account.ID != "":
		parts = append(parts, usageWords("only "+v.account.Label+" on "+v.account.machine.Label, inkRole))
	case v.machine != "":
		parts = append(parts, usageWords("only "+v.selected[0].Label, inkRole))
	}
	if v.provider != "" && v.account.ID == "" {
		parts = append(parts, usageWords("only "+strings.ToLower(v.provider), inkRole))
	}
	blocks := []usageBlock{{lines: usagePacked(parts, width)}}

	t, reading := page.Totals, false
	for _, mark := range marks {
		reading = reading || mark == "reading…"
	}
	cost := func(t api.UsageHistoryTotals) float64 {
		if t.CostUSD == nil {
			return 0
		}
		return *t.CostUSD
	}
	var overrides []map[string]api.UsagePrice
	var retained, incomplete [][]span
	var coverage spendCoverage
	var top float64
	for _, machine := range machines {
		if _, marked := marks[machine.Handle]; marked {
			continue
		}
		p := v.sources[machine.Handle].(sourceReady).page
		overrides, top = append(overrides, p.PriceOverrides), max(top, cost(p.Totals))
		start := p.From
		if p.RetainedFrom != nil {
			start = *p.RetainedFrom
			// A date with its clock wraps as one word.
			retained = append(retained, append(usageWords(machine.Label+" keeps history from", faintRole), span{text: usageDate(start, v.asOf, v.days == 1), role: faintRole}))
		}
		if coverage.first.IsZero() || start.Before(coverage.first) {
			coverage.first = start
		}
		if coverage.full.Before(start) {
			coverage.full = start
		}
		var missing []string
		for _, a := range p.Accounts {
			if slices.Contains(p.Incomplete, a.ID) {
				missing = append(missing, a.Label)
			}
		}
		if len(missing) > 0 {
			incomplete = append(incomplete, usageWords(machine.Label+" could not read all history for "+strings.Join(missing, ", "), faintRole))
		}
	}

	value := func(t api.UsageHistoryTotals, cents bool) span {
		switch {
		case t.Records == 0:
			return span{text: "—", role: quietRole}
		case t.CostUSD == nil:
			return span{text: "no price", role: quietRole}
		}
		text := spendDollars(*t.CostUSD, cents)
		if t.Reported < t.Records-t.Unpriced {
			text = "≈" + text
		}
		return span{text: text}
	}
	count := func(n int64) string {
		if n < 1000 {
			return strconv.FormatInt(n, 10)
		}
		return usageSignificant(float64(n))
	}
	tokens := func(t api.UsageHistoryTotals) string {
		if t.Records == 0 {
			return "—"
		}
		return count(t.Tokens)
	}
	halves := func(t api.UsageHistoryTotals, top float64) int {
		dollars := cost(t)
		if dollars <= 0 {
			return 0
		}
		return max(1, int(math.Round(dollars/top*48)))
	}
	head := func(name string, costs bool) usageBlock {
		l := line{{text: name, bold: true}}
		if wide {
			l = append(l, span{text: fmt.Sprintf("%*s", 57-len(name), "tokens"), role: quietRole})
		}
		if wide && costs {
			l = append(l, span{text: fmt.Sprintf("%11s", "cost"), role: quietRole})
		}
		return usageBlock{lines: []line{l}}
	}
	row := func(id, provider, label string, halves int, tokens string, value span, note string) usageBlock {
		if provider != "" {
			provider += " · "
		}
		lead := span{text: provider, role: quietRole}
		var l line
		if wide {
			counts := span{text: fmt.Sprintf("%9s", tokens)}
			if tokens == "—" {
				counts.role = quietRole
			}
			bar := strings.Repeat("━", halves/2) + strings.Repeat("╸", halves%2)
			l = line{lead, {text: cell(label, 22-ansi.StringWidth(lead.text)) + "  " + cell(bar, 24)}, counts}
			if value.text != "" {
				value.text = fmt.Sprintf("%11s", value.text)
				l = append(l, value)
			}
		} else {
			if value.text == "" {
				value.text = tokens
			}
			l = line{lead, {text: cell(label, width-1-ansi.StringWidth(value.text)-ansi.StringWidth(lead.text)) + " "}, value}
		}
		return usageBlock{lines: spendRowNote(l, width, wide, "  ", "  ", span{text: note, role: quietRole}), row: id}
	}

	switch {
	case t.Records == 0 && reading:
		blocks = append(blocks, usageBlock{lines: []line{{{text: "reading…", role: quietRole}}}})
	case t.Records == 0 && len(marks) == len(machines):
		blocks = append(blocks, usageBlock{lines: []line{{{text: "no answer", role: emberRole}}}})
	case t.Records == 0:
		text := "no usage in this range"
		if coverage.full.After(page.From) {
			text = "no usage in the history that is kept"
		}
		blocks = append(blocks, usageBlock{lines: usagePacked([][]span{usageWords(text, inkRole)}, width)})
	default:
		total := value(t, true)
		total.bold = t.CostUSD != nil
		sessions := groupedDigits(t.Sessions) + " sessions"
		if t.Sessions == 1 {
			sessions = "1 session"
		}
		counts := [][]span{usageWords(count(t.Tokens)+" tokens", quietRole), usageWords(sessions, quietRole)}
		suffix := ""
		if reading {
			counts, suffix = append(counts, usageWords("reading…", quietRole)), " · reading…"
		}
		lines := append([]line{{total}}, usagePacked(counts, width)...)
		if l := (line{total, {text: "   " + groupedDigits(int(t.Tokens)) + " tokens · " + sessions + suffix, role: quietRole}}); wide && l.width() <= width {
			lines = []line{l}
		}
		blocks = append(blocks, usageBlock{lines: lines})
	}

	// Without records a marked machine still takes its row, so the empty line
	// does not speak for a machine that was not counted.
	if len(machines) > 1 && (t.Records > 0 || len(marks) > 0) {
		blocks = append(blocks, head("by machine", true))
		for _, machine := range machines {
			id := "machine " + machine.Handle
			if mark, ok := marks[machine.Handle]; ok {
				role := emberRole
				if mark == "reading…" {
					role = quietRole
				}
				blocks = append(blocks, row(id, "", machine.Label, 0, "", span{text: mark, role: role}, ""))
				continue
			}
			p := v.sources[machine.Handle].(sourceReady).page.Totals
			blocks = append(blocks, row(id, "", machine.Label, halves(p, top), tokens(p), value(p, false), ""))
		}
	}

	if t.Records > 0 {
		blocks, top = append(blocks, head("by model", true)), 0
		for _, model := range page.Models {
			top = max(top, cost(model.Totals))
		}
		for _, model := range page.Models {
			provider, priced, note := "", 0, ""
			if slices.ContainsFunc(page.Models, func(other api.UsageHistoryRow) bool {
				return other.Label == model.Label && other.Provider != model.Provider
			}) {
				provider = strings.ToLower(displaytext.SingleLine(model.Provider))
			}
			// A host prices a model under its trimmed name.
			name := strings.TrimSpace(model.Label)
			for _, prices := range overrides {
				if _, ok := prices[name]; ok {
					priced++
				}
			}
			switch {
			case priced == len(overrides):
				note = "your price"
			case priced > 0:
				note = fmt.Sprintf("your price on %d of %d", priced, len(overrides))
			}
			block := row("model "+model.Provider+" "+model.Label, provider, model.Label, halves(model.Totals, top), tokens(model.Totals), value(model.Totals, false), note)
			block.price = &priceTarget{model: name, priced: priced > 0}
			blocks = append(blocks, block)
		}

		blocks = append(blocks, head("by kind", false))
		for _, kind := range []struct {
			label  string
			tokens int64
		}{{"input", t.Input}, {"output", t.Output}, {"  of it reasoning", t.Reasoning}, {"cache read", t.CacheRead}, {"cache write", t.CacheWrite}} {
			blocks = append(blocks, row("kind "+kind.label, "", kind.label, 0, count(kind.tokens), span{}, ""))
		}
	}

	var notes [][]span
	if t.Reported < t.Records-t.Unpriced {
		notes = append(notes, append([]span{{text: "≈"}}, usageWords("partly estimated from token counts", faintRole)...))
	}
	if t.Unpriced > 0 {
		notes = append(notes, usageWords("cost leaves out "+groupedDigits(t.Unpriced)+" of "+groupedDigits(t.Records)+" records with no price", faintRole))
	}
	if t.PremiumUSD > 0 {
		notes = append(notes, usageWords("includes "+spendDollars(t.PremiumUSD, true)+" speed premium", faintRole))
	}
	// Without records the empty line already says that retention cut the range.
	if t.Records > 0 {
		notes = append(notes, retained...)
	}
	notes = append(notes, incomplete...)
	for _, machine := range machines {
		if marks[machine.Handle] == "not counted" {
			notes = append(notes, usageWords(machine.Label+" answered for a different range", faintRole))
		}
	}
	if len(notes) > 0 {
		var lines []line
		for _, note := range notes {
			lines = append(lines, usagePacked([][]span{note}, width)...)
		}
		blocks = append(blocks, usageBlock{lines: lines})
	}

	if t.Records > 0 {
		name := "by day"
		if v.days == 1 {
			name = "by hour"
		}
		blocks, top = append(blocks, head(name, true)), 0
		for _, period := range page.Periods {
			top = max(top, cost(period.Totals))
		}
		label := func(period string, weekday bool) string {
			if v.days == 1 {
				start, _ := time.Parse("2006-01-02 15:04 -07:00", period)
				return start.Format("15:04")
			}
			layout := "Jan 02"
			if weekday {
				layout = "Mon Jan 02"
			}
			day, _ := time.Parse(time.DateOnly, period)
			return strings.ToLower(day.Format(layout))
		}
		for i := 0; i < len(page.Periods); i++ {
			period, mark := page.Periods[i], coverage.bucket(&page, i, zone)
			text := label(period.Label, true)
			if period.Totals.Records == 0 {
				first := i
				for i+1 < len(page.Periods) && page.Periods[i+1].Totals.Records == 0 && coverage.bucket(&page, i+1, zone) == mark {
					i++
				}
				if i > first {
					text = label(page.Periods[i].Label, false) + " – " + label(period.Label, false)
				}
			}
			blocks = append(blocks, row("period "+period.Label, "", text, halves(period.Totals, top), tokens(period.Totals), value(period.Totals, false), mark))
		}
	}

	at := slices.IndexFunc(blocks, func(b usageBlock) bool { return b.row != "" && b.row == v.cursor })
	if at < 0 {
		at = slices.IndexFunc(blocks, func(b usageBlock) bool { return b.row != "" })
	}
	// The price fold opens under the cursor's model row and takes its raise.
	if at >= 0 {
		fold, focus := priceLines(v.price, width, wide)
		if focus > 0 {
			blocks[at].focus = len(blocks[at].lines) + focus
		}
		blocks[at].cursor, blocks[at].lines = true, append(blocks[at].lines, fold...)
	}
	return blocks
}

// spendRowNote draws the row, then the note after gap when wide and it fits, else packed under indent.
func spendRowNote(row line, width int, wide bool, gap, indent string, note span) []line {
	if note.text == "" {
		return []line{row}
	}
	if wide && row.width()+ansi.StringWidth(gap+note.text) <= width {
		note.text = gap + note.text
		return []line{append(row, note)}
	}
	return appendUsagePacked([]line{row}, [][]span{usageWords(note.text, note.role)}, width, indent)
}

// spendCoverage is what the counted machines kept of the range: the earliest
// and the latest instant from which one of them keeps its whole history.
type spendCoverage struct{ first, full time.Time }

// bucket marks a day, or an hour of the rolling 24h, that retention cut: `not
// kept` before every machine's history, `partial` before some machine's.
func (c spendCoverage) bucket(p *api.UsageHistory, i int, zone *time.Location) string {
	if !c.full.After(p.From) {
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
	switch {
	case unretained:
		return "not kept"
	case partial:
		return "partial"
	}
	return ""
}

// spendDollars is a cost with separators: to the cent under $100 or with
// cents, else whole dollars.
func spendDollars(amount float64, cents bool) string {
	if amount > 0 && amount < 0.01 {
		return "<$0.01"
	}
	decimals := 2
	// From $99.995 the cents would round up to $100.00.
	if !cents && amount >= 99.995 {
		decimals = 0
	}
	// Intl rounds decimal ties up. Nudge an exact decimal tie above the binary rounding boundary.
	if _, fraction, _ := strings.Cut(strconv.FormatFloat(amount, 'f', -1, 64), "."); len(fraction) == decimals+1 && fraction[decimals] == '5' {
		amount = math.Nextafter(amount, math.Inf(1))
	}
	whole, fraction, _ := strings.Cut(strconv.FormatFloat(amount, 'f', decimals, 64), ".")
	if fraction != "" {
		fraction = "." + fraction
	}
	dollars, _ := strconv.Atoi(whole)
	return "$" + groupedDigits(dollars) + fraction
}

func (m *model) spendRows() (rows []usageBlock, at int) {
	_, width := m.usageSize()
	at = -1
	for _, b := range spendLines(*m.spend, width) {
		if b.cursor {
			at = len(rows)
		}
		if b.row != "" {
			rows = append(rows, b)
		}
	}
	return rows, at
}

// spendKeyTable returns the spend actions in ? list order and whether the
// cursor can move. The footer uses rank to order the same hints.
func (m *model) spendKeyTable() (keys []key, canMove bool) {
	v := m.spend
	rows, at := m.spendRows()
	if at >= 0 && rows[at].price != nil {
		// A reply that takes the cursor's model row away closes its price fold.
		row, target := rows[at].row, *rows[at].price
		keys = append(keys, key{keys: []string{"enter"}, show: "enter", label: "set price…", rank: 1, act: func(m *model) tea.Cmd {
			v.cursor = row
			v.editPrice(target.model)
			m.fold.usage.scrolled = [2]int{}
			return nil
		}})
		if target.priced {
			keys = append(keys, key{keys: []string{"x"}, show: "x", label: "clear price", rank: 2, act: func(m *model) tea.Cmd {
				v.cursor, m.fold.usage.scrolled = row, [2]int{}
				return m.savePrice(priceDraft{model: target.model, clear: true, targets: slices.Clone(v.selected)})
			}})
		}
	}
	for i, days := range []int{1, 7, 30, 90} {
		k := key{keys: []string{strconv.Itoa(i + 1)}, act: func(m *model) tea.Cmd { v.days = days; return m.loadSpend() }}
		if i == 0 {
			k.show, k.label, k.rank = "1–4", "24h/7d/30d/90d", 3
		}
		keys = append(keys, k)
	}
	if len(v.fleet) > 1 {
		keys = append(keys, key{keys: []string{"m"}, show: "m", label: "machine", rank: 4, act: func(m *model) tea.Cmd {
			at := slices.IndexFunc(v.fleet, func(machine fleetclient.Machine) bool { return machine.Handle == v.machine })
			v.machine = ""
			if at+1 < len(v.fleet) {
				v.machine = v.fleet[at+1].Handle
			}
			return m.loadSpend()
		}})
	}
	keys = append(keys, key{keys: []string{"p"}, show: "p", label: "provider", rank: 5, act: func(m *model) tea.Cmd {
		providers := []string{"", "Codex", "Claude"}
		v.provider = providers[(slices.Index(providers, v.provider)+1)%len(providers)]
		v.account = spendAccount{}
		return m.loadSpend()
	}})
	accounts := []spendAccount{{}}
	for _, machine := range v.selected {
		if ready, ok := v.sources[machine.Handle].(sourceReady); ok {
			for _, a := range ready.page.Accounts {
				if v.provider == "" || v.provider == a.Provider {
					accounts = append(accounts, spendAccount{machine, a})
				}
			}
		}
	}
	if len(accounts) > 1 {
		keys = append(keys, key{keys: []string{"a"}, show: "a", label: "account", rank: 6, act: func(m *model) tea.Cmd {
			v.account = accounts[(slices.Index(accounts, v.account)+1)%len(accounts)]
			return m.loadSpend()
		}})
	}
	return keys, len(rows) > 1
}
