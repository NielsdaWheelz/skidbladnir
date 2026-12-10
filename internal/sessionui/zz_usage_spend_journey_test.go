package sessionui

// Spend and price journeys for the usage page (docs/issues/usage-page.md).
// Temporary: delete them with the harness once the page is built.

import (
	"fmt"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
)

var journeyMachines = []string{"macbook", "dev-server", "desktop"}

// journeyOpusPrice is the body the baseline sends each machine for
// claude-opus-5-5 typed as input 3 and output 15, its cache fields untouched.
const journeyOpusPrice = `{"model":"claude-opus-5-5","price":{"inputCostPerMillionTokens":3,"outputCostPerMillionTokens":15}}`

// journeyOpenSpend presses shift-u, then the key that steps to spend. The view
// names differ between the baseline and the page, so the key is looked up by
// the title shift-u paints.
func journeyOpenSpend(h *usageHarness) {
	h.press("U")
	rows, _ := journeyPage(h)
	for title, key := range map[string]string{"usage   now   history": "h", "usage   ‹quota›   spend": "right"} {
		if len(rows) > 0 && strings.HasPrefix(rows[0], title) {
			h.press(key)
			return
		}
	}
	h.t.Fatalf("shift-u painted no usage title: %q", rows)
}

// journeyPage is the page from its title down to the browser's shelf row, which
// may carry the list's lip or not: each frame row from the title's column to
// the list's right edge, trailing spaces trimmed. top is the title's frame row.
func journeyPage(h *usageHarness) (rows []string, top int) {
	frame := h.frame()
	top, column := -1, 0
	for y, row := range frame {
		if i := strings.Index(row, "usage   "); i >= 0 {
			top, column = y, utf8.RuneCountInString(row[:i])
			break
		}
	}
	if top < 0 {
		return nil, -1
	}
	for _, row := range frame[top:max(top, min(len(frame), h.m.footer().status))] {
		if strings.HasPrefix(strings.TrimLeft(row, "▌ "), "settled") {
			break
		}
		cells := []rune(row)
		end := len(cells)
		if h.beside {
			end = min(end, compositor.RailColumns)
		}
		rows = append(rows, strings.TrimRight(string(cells[min(column, end):end]), " "))
	}
	for len(rows) > 0 && rows[len(rows)-1] == "" {
		rows = rows[:len(rows)-1]
	}
	return rows, top
}

func journeyLine(rows []string, i int) string {
	if i < 0 || i >= len(rows) {
		return ""
	}
	return rows[i]
}

// journeyLabel is a ledger row's label cell.
func journeyLabel(row string) string {
	cells := []rune(row)
	return strings.TrimRight(string(cells[:min(22, len(cells))]), " ")
}

// journeyCursor is the label of the page row that carries the cursor's lip.
func journeyCursor(h *usageHarness) string {
	rows, top := journeyPage(h)
	frame := h.frame()
	for i, row := range rows {
		if strings.HasPrefix(frame[top+i], "▌") {
			return journeyLabel(row)
		}
	}
	return ""
}

// journeyCursorTo presses ↓ until the cursor rests on the row labelled label.
func journeyCursorTo(h *usageHarness, label string) bool {
	for range 40 {
		if journeyCursor(h) == label {
			return true
		}
		h.press("down")
	}
	return false
}

// journeyModels is the label of every row in the by model section.
func journeyModels(rows []string) []string {
	var labels []string
	if at := slices.IndexFunc(rows, func(row string) bool { return strings.HasPrefix(row, "by model") }); at >= 0 {
		for _, row := range rows[at+1:] {
			if row == "" {
				break
			}
			labels = append(labels, journeyLabel(row))
		}
	}
	return labels
}

// journeyRow is a wide ledger row: label 22, bar 2 + 24, tokens 2 + 7, cost 2 + 9,
// note 2 + text.
func journeyRow(label, bar, tokens, cost, note string) string {
	row := fmt.Sprintf("%-22s  %-24s%9s%11s", label, bar, tokens, cost)
	if note != "" {
		row += "  " + note
	}
	return strings.TrimRight(row, " ")
}

func journeyHead(name string) string { return fmt.Sprintf("%-48s%9s%11s", name, "tokens", "cost") }

// journeyBar is cost over the section's largest cost on 24 cells, rounded to the
// nearest half cell and at least a half (the sheet's note 20).
func journeyBar(cost, largest float64) string {
	halves := max(1, int(math.Round(cost/largest*48)))
	return strings.Repeat("━", halves/2) + strings.Repeat("╸", halves%2)
}

// journeyNarrow is a ledger row in a 23-cell body: the value ends at the right
// edge and the label takes the cells it leaves, cut with … (the sheet's note 4).
func journeyNarrow(label, value string) string {
	room := 22 - utf8.RuneCountInString(value)
	if cells := []rune(label); len(cells) > room {
		label = string(cells[:room-1]) + "…"
	}
	return fmt.Sprintf("%-*s%s", 23-utf8.RuneCountInString(value), label, value)
}

// journeyLedger checks the page against the rows down to the notes, each note
// once however it is broken and nothing else between them, and the rows from
// the day section's head to the end.
func journeyLedger(t *testing.T, rows, before, notes, after []string) {
	t.Helper()
	page := strings.Join(rows, "\n")
	for i, want := range before {
		if got := journeyLine(rows, i); got != want {
			t.Fatalf("the ledger differs from the plan at row %d:\n got %q\nwant %q\npage:\n%s", i, got, want, page)
		}
	}
	day := slices.Index(rows, after[0])
	if day <= len(before) {
		t.Fatalf("no notes and %q after the by kind section:\n%s", after[0], page)
	}
	text := strings.Join(rows[len(before):day], " ")
	for _, note := range notes {
		if n := strings.Count(text, note); n != 1 {
			t.Errorf("note %q appears %d times between by kind and by day, want once:\n%s", note, n, page)
		}
		text = strings.ReplaceAll(text, note, "")
	}
	if rest := strings.TrimSpace(text); rest != "" {
		t.Errorf("the notes say more than is true: %q\n%s", rest, page)
	}
	if rows[day-1] != "" {
		t.Errorf("no blank line between the notes and %q:\n%s", after[0], page)
	}
	if !slices.Equal(rows[day:], after) {
		t.Errorf("the ledger's %q section differs from the plan:\n got %q\nwant %q", after[0], rows[day:], after)
	}
}

// journeyStyle is the style of the span on frame row y that holds text, as
// styled writes it; "" in plain ink.
func journeyStyle(h *usageHarness, y int, text string) string {
	for _, span := range strings.Split(h.styled()[y], "⟦")[1:] {
		style, body, _ := strings.Cut(span, "|")
		if body, _, _ = strings.Cut(body, "⟧"); strings.Contains(body, text) {
			return style
		}
	}
	return ""
}

func journeyEmber(style string) bool { return slices.Contains(strings.Split(style, ","), "ember") }

// journeyReads is the machines whose usage history was read after request n, sorted.
func journeyReads(h *usageHarness, n int) []string {
	var machines []string
	for _, r := range h.requests()[n:] {
		if r.Method == http.MethodGet && strings.HasPrefix(r.Path, api.UsageHistoryPath+"?") {
			machines = append(machines, r.Machine)
		}
	}
	slices.Sort(machines)
	return machines
}

// journeyWrites is the price writes after request n, by machine.
func journeyWrites(h *usageHarness, n int) map[string][]string {
	writes := map[string][]string{}
	for _, r := range h.requests()[n:] {
		if r.Method == http.MethodPut && r.Path == api.UsagePricePath {
			writes[r.Machine] = append(writes[r.Machine], string(r.Body))
		}
	}
	return writes
}

// journeyLedgerWorld is the default fleet spending on every cell the ledger
// draws: estimated and exact costs, a model with more tokens and less cost than
// another, two unpriced models, one under a cent, two that share a label, one
// too long for its cell, a speed premium, a machine that keeps history from nov
// 19, an account read in part, a price on every machine and a price on one.
func journeyLedgerWorld() usageWorld {
	w := usageDefaultWorld()
	w.History = map[string][]api.UsageHistory{
		"macbook": usageHistoryPages(w.History["macbook"][0].Accounts,
			usageSpend{0, "Claude", "claude-fable-5-2", 2_600_000_000, 600, true},
			usageSpend{1, "Codex", "gpt-5.5-codex", 1_200_000_000, 1200, false},
			usageSpend{4, "Claude", "claude-haiku-5-5", 56_300_000, 18.66, true},
			usageSpend{12, "Codex", "gpt-5.3-codex-spark", 92_400_000, -1, false},
			usageSpend{13, "Codex", "auto", 412_000_000, 96.40, false}),
		"dev-server": usageHistoryPages(w.History["dev-server"][0].Accounts,
			usageSpend{0, "Codex", "gpt-5.5-codex", 400_000_000, 400, false},
			usageSpend{3, "Claude", "claude-opus-5-5", 2_000_000_000, 2000, true},
			usageSpend{13, "Claude", "auto", 88_000_000, 31.20, true}),
		"desktop": usageHistoryPages(w.History["desktop"][0].Accounts,
			usageSpend{2, "Codex", "gpt-5.5-codex", 800_000_000, 800, false},
			usageSpend{9, "Claude", "a-model-name-past-the-limit", 3_100_000, 4.12, true},
			usageSpend{9, "Claude", "claude-sonnet-5-5", 150_000, 0.004, true},
			usageSpend{16, "Codex", "gpt-5.3-codex-spark", 7_600_000, -1, false},
			usageSpend{17, "Codex", "codex-review", 20_000_000, -1, false}),
	}
	w.History["macbook"][2].Totals.PremiumUSD = 74.40
	w.History["macbook"][2].Incomplete = []string{"codex-personal"}
	w.History["dev-server"][2].RetainedFrom = new(time.Date(2026, 11, 19, 0, 0, 0, 0, time.UTC))
	price := api.UsagePrice{Input: new(1.25), Output: new(10.0)}
	w.Prices = map[string]map[string]api.UsagePrice{
		"macbook":    {"gpt-5.5-codex": price, "claude-fable-5-2": price},
		"dev-server": {"gpt-5.5-codex": price},
		"desktop":    {"gpt-5.5-codex": price},
	}
	return w
}

var journeyLedgerNotes = []string{
	"≈ partly estimated from token counts",
	"cost leaves out 1,200 of 76,795 records with no price",
	"includes $74.40 speed premium",
	"dev-server keeps history from nov 19",
	"macbook could not read all history for personal",
}

// "spend paints the first frame before any machine answers, each machine
// `reading…`" (gate 1); "` · reading…` while a machine is unread" (spend view).
// red on baseline: → moves the quota cursor to the next account and spend is
// never painted.
func TestJourneySpendFirstFrame(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		for _, machine := range journeyMachines {
			h.hold(machine, "history")
		}
		h.press("U")
		n := len(h.requests())
		h.press("right")
		rows, _ := journeyPage(h)
		if !strings.HasPrefix(journeyLine(rows, 0), "usage   quota   ‹spend›") {
			t.Fatalf("→ from quota did not paint spend before any machine answered:\n%s", strings.Join(rows, "\n"))
		}
		want := []string{"30d  nov 10 – dec 9", "", "reading…", "", journeyHead("by machine"),
			journeyRow("macbook", "", "", "reading…", ""), journeyRow("dev-server", "", "", "reading…", ""), journeyRow("desktop", "", "", "reading…", "")}
		if !slices.Equal(rows[1:], want) {
			t.Errorf("spend's first frame is not each machine reading:\n got %q\nwant %q", rows[1:], want)
		}
		if reads := journeyReads(h, n); !slices.Equal(reads, []string{"desktop", "dev-server", "macbook"}) {
			t.Errorf("spend's first frame was painted with reads %q outstanding, want every machine's", reads)
		}

		h.release("macbook", "history")
		rows, _ = journeyPage(h)
		if got, want := journeyLine(rows, 3), "≈$4,416.00   4,353,400,000 tokens · 85 sessions · reading…"; got != want {
			t.Errorf("total with two machines unread = %q, want %q", got, want)
		}
		want = []string{journeyRow("macbook", journeyBar(4416, 4416), "4.35B", "≈$4,416", ""), journeyRow("dev-server", "", "", "reading…", ""), journeyRow("desktop", "", "", "reading…", "")}
		if got := rows[min(6, len(rows)):min(9, len(rows))]; !slices.Equal(got, want) {
			t.Errorf("by machine after macbook answered:\n got %q\nwant %q", got, want)
		}

		h.release("dev-server", "history")
		rows, _ = journeyPage(h)
		if got, want := journeyLine(rows, 3), "≈$9,515.00   8,834,400,000 tokens · 173 sessions · reading…"; got != want {
			t.Errorf("total with one machine unread = %q, want %q", got, want)
		}
		h.release("desktop", "history")
		rows, _ = journeyPage(h)
		want = []string{fmt.Sprintf("%-67s%s", "usage   quota   ‹spend›", "as of 15:10"), "30d  nov 10 – dec 9", "",
			"≈$12,386.00   11,915,400,000 tokens · 234 sessions", "", journeyHead("by machine"),
			journeyRow("macbook", journeyBar(4416, 5099), "4.35B", "≈$4,416", ""),
			journeyRow("dev-server", journeyBar(5099, 5099), "4.48B", "≈$5,099", ""),
			journeyRow("desktop", journeyBar(2871, 5099), "3.08B", "≈$2,871", "")}
		if got := rows[:min(len(want), len(rows))]; !slices.Equal(got, want) {
			t.Errorf("spend once every machine answered:\n got %q\nwant %q", got, want)
		}
	})
}

// "sections, in order: by machine · by model · by kind · notes · by day"; the
// ledger's cell table; "bar: cost ÷ the section's largest cost" (spend view).
// red on baseline: history prints sentences of raw integers under "usage   now
// history", with no range line, columns or bars.
func TestJourneySpendLedger(t *testing.T) {
	usageJourney(t, journeyLedgerWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 80)
		journeyOpenSpend(h)
		rows, _ := journeyPage(h)
		journeyLedger(t, rows, []string{
			fmt.Sprintf("%-67s%s", "usage   quota   ‹spend›", "as of 15:10"),
			"30d  nov 10 – dec 9",
			"",
			"≈$5,150.38   7,679,550,000 tokens · 155 sessions",
			"",
			journeyHead("by machine"),
			journeyRow("macbook", journeyBar(1915.06, 2431.20), "4.36B", "≈$1,915", ""),
			journeyRow("dev-server", journeyBar(2431.20, 2431.20), "2.49B", "≈$2,431", ""),
			journeyRow("desktop", journeyBar(804.124, 2431.20), "831M", "≈$804", ""),
			"",
			journeyHead("by model"),
			journeyRow("gpt-5.5-codex", journeyBar(2400, 2400), "2.40B", "≈$2,400", "your price"),
			journeyRow("claude-opus-5-5", journeyBar(2000, 2400), "2.00B", "$2,000", ""),
			journeyRow("claude-fable-5-2", journeyBar(600, 2400), "2.60B", "$600", "your price on 1 of 3"),
			journeyRow("codex · auto", journeyBar(96.40, 2400), "412M", "≈$96.40", ""),
			journeyRow("claude · auto", journeyBar(31.20, 2400), "88.0M", "$31.20", ""),
			journeyRow("claude-haiku-5-5", journeyBar(18.66, 2400), "56.3M", "$18.66", ""),
			journeyRow("a-model-name-past-the…", journeyBar(4.12, 2400), "3.10M", "$4.12", ""),
			journeyRow("claude-sonnet-5-5", journeyBar(0.004, 2400), "150K", "<$0.01", ""),
			journeyRow("gpt-5.3-codex-spark", "", "100M", "no price", ""),
			journeyRow("codex-review", "", "20.0M", "no price", ""),
			"",
			"by kind                                            tokens",
			journeyRow("input", "", "768M", "", ""),
			journeyRow("output", "", "384M", "", ""),
			journeyRow("  of it reasoning", "", "128M", "", ""),
			journeyRow("cache read", "", "6.14B", "", ""),
			journeyRow("cache write", "", "384M", "", ""),
			"",
		}, journeyLedgerNotes, []string{
			journeyHead("by day"),
			journeyRow("wed dec 09", journeyBar(1000, 2000), "3.00B", "≈$1,000", ""),
			journeyRow("tue dec 08", journeyBar(1200, 2000), "1.20B", "≈$1,200", ""),
			journeyRow("mon dec 07", journeyBar(800, 2000), "800M", "≈$800", ""),
			journeyRow("sun dec 06", journeyBar(2000, 2000), "2.00B", "$2,000", ""),
			journeyRow("sat dec 05", journeyBar(18.66, 2000), "56.3M", "$18.66", ""),
			journeyRow("dec 01 – dec 04", "", "—", "—", ""),
			journeyRow("mon nov 30", journeyBar(4.124, 2000), "3.25M", "$4.12", ""),
			journeyRow("nov 28 – nov 29", "", "—", "—", ""),
			journeyRow("fri nov 27", "", "92.4M", "no price", ""),
			journeyRow("thu nov 26", journeyBar(127.60, 2000), "500M", "≈$128", ""),
			journeyRow("nov 24 – nov 25", "", "—", "—", ""),
			journeyRow("mon nov 23", "", "7.60M", "no price", ""),
			journeyRow("sun nov 22", "", "20.0M", "no price", ""),
			journeyRow("nov 19 – nov 21", "", "—", "—", ""),
			journeyRow("nov 10 – nov 18", "", "—", "—", "partial"),
		})
	})
}

// "a machine that fails reads `no answer`, adds nothing and marks no day; the
// rest total" (gate 1); "`not counted` ember when its window differs" and the
// note "desktop answered for a different range" (spend view, sheet).
// red on baseline: a failed machine is left out silently and every day reads
// "partial coverage"; a mismatched one reads "partial history · usage window
// differs".
func TestJourneySpendMachineFails(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.fail("desktop", "history", http.StatusServiceUnavailable)
		h.resize(120, 70)
		journeyOpenSpend(h)
		rows, top := journeyPage(h)
		page := strings.Join(rows, "\n")
		machines := []string{journeyHead("by machine"),
			journeyRow("macbook", journeyBar(4416, 5099), "4.35B", "≈$4,416", ""),
			journeyRow("dev-server", journeyBar(5099, 5099), "4.48B", "≈$5,099", ""),
			journeyRow("desktop", "", "", "no answer", "")}
		if got := rows[min(5, len(rows)):min(9, len(rows))]; !slices.Equal(got, machines) {
			t.Errorf("a machine that failed does not read `no answer` beside the others:\n got %q\nwant %q", got, machines)
		} else if style := journeyStyle(h, top+8, "no answer"); !journeyEmber(style) {
			t.Errorf("`no answer` is drawn %q, want ember", style)
		}
		if got, want := journeyLine(rows, 3), "≈$9,515.00   8,834,400,000 tokens · 173 sessions"; got != want {
			t.Errorf("the machines that answered do not total alone: %q, want %q\n%s", got, want, page)
		}
		if !slices.Contains(rows, journeyHead("by day")) {
			t.Errorf("no by day section:\n%s", page)
		}
		for _, row := range rows {
			if strings.HasSuffix(row, "  partial") || strings.HasSuffix(row, "  not kept") || strings.Contains(row, "partial coverage") {
				t.Errorf("a machine that did not answer marks a day: %q", row)
			}
		}

		h.fail("desktop", "history", 0)
		h.change(func(w *usageWorld) { w.History["desktop"][2].From = w.History["desktop"][2].From.Add(24 * time.Hour) })
		h.press("ctrl+r")
		rows, top = journeyPage(h)
		page = strings.Join(rows, "\n")
		if got, want := journeyLine(rows, 3), "≈$9,515.00   8,834,400,000 tokens · 173 sessions"; got != want {
			t.Errorf("a machine with another window is added to the total: %q, want %q\n%s", got, want, page)
		}
		machines[3] = journeyRow("desktop", "", "", "not counted", "")
		if got := rows[min(5, len(rows)):min(9, len(rows))]; !slices.Equal(got, machines) {
			t.Errorf("a machine with another window does not read `not counted`:\n got %q\nwant %q", got, machines)
		} else if style := journeyStyle(h, top+8, "not counted"); !journeyEmber(style) {
			t.Errorf("`not counted` is drawn %q, want ember", style)
		}
		if n := strings.Count(page, "desktop answered for a different range"); n != 1 {
			t.Errorf("the note `desktop answered for a different range` appears %d times, want once:\n%s", n, page)
		}
	})
}

// "models are ordered by cost; an unpriced model reads `no price`; estimated
// costs carry `≈`; each note appears once" (gate 1); "models by cost, largest
// first; unpriced last by tokens"; "notes, each once, only when true" (spend view).
// red on baseline: models are ordered by tokens, prefixed with their provider,
// and read "cost unavailable" and "estimated" in words.
func TestJourneySpendModelsAndNotes(t *testing.T) {
	usageJourney(t, journeyLedgerWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 80)
		journeyOpenSpend(h)
		rows, _ := journeyPage(h)
		page := strings.Join(rows, "\n")
		labels := []string{"gpt-5.5-codex", "claude-opus-5-5", "claude-fable-5-2", "codex · auto", "claude · auto", "claude-haiku-5-5",
			"a-model-name-past-the…", "claude-sonnet-5-5", "gpt-5.3-codex-spark", "codex-review"}
		if got := journeyModels(rows); !slices.Equal(got, labels) {
			t.Fatalf("models are not ordered by cost with the unpriced last by tokens:\n got %q\nwant %q", got, labels)
		}
		at := slices.IndexFunc(rows, func(row string) bool { return strings.HasPrefix(row, "by model") })
		var costs []string
		for _, row := range rows[at+1 : at+1+len(labels)] {
			cells := []rune(row)
			costs = append(costs, strings.TrimSpace(string(cells[min(57, len(cells)):min(68, len(cells))])))
		}
		if want := []string{"≈$2,400", "$2,000", "$600", "≈$96.40", "$31.20", "$18.66", "$4.12", "<$0.01", "no price", "no price"}; !slices.Equal(costs, want) {
			t.Errorf("model costs do not carry `≈` exactly where estimated and `no price` where unpriced:\n got %q\nwant %q", costs, want)
		}
		for _, note := range journeyLedgerNotes {
			if n := strings.Count(page, note); n != 1 {
				t.Errorf("note %q appears %d times, want once:\n%s", note, n, page)
			}
		}

		// The plan does not order the accounts a partial-read note names.
		h.change(func(w *usageWorld) { w.History["macbook"][2].Incomplete = []string{"codex-personal", "claude-work"} })
		h.press("ctrl+r")
		page = strings.Join(journeyTotalled(t, h), "\n")
		if n := strings.Count(page, "macbook could not read all history for personal, claude-work") + strings.Count(page, "macbook could not read all history for claude-work, personal"); n != 1 {
			t.Errorf("the note naming the two accounts macbook read in part appears %d times, want once:\n%s", n, page)
		}

		h.change(func(w *usageWorld) {
			for _, machine := range journeyMachines {
				w.History[machine] = usageHistoryPages(w.History[machine][0].Accounts, usageSpend{0, "Claude", "claude-opus-5-5", 600_000_000, 600, true})
			}
		})
		h.press("ctrl+r")
		rows = journeyTotalled(t, h)
		page = strings.Join(rows, "\n")
		for _, untrue := range []string{"≈", "no price", "partly estimated", "records with no price", "speed premium", "keeps history from", "could not read all history", "answered for a different"} {
			if strings.Contains(page, untrue) {
				t.Errorf("%q is shown though no longer true:\n%s", untrue, page)
			}
		}
	})
}

// journeyTotalled is the page once it shows a total, failing when it does not.
func journeyTotalled(t *testing.T, h *usageHarness) []string {
	t.Helper()
	rows, _ := journeyPage(h)
	if strings.Contains(journeyLine(rows, 3), "reading…") || !strings.Contains(journeyLine(rows, 3), "sessions") {
		t.Fatalf("the reload did not total: %q\n%s", journeyLine(rows, 3), strings.Join(rows, "\n"))
	}
	return rows
}

// "`1–4`, `m`, `p`, `a` rename the range line in the same update; `m` off an
// account's machine clears the account" (gate 1); "a change clears the
// numbers, names the new filter and marks every machine `reading…` in the same
// update"; "then only the filters that narrow" (spend view); rule 7; sheet
// notes 13, 14. Each key is sent alone and the page read before any command
// it issued runs.
// red on baseline: there is no range line; the filters read "30d · all
// providers · all accounts" and m opens a machine checklist.
func TestJourneySpendFilters(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 70)
		journeyOpenSpend(h)
		all := []string{"desktop", "dev-server", "macbook"}
		step := func(key, want string, read []string, marked bool) {
			t.Helper()
			for _, machine := range read {
				h.hold(machine, "history")
			}
			n := len(h.requests())
			h.update(tea.KeyPressMsg{Code: rune(key[0]), Text: key})
			rows, _ := journeyPage(h)
			page := []string{want, "", "reading…"}
			if marked {
				page = append(page, "", journeyHead("by machine"))
				for _, machine := range journeyMachines {
					page = append(page, journeyRow(machine, "", "", "reading…", ""))
				}
			}
			if got := rows[min(1, len(rows)):]; !slices.Equal(got, page) {
				t.Fatalf("%s did not name its filters, clear the numbers and mark what it reads in its own update:\n got %q\nwant %q", key, got, page)
			}
			h.settle()
			if got := journeyReads(h, n); !slices.Equal(got, read) {
				t.Errorf("%s read %q, want every machine in the filter %q", key, got, read)
			}
			for _, machine := range read {
				h.release(machine, "history")
			}
		}
		step("2", "7d  dec 3 – dec 9", all, true)
		step("4", "90d  sep 11 – dec 9", all, true)
		step("1", "24h  dec 8 15:10 – dec 9 15:10", all, true)
		step("3", "30d  nov 10 – dec 9", all, true)
		step("p", "30d  nov 10 – dec 9 · only codex", all, true)
		step("p", "30d  nov 10 – dec 9 · only claude", all, true)
		step("p", "30d  nov 10 – dec 9", all, true)
		step("a", "30d  nov 10 – dec 9 · only personal on macbook", all, false)
		step("a", "30d  nov 10 – dec 9 · only claude-work on macbook", all, false)
		step("a", "30d  nov 10 – dec 9 · only work on dev-server", all, false)
		step("m", "30d  nov 10 – dec 9 · only macbook", []string{"macbook"}, false)
		step("p", "30d  nov 10 – dec 9 · only macbook · only codex", []string{"macbook"}, false)
		step("a", "30d  nov 10 – dec 9 · only personal on macbook", []string{"macbook"}, false)
		step("m", "30d  nov 10 – dec 9 · only dev-server · only codex", []string{"dev-server"}, false)
		step("m", "30d  nov 10 – dec 9 · only desktop · only codex", []string{"desktop"}, false)
		step("m", "30d  nov 10 – dec 9 · only codex", all, true)
	})
}

// "`partial` · `not kept` (`usageCoverage.bucket`). a run of empty days with
// equal coverage is one row"; "`by day` (`by hour` for 24h), newest first"
// (spend view); sheet, day and hour rows wide and at 23 cells, the retention
// note in 24h; its notes 16 and 21. No empty run of hours crosses midnight,
// whose form the plan leaves open.
// red on baseline: days need tab, read "2026-12-09  600000000 tokens · …" and
// "· partial coverage", and a run reads "· 23 empty buckets".
func TestJourneySpendDays(t *testing.T) {
	w := usageDefaultWorld()
	w.History = map[string][]api.UsageHistory{
		"macbook": usageHistoryPages(w.History["macbook"][0].Accounts,
			usageSpend{0, "Claude", "claude-fable-5-2", 600_000_000, 600, true},
			usageSpend{26, "Codex", "gpt-5.5-codex", 1_200_000_000, 1200, false},
			usageSpend{27, "Claude", "claude-opus-5-5", 300_000_000, 300, true}),
		"dev-server": usageHistoryPages(w.History["dev-server"][0].Accounts,
			usageSpend{2, "Codex", "gpt-5.5-codex", 2_400_000_000, 2400, false}),
		"desktop": usageHistoryPages(w.History["desktop"][0].Accounts,
			usageSpend{1, "Claude", "claude-opus-5-5", 800_000_000, 800, true}),
	}
	// Nothing is kept before nov 12 and dev-server keeps nothing before nov 14.
	for machine, day := range map[string]int{"macbook": 12, "dev-server": 14, "desktop": 12} {
		w.History[machine][2].RetainedFrom = new(time.Date(2026, 11, day, 0, 0, 0, 0, time.UTC))
	}
	// In 24h macbook also spends in the 00:10 bucket and desktop in the 23:10
	// bucket of dec 8, and dev-server keeps nothing before dec 8 21:00.
	for machine, bucket := range map[string]int{"macbook": 14, "desktop": 15} {
		page := &w.History[machine][0]
		spent := api.UsageHistoryTotals{Input: 20_000_000, Output: 10_000_000, Reasoning: 3_000_000, CacheRead: 160_000_000, CacheWrite: 10_000_000,
			Tokens: 200_000_000, Sessions: 4, Records: 2_000, Reported: 2_000, CostUSD: new(200.0)}
		addUsageTotals(&page.Totals, spent)
		addUsageTotals(&page.Periods[bucket].Totals, spent)
		page.Models = append(page.Models, api.UsageHistoryRow{Provider: "Claude", Label: "claude-opus-5-5", Totals: spent})
	}
	w.History["dev-server"][0].RetainedFrom = new(time.Date(2026, 12, 8, 21, 0, 0, 0, time.UTC))
	usageJourney(t, w, func(h *usageHarness) {
		t := h.t
		h.resize(120, 70)
		journeyOpenSpend(h)
		rows, _ := journeyPage(h)
		days := []string{journeyHead("by day"),
			journeyRow("wed dec 09", journeyBar(600, 2400), "600M", "$600", ""),
			journeyRow("tue dec 08", journeyBar(800, 2400), "800M", "$800", ""),
			journeyRow("mon dec 07", journeyBar(2400, 2400), "2.40B", "≈$2,400", ""),
			journeyRow("nov 14 – dec 06", "", "—", "—", ""),
			journeyRow("fri nov 13", journeyBar(1200, 2400), "1.20B", "≈$1,200", "partial"),
			journeyRow("thu nov 12", journeyBar(300, 2400), "300M", "$300", "partial"),
			journeyRow("nov 10 – nov 11", "", "—", "—", "not kept")}
		if at := slices.Index(rows, days[0]); at < 0 || !slices.Equal(rows[at:], days) {
			t.Errorf("by day does not end the page with marked days and folded runs:\n got %q\nwant %q", rows[max(0, at):], days)
		}

		h.resize(28, 70)
		rows, _ = journeyPage(h)
		days = []string{"by day",
			journeyNarrow("wed dec 09", "$600"),
			journeyNarrow("tue dec 08", "$800"),
			journeyNarrow("mon dec 07", "≈$2,400"),
			journeyNarrow("nov 14 – dec 06", "—"),
			journeyNarrow("fri nov 13", "≈$1,200"), "  partial",
			journeyNarrow("thu nov 12", "$300"), "  partial",
			journeyNarrow("nov 10 – nov 11", "—"), "  not kept"}
		if at := slices.Index(rows, days[0]); at < 0 || !slices.Equal(rows[at:], days) {
			t.Errorf("by day at 23 cells does not end the page with marked days and folded runs:\n got %q\nwant %q", rows[max(0, at):], days)
		}

		h.resize(120, 70)
		h.press("1")
		rows, _ = journeyPage(h)
		if got, want := journeyLine(rows, 1), "24h  dec 8 15:10 – dec 9 15:10"; got != want {
			t.Errorf("24h range line = %q, want %q", got, want)
		}
		if n := strings.Count(strings.Join(rows, "\n"), "dev-server keeps history from dec 8 21:00"); n != 1 {
			t.Errorf("the note `dev-server keeps history from dec 8 21:00` appears %d times, want once:\n%s", n, strings.Join(rows, "\n"))
		}
		hours := []string{journeyHead("by hour"),
			journeyRow("14:10", journeyBar(600, 600), "600M", "$600", ""),
			journeyRow("01:10 – 13:10", "", "—", "—", ""),
			journeyRow("00:10", journeyBar(200, 600), "200M", "$200", ""),
			journeyRow("23:10", journeyBar(200, 600), "200M", "$200", ""),
			journeyRow("21:10 – 22:10", "", "—", "—", ""),
			journeyRow("15:10 – 20:10", "", "—", "—", "partial")}
		if at := slices.Index(rows, hours[0]); at < 0 || !slices.Equal(rows[at:], hours) {
			t.Errorf("24h does not end the page with hours by their start:\n got %q\nwant %q", rows[max(0, at):], hours)
		}
	})
}

// "no records: `no usage in this range`, or `no usage in the history that is
// kept` when retention cuts the range. no sections." (spend view)
// red on baseline: there is no range line, and a cut range reads "no usage
// records in available history".
func TestJourneySpendEmpty(t *testing.T) {
	w := usageDefaultWorld()
	for _, machine := range journeyMachines {
		w.History[machine] = usageHistoryPages(w.History[machine][0].Accounts)
	}
	usageJourney(t, w, func(h *usageHarness) {
		t := h.t
		journeyOpenSpend(h)
		check := func(want string) {
			t.Helper()
			rows, _ := journeyPage(h)
			page := strings.Join(rows, "\n")
			if journeyLine(rows, 1) != "30d  nov 10 – dec 9" || !slices.Contains(rows, want) {
				t.Errorf("a range with no records does not read the range and %q:\n%s", want, page)
			}
			for _, row := range rows {
				if strings.HasPrefix(row, "by ") {
					t.Errorf("a range with no records draws the section %q:\n%s", row, page)
				}
			}
		}
		check("no usage in this range")

		h.change(func(w *usageWorld) {
			for _, machine := range journeyMachines {
				w.History[machine][2].RetainedFrom = new(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC))
			}
		})
		h.press("ctrl+r")
		check("no usage in the history that is kept")

		h.resize(28, 60)
		rows, _ := journeyPage(h)
		if at := slices.Index(rows, "no usage in the history"); at < 0 || journeyLine(rows, at+1) != "that is kept" {
			t.Errorf("at 23 cells a range cut by retention does not read `no usage in the history` / `that is kept`:\n%s", strings.Join(rows, "\n"))
		}
	})
}

// "with a 23-cell body no line is over 23 cells and no row wraps" (gate 1);
// the sheet's 23-cell column for spend; its notes 3 and 4.
// red on baseline: the dump wraps sentences of raw integers at the body's edge.
func TestJourneySpendNarrow(t *testing.T) {
	usageJourney(t, journeyLedgerWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(28, 90)
		journeyOpenSpend(h)
		rows, _ := journeyPage(h)
		for _, row := range rows {
			if utf8.RuneCountInString(row) > 23 {
				t.Errorf("a line is over 23 cells: %q", row)
			}
		}
		journeyLedger(t, rows, []string{
			"usage   quota   ‹spend›",
			"30d  nov 10 – dec 9",
			"",
			"≈$5,150.38",
			"7.68B tokens",
			"155 sessions",
			"",
			"by machine",
			journeyNarrow("macbook", "≈$1,915"),
			journeyNarrow("dev-server", "≈$2,431"),
			journeyNarrow("desktop", "≈$804"),
			"",
			"by model",
			journeyNarrow("gpt-5.5-codex", "≈$2,400"),
			"  your price",
			journeyNarrow("claude-opus-5-5", "$2,000"),
			journeyNarrow("claude-fable-5-2", "$600"),
			"  your price on 1 of 3",
			journeyNarrow("codex · auto", "≈$96.40"),
			journeyNarrow("claude · auto", "$31.20"),
			journeyNarrow("claude-haiku-5-5", "$18.66"),
			journeyNarrow("a-model-name-past-the-limit", "$4.12"),
			journeyNarrow("claude-sonnet-5-5", "<$0.01"),
			journeyNarrow("gpt-5.3-codex-spark", "no price"),
			journeyNarrow("codex-review", "no price"),
			"",
			"by kind",
			journeyNarrow("input", "768M"),
			journeyNarrow("output", "384M"),
			journeyNarrow("  of it reasoning", "128M"),
			journeyNarrow("cache read", "6.14B"),
			journeyNarrow("cache write", "384M"),
			"",
		}, journeyLedgerNotes, []string{
			"by day",
			journeyNarrow("wed dec 09", "≈$1,000"),
			journeyNarrow("tue dec 08", "≈$1,200"),
			journeyNarrow("mon dec 07", "≈$800"),
			journeyNarrow("sun dec 06", "$2,000"),
			journeyNarrow("sat dec 05", "$18.66"),
			journeyNarrow("dec 01 – dec 04", "—"),
			journeyNarrow("mon nov 30", "$4.12"),
			journeyNarrow("nov 28 – nov 29", "—"),
			journeyNarrow("fri nov 27", "no price"),
			journeyNarrow("thu nov 26", "≈$128"),
			journeyNarrow("nov 24 – nov 25", "—"),
			journeyNarrow("mon nov 23", "no price"),
			journeyNarrow("sun nov 22", "no price"),
			journeyNarrow("nov 19 – nov 21", "—"),
			journeyNarrow("nov 10 – nov 18", "—"),
			"  partial",
		})
	})
}

// "cursor: every machine, model, kind and day row" (spend view); "the cursor is
// an identity (account key, row id), never an index. it survives a reload; if
// its row does not return it takes the first row" (rule 8).
// red on baseline: history has no row cursor; ↓ scrolls the text.
func TestJourneySpendCursor(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 70)
		journeyOpenSpend(h)
		want := []string{"macbook", "dev-server", "desktop",
			"gpt-5.5-codex", "claude-fable-5-2", "claude-opus-5-5", "gpt-5.3-codex-spark",
			"input", "output", "  of it reasoning", "cache read", "cache write",
			"wed dec 09", "tue dec 08", "mon dec 07", "sun dec 06", "dec 04 – dec 05", "thu dec 03", "dec 01 – dec 02",
			"mon nov 30", "nov 28 – nov 29", "fri nov 27", "nov 20 – nov 26", "thu nov 19", "nov 10 – nov 18"}
		var got []string
		for range want {
			got = append(got, journeyCursor(h))
			h.press("down")
		}
		if !slices.Equal(got, want) {
			t.Fatalf("↓ does not rest the cursor on every machine, model, kind and day row in turn:\n got %q\nwant %q", got, want)
		}
		for i := 0; i < 30 && journeyCursor(h) != "claude-opus-5-5"; i++ {
			h.press("up")
		}

		h.change(func(w *usageWorld) {
			w.History["desktop"] = usageHistoryPages(w.History["desktop"][0].Accounts,
				usageSpend{2, "Codex", "gpt-5.5-codex", 2_520_000_000, 2349, false},
				usageSpend{9, "Claude", "claude-opus-5-5", 561_000_000, 9000, true})
		})
		h.press("ctrl+r")
		rows := journeyTotalled(t, h)
		if models := journeyModels(rows); journeyLine(models, 0) != "claude-opus-5-5" {
			t.Errorf("claude-opus-5-5 did not move to the top of by model: %q", models)
		}
		if got := journeyCursor(h); got != "claude-opus-5-5" {
			t.Errorf("after a reload that moved its row the cursor rests on %q, want claude-opus-5-5", got)
		}

		h.change(func(w *usageWorld) {
			w.History["macbook"] = usageHistoryPages(w.History["macbook"][0].Accounts,
				usageSpend{0, "Claude", "claude-fable-5-2", 561_000_000, 522, true},
				usageSpend{1, "Codex", "gpt-5.5-codex", 1_680_000_000, 1_566, false})
			w.History["desktop"] = usageHistoryPages(w.History["desktop"][0].Accounts,
				usageSpend{2, "Codex", "gpt-5.5-codex", 2_520_000_000, 2349, false})
		})
		h.press("ctrl+r")
		journeyTotalled(t, h)
		if got := journeyCursor(h); got != "macbook" {
			t.Errorf("after a reload without its row the cursor rests on %q, want the first row, macbook", got)
		}
	})
}

// "`enter` on a model opens the fold with shared values, `mixed` where machines
// differ; `1` types into the field and does not change the range" (gate 1);
// "`unread` when a machine's prices were not read"; "while the fold is open its
// keys are the only keys"; "targets are the machines in the filter" (price
// fold); sheet, price fold (heads, shared, focused, empty, mixed and unread
// fields) and keys row.
// red on baseline: history has no row cursor and no enter; prices live on the
// screens behind c.
func TestJourneySpendPriceFold(t *testing.T) {
	w := usageDefaultWorld()
	w.Prices = map[string]map[string]api.UsagePrice{
		"macbook":    {"gpt-5.5-codex": {Input: new(1.25), Output: new(10.0)}},
		"dev-server": {"gpt-5.5-codex": {Input: new(1.25), Output: new(12.0)}},
		"desktop":    {"gpt-5.5-codex": {Input: new(1.25), Output: new(10.0)}},
	}
	usageJourney(t, w, func(h *usageHarness) {
		t := h.t
		h.resize(120, 70)
		journeyOpenSpend(h)
		if !journeyCursorTo(h, "gpt-5.5-codex") {
			t.Errorf("the cursor never rested on the gpt-5.5-codex row")
		}
		h.press("enter")
		rows, _ := journeyPage(h)
		at := slices.IndexFunc(rows, func(row string) bool { return journeyLabel(row) == "gpt-5.5-codex" })
		fold := []string{
			"  price · usd per million tokens · saves to macbook, dev-server, desktop",
			"    input        1.25▏",
			"    output       mixed",
			"    cache read   —  uses the input price",
			"    cache write  —  uses the input price",
		}
		if got := rows[min(at+1, len(rows)):min(at+6, len(rows))]; at < 0 || !slices.Equal(got, fold) {
			t.Fatalf("enter on a model row did not open the price fold under it with the shared values:\n got %q\nwant %q\n%s", got, fold, strings.Join(rows, "\n"))
		}
		if got, want := h.keys(), "enter save  tab next field  ctrl-u clear field  esc cancel"; got != want {
			t.Errorf("keys while editing a price = %q, want %q", got, want)
		}
		h.press("tab")
		if rows, _ = journeyPage(h); journeyLine(rows, at+2) != "    input        1.25" {
			t.Errorf("a shared field left by tab = %q, want %q", journeyLine(rows, at+2), "    input        1.25")
		}

		h.press("esc")
		h.fail("desktop", "history", http.StatusServiceUnavailable)
		h.press("ctrl+r", "enter")
		rows, _ = journeyPage(h)
		at = slices.IndexFunc(rows, func(row string) bool { return journeyLabel(row) == "gpt-5.5-codex" })
		if input, output := journeyLine(rows, at+2), journeyLine(rows, at+3); !strings.HasPrefix(input, "    input        unread") || output != "    output       unread" {
			t.Errorf("fields whose machine was not read do not read `unread`: %q, %q", input, output)
		}

		h.press("esc")
		h.fail("desktop", "history", 0)
		h.press("ctrl+r")
		if !journeyCursorTo(h, "claude-opus-5-5") {
			t.Errorf("the cursor never rested on the claude-opus-5-5 row")
		}
		h.press("enter", "tab")
		rows, _ = journeyPage(h)
		if at = slices.IndexFunc(rows, func(row string) bool { return journeyLabel(row) == "claude-opus-5-5" }); journeyLine(rows, at+2) != "    input        —" {
			t.Errorf("a field no machine prices, left by tab = %q, want %q", journeyLine(rows, at+2), "    input        —")
		}
		h.press("shift+tab")
		n := len(h.requests())
		h.press("1")
		rows = journeyFoldInput(t, h, "    input        1▏")
		if journeyLine(rows, 1) != "30d  nov 10 – dec 9" || len(h.requests()) != n {
			t.Errorf("1 typed into the price fold changed the range: %q, %d new requests", journeyLine(rows, 1), len(h.requests())-n)
		}
		h.press("m", "p", "a", "x", "c", "h", "n", "right", "left", "2")
		rows = journeyFoldInput(t, h, "    input        12▏")
		if !strings.HasPrefix(journeyLine(rows, 0), "usage   quota   ‹spend›") || journeyLine(rows, 1) != "30d  nov 10 – dec 9" || len(h.requests()) != n {
			t.Errorf("keys outside the fold acted while it was open: title %q, range %q, %d new requests", journeyLine(rows, 0), journeyLine(rows, 1), len(h.requests())-n)
		}

		h.press("esc", "m")
		journeyCursorTo(h, "gpt-5.5-codex")
		h.press("enter")
		rows, _ = journeyPage(h)
		at = slices.IndexFunc(rows, func(row string) bool { return journeyLabel(row) == "gpt-5.5-codex" })
		if got, want := journeyLine(rows, at+1), "  price · usd per million tokens · saves to macbook"; at < 0 || got != want {
			t.Errorf("the price head with macbook alone in the filter = %q, want %q", got, want)
		}
	})
}

// journeyFoldInput is the page while the price fold's input field reads
// input, failing when it does not.
func journeyFoldInput(t *testing.T, h *usageHarness, input string) []string {
	t.Helper()
	rows, _ := journeyPage(h)
	at := slices.IndexFunc(rows, func(row string) bool { return journeyLabel(row) == "claude-opus-5-5" })
	if at < 0 || journeyLine(rows, at+1) != "  price · usd per million tokens · saves to macbook, dev-server, desktop" || journeyLine(rows, at+2) != input {
		t.Fatalf("the price fold under claude-opus-5-5 does not show its input field as %q:\n%s", input, strings.Join(rows, "\n"))
	}
	return rows
}

// "a valid save closes the fold and the row reads `your price`; an invalid
// field refuses with its reason" (gate 1); "all saved: the fold closes, the page
// reads again, the status row reads `price saved · <model>`" (price fold).
// red on baseline: no fold opens on a model row.
func TestJourneySpendPriceSave(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 70)
		journeyOpenSpend(h)
		if !journeyCursorTo(h, "claude-opus-5-5") {
			t.Errorf("the cursor never rested on the claude-opus-5-5 row")
		}
		h.press("enter", ".")
		n := len(h.requests())
		h.press("enter")
		journeyFoldInput(t, h, "    input        .▏")
		if got, want := h.status(), "error · input needs a nonnegative price"; got != want {
			t.Errorf("an invalid field's refusal = %q, want %q", got, want)
		}
		if got, want := h.keys(), "enter save  tab next field  ctrl-u clear field  esc cancel  f2 issues"; got != want {
			t.Errorf("keys after a refusal = %q, want %q", got, want)
		}
		if len(h.requests()) != n {
			t.Errorf("a refused price sent %d requests", len(h.requests())-n)
		}

		h.press("ctrl+u", "3", "tab", "1", "5", "enter")
		for _, machine := range journeyMachines {
			if got := journeyWrites(h, n)[machine]; !slices.Equal(got, []string{journeyOpusPrice}) {
				t.Errorf("%s was written %q, want once %q", machine, got, journeyOpusPrice)
			}
		}
		rows, _ := journeyPage(h)
		at := slices.IndexFunc(rows, func(row string) bool { return journeyLabel(row) == "claude-opus-5-5" })
		if got, want := journeyLine(rows, at), journeyRow("claude-opus-5-5", journeyBar(2850, 6003), "2.58B", "$2,850", "your price"); at < 0 || got != want || journeyLine(rows, at+1) != journeyRow("gpt-5.3-codex-spark", "", "92.4M", "no price", "") {
			t.Errorf("after a valid save the fold did not close under a row reading `your price`:\n got %q\nwant %q\n%s", got, want, strings.Join(rows, "\n"))
		}
		writes := slices.IndexFunc(h.requests()[n:], func(r usageRequest) bool { return r.Method == http.MethodPut })
		if got := journeyReads(h, n+max(0, writes)); writes < 0 || !slices.Equal(got, []string{"desktop", "dev-server", "macbook"}) {
			t.Errorf("after a valid save the page read %q, want every machine", got)
		}
		if got, want := h.status(), "price saved · claude-opus-5-5"; got != want {
			t.Errorf("status after a valid save = %q, want %q", got, want)
		}
	})
}

// "one failing machine keeps the lines; `enter` resends identical bytes to it
// alone; `esc` leaves `your price on 2 of 3`" (gate 1); "any failed, once every
// target has answered: the lines stay and the page does not read again" (price
// fold); sheet, saving lines in ember and keys `enter retry  esc close  f2 issues`.
// red on baseline: no fold opens on a model row; the baseline's results screen
// reads the page again after a failure.
func TestJourneySpendPriceRetry(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.fail("desktop", "price", http.StatusServiceUnavailable)
		h.resize(120, 70)
		journeyOpenSpend(h)
		if !journeyCursorTo(h, "claude-opus-5-5") {
			t.Errorf("the cursor never rested on the claude-opus-5-5 row")
		}
		h.press("enter", "3", "tab", "1", "5")
		n := len(h.requests())
		h.press("enter")
		rows, top := journeyPage(h)
		saving := []string{"    macbook  saved", "    dev-server  saved", "    desktop  unconfirmed · service unavailable"}
		at := slices.Index(rows, saving[0])
		if got := rows[max(0, at):min(len(rows), at+3)]; at < 0 || !slices.Equal(got, saving) {
			t.Fatalf("a failed machine did not keep the saving lines:\n got %q\nwant %q\n%s", got, saving, strings.Join(rows, "\n"))
		}
		if style := journeyStyle(h, top+at+2, "unconfirmed · service unavailable"); !journeyEmber(style) {
			t.Errorf("the failure is drawn %q, want ember", style)
		}
		if got, want := h.status(), "error · desktop · price change unconfirmed · service unavailable"; got != want {
			t.Errorf("status after a failed write = %q, want %q", got, want)
		}
		if got, want := h.keys(), "enter retry  esc close  f2 issues"; got != want {
			t.Errorf("keys after a failed write = %q, want %q", got, want)
		}
		sent := journeyWrites(h, n)
		for _, machine := range journeyMachines {
			if !slices.Equal(sent[machine], []string{journeyOpusPrice}) {
				t.Errorf("%s was written %q, want once %q", machine, sent[machine], journeyOpusPrice)
			}
		}
		if got := journeyReads(h, n); len(got) != 0 {
			t.Errorf("the page read %q again after a failed write", got)
		}
		if page := strings.Join(h.frame(), "\n"); strings.Contains(page, "saving custom price") || strings.Contains(page, "custom model prices") {
			t.Errorf("a price write shows the old results screen:\n%s", page)
		}

		retry := len(h.requests())
		h.press("enter")
		if got := journeyWrites(h, retry); len(got) != 1 || !slices.Equal(got["desktop"], sent["desktop"]) {
			t.Errorf("enter resent %q, want desktop's first bytes alone %q", got, sent["desktop"])
		}
		if got := journeyReads(h, retry); len(got) != 0 {
			t.Errorf("the page read %q again after a failed retry", got)
		}

		closed := len(h.requests())
		h.press("esc")
		if got := journeyReads(h, closed); !slices.Equal(got, []string{"desktop", "dev-server", "macbook"}) {
			t.Errorf("esc read %q, want every machine", got)
		}
		rows, _ = journeyPage(h)
		at = slices.IndexFunc(rows, func(row string) bool { return journeyLabel(row) == "claude-opus-5-5" })
		if got, want := journeyLine(rows, at), journeyRow("claude-opus-5-5", journeyBar(2850, 6003), "2.58B", "$2,850", "your price on 2 of 3"); got != want || slices.Contains(rows, saving[0]) {
			t.Errorf("esc after a failed write did not close on a row reading `your price on 2 of 3`:\n got %q\nwant %q\n%s", got, want, strings.Join(rows, "\n"))
		}
	})
}

// "`esc` at any time stops waiting, closes the fold and reads the page again.
// ... a late reply is dropped" (price fold); "esc during a price save stops
// waiting, closes and reads again" (decisions).
// red on baseline: no fold opens on a model row.
func TestJourneySpendPriceEscDuringSave(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.hold("desktop", "price")
		h.resize(120, 70)
		journeyOpenSpend(h)
		if !journeyCursorTo(h, "claude-opus-5-5") {
			t.Errorf("the cursor never rested on the claude-opus-5-5 row")
		}
		h.press("enter", "3", "tab", "1", "5", "enter")
		rows, _ := journeyPage(h)
		saving := []string{"    macbook  saved", "    dev-server  saved", "    desktop  saving…"}
		at := slices.Index(rows, saving[0])
		if got := rows[max(0, at):min(len(rows), at+3)]; at < 0 || !slices.Equal(got, saving) {
			t.Fatalf("a save waiting on desktop does not show its saving lines:\n got %q\nwant %q\n%s", got, saving, strings.Join(rows, "\n"))
		}
		if got, want := h.keys(), "esc close"; got != want {
			t.Errorf("keys while waiting = %q, want %q", got, want)
		}

		n := len(h.requests())
		h.press("esc")
		if got := journeyReads(h, n); !slices.Equal(got, []string{"desktop", "dev-server", "macbook"}) {
			t.Errorf("esc during a save read %q, want every machine", got)
		}
		rows, _ = journeyPage(h)
		at = slices.IndexFunc(rows, func(row string) bool { return journeyLabel(row) == "claude-opus-5-5" })
		if got, want := journeyLine(rows, at), journeyRow("claude-opus-5-5", journeyBar(2850, 6003), "2.58B", "$2,850", "your price on 2 of 3"); got != want || slices.Contains(rows, saving[0]) {
			t.Errorf("esc during a save did not close the fold on what each machine holds:\n got %q\nwant %q\n%s", got, want, strings.Join(rows, "\n"))
		}

		frame, status, n := h.frame(), h.status(), len(h.requests())
		h.release("desktop", "price")
		if !slices.Equal(h.frame(), frame) || h.status() != status || len(h.requests()) != n {
			t.Errorf("a reply landing after esc changed the page: status %q, %d new requests\n%s", h.status(), len(h.requests())-n, strings.Join(h.frame(), "\n"))
		}
	})
}

// "`x` clears a price with no question" (gate 1); "`x` clears the model's price
// on the targets: the fold opens straight on the saving lines. no question"
// (price fold); sheet, clear head and `price cleared · <model>`.
// red on baseline: x acts only on the price list behind c.
func TestJourneySpendClearPrice(t *testing.T) {
	w := usageDefaultWorld()
	w.Prices["dev-server"] = map[string]api.UsagePrice{"gpt-5.5-codex": {Input: new(1.25), Output: new(10.0)}}
	usageJourney(t, w, func(h *usageHarness) {
		t := h.t
		h.hold("macbook", "price")
		h.resize(120, 70)
		journeyOpenSpend(h)
		if !journeyCursorTo(h, "gpt-5.5-codex") {
			t.Errorf("the cursor never rested on the gpt-5.5-codex row")
		}
		n := len(h.requests())
		h.press("x")
		rows, _ := journeyPage(h)
		at := slices.IndexFunc(rows, func(row string) bool { return journeyLabel(row) == "gpt-5.5-codex" })
		fold := []string{"  clear price · saves to macbook, dev-server, desktop", "    macbook  saving…", "    dev-server  saved", "    desktop  saved"}
		if got := rows[min(at+1, len(rows)):min(at+5, len(rows))]; at < 0 || !slices.Equal(got, fold) {
			t.Fatalf("x did not open the fold straight on the saving lines:\n got %q\nwant %q\n%s", got, fold, strings.Join(rows, "\n"))
		}
		if strings.Contains(h.status(), "[y/n]") {
			t.Errorf("x asked a question: %q", h.status())
		}
		for _, machine := range journeyMachines {
			if got, want := journeyWrites(h, n)[machine], `{"model":"gpt-5.5-codex","price":null}`; !slices.Equal(got, []string{want}) {
				t.Errorf("x wrote %q to %s, want once %q", got, machine, want)
			}
		}

		h.release("macbook", "price")
		rows, _ = journeyPage(h)
		if got, want := journeyLine(rows, at), journeyRow("gpt-5.5-codex", journeyBar(6003, 6003), "6.44B", "≈$6,003", ""); got != want || journeyLabel(journeyLine(rows, at+1)) != "claude-fable-5-2" {
			t.Errorf("a cleared price did not close the fold on a row without `your price`:\n got %q\nwant %q\n%s", got, want, strings.Join(rows, "\n"))
		}
		if got, want := h.status(), "price cleared · gpt-5.5-codex"; got != want {
			t.Errorf("status after clearing = %q, want %q", got, want)
		}
	})
}

// "gone: the price list, the results screen, resume draft, the model-name
// field" (price fold); "delete ... the keys `h`, `n`, `c`, `tab` as a toggle"
// (structure).
// red on baseline: c opens the price list, n steps to now, tab toggles by day,
// h on the quota view opens history.
func TestJourneySpendOldKeysGone(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 70)
		journeyOpenSpend(h)
		page, _ := journeyPage(h)
		n := len(h.requests())
		for _, key := range []string{"c", "h", "n", "tab"} {
			h.press(key)
			if rows, _ := journeyPage(h); !slices.Equal(rows, page) || len(h.requests()) != n {
				t.Fatalf("%s still acts on spend:\n%s", key, strings.Join(rows, "\n"))
			}
		}
		for _, hint := range strings.Split(h.keys(), "  ") {
			if strings.HasPrefix(hint, "c ") || strings.HasPrefix(hint, "h ") || strings.HasPrefix(hint, "n ") || strings.HasPrefix(hint, "tab ") {
				t.Errorf("spend still offers %q", hint)
			}
		}

		h.press("esc", "U")
		quota, _ := journeyPage(h)
		h.press("h")
		if rows, _ := journeyPage(h); journeyLine(rows, 0) != journeyLine(quota, 0) || len(journeyReads(h, n)) != 0 {
			t.Errorf("h on quota still opens spend:\n%s", strings.Join(rows, "\n"))
		}
	})
}

// "total: cost, bold, to the cent · tokens · sessions" (spend view); sheet, the
// totals for one session, no price and none answered, wide and at 23 cells;
// its note 13: with nothing counted no section but `by machine` follows.
// red on baseline: the total is "56340000 tokens · 1 session" over "$18.66
// reported", under no range line.
func TestJourneySpendTotals(t *testing.T) {
	w := usageDefaultWorld()
	w.History = map[string][]api.UsageHistory{
		"macbook":    usageHistoryPages(w.History["macbook"][0].Accounts, usageSpend{3, "Claude", "claude-haiku-5-5", 56_340_000, 18.66, true}),
		"dev-server": usageHistoryPages(w.History["dev-server"][0].Accounts),
		"desktop":    usageHistoryPages(w.History["desktop"][0].Accounts),
	}
	usageJourney(t, w, func(h *usageHarness) {
		t := h.t
		h.resize(120, 60)
		journeyOpenSpend(h)
		total := func(wide string, narrow []string) {
			t.Helper()
			rows, _ := journeyPage(h)
			if got := journeyLine(rows, 3); got != wide {
				t.Errorf("total = %q, want %q\n%s", got, wide, strings.Join(rows, "\n"))
			}
			h.resize(28, 60)
			rows, _ = journeyPage(h)
			if got := rows[min(3, len(rows)):min(3+len(narrow), len(rows))]; !slices.Equal(got, narrow) {
				t.Errorf("total at 23 cells = %q, want %q", got, narrow)
			}
			h.resize(120, 60)
		}
		total("$18.66   56,340,000 tokens · 1 session", []string{"$18.66", "56.3M tokens", "1 session"})

		h.change(func(w *usageWorld) {
			w.History["macbook"] = usageHistoryPages(w.History["macbook"][0].Accounts,
				usageSpend{3, "Codex", "gpt-5.3-codex-spark", 46_200_000, -1, false},
				usageSpend{5, "Codex", "gpt-5.3-codex-spark", 46_200_000, -1, false})
		})
		h.press("ctrl+r")
		total("no price   92,400,000 tokens · 2 sessions", []string{"no price", "92.4M tokens", "2 sessions"})

		for _, machine := range journeyMachines {
			h.fail(machine, "history", http.StatusServiceUnavailable)
		}
		h.press("ctrl+r")
		rows, top := journeyPage(h)
		want := []string{"30d  nov 10 – dec 9", "", "no answer", "", journeyHead("by machine")}
		for _, machine := range journeyMachines {
			want = append(want, journeyRow(machine, "", "", "no answer", ""))
		}
		if got := rows[min(1, len(rows)):]; !slices.Equal(got, want) {
			t.Errorf("with no machine answering the page is not `no answer` and by machine alone:\n got %q\nwant %q", got, want)
		} else if style := journeyStyle(h, top+3, "no answer"); !journeyEmber(style) {
			t.Errorf("the total `no answer` is drawn %q, want ember", style)
		}
		h.resize(28, 60)
		rows, _ = journeyPage(h)
		want = []string{"30d  nov 10 – dec 9", "", "no answer", "", "by machine"}
		for _, machine := range journeyMachines {
			want = append(want, journeyNarrow(machine, "no answer"))
		}
		if got := rows[min(1, len(rows)):]; !slices.Equal(got, want) {
			t.Errorf("at 23 cells with no machine answering:\n got %q\nwant %q", got, want)
		}
	})
}

// "with a 23-cell body no line is over 23 cells and no row wraps" (gate 1) for
// what the ledger world never draws: the machine marks, the total while one
// reads, range lines with filters and in 24h, the price fold and its saving
// lines. Sheet, the 23-cell column; its notes 4, 8 and 19. Once in a 28-column
// window, once beside a session, whose rail is as narrow.
// red on baseline: the dump wraps sentences of raw integers at the body's edge.
func TestJourneySpendNarrowMarks(t *testing.T) {
	for _, beside := range []bool{false, true} {
		t.Run(map[bool]string{false: "28 columns", true: "beside a session"}[beside], func(t *testing.T) {
			w := usageDefaultWorld()
			price := api.UsagePrice{Input: new(1.25), Output: new(10.0)}
			w.Prices = map[string]map[string]api.UsagePrice{"macbook": {"gpt-5.5-codex": price}, "dev-server": {"gpt-5.5-codex": price}, "desktop": {"gpt-5.5-codex": price}}
			usageJourney(t, w, func(h *usageHarness) {
				t := h.t
				narrow := func(on bool) {
					switch {
					case !on:
						h.besideSession(false)
						h.resize(120, 90)
					case beside:
						h.resize(120, 90)
						h.besideSession(true)
					default:
						h.resize(28, 90)
					}
				}
				page := func() []string {
					t.Helper()
					rows, _ := journeyPage(h)
					for _, row := range rows {
						if utf8.RuneCountInString(row) > 23 {
							t.Errorf("a line is over 23 cells: %q", row)
						}
					}
					return rows
				}
				head := func(want []string) {
					t.Helper()
					rows := page()
					if got := rows[min(1, len(rows)):min(1+len(want), len(rows))]; !slices.Equal(got, want) {
						t.Errorf("the page at 23 cells begins\n got %q\nwant %q\n%s", got, want, strings.Join(rows, "\n"))
					}
				}
				narrow(true)
				h.fail("desktop", "history", http.StatusServiceUnavailable)
				journeyOpenSpend(h)
				machines := []string{"by machine", journeyNarrow("macbook", "≈$4,416"), journeyNarrow("dev-server", "≈$5,099"), journeyNarrow("desktop", "no answer")}
				head(append([]string{"30d  nov 10 – dec 9", "", "≈$9,515.00", "8.83B tokens", "173 sessions", ""}, machines...))

				h.fail("desktop", "history", 0)
				h.change(func(w *usageWorld) { w.History["desktop"][2].From = w.History["desktop"][2].From.Add(24 * time.Hour) })
				h.press("ctrl+r")
				machines[3] = journeyNarrow("desktop", "not counted")
				head(append([]string{"30d  nov 10 – dec 9", "", "≈$9,515.00", "8.83B tokens", "173 sessions", ""}, machines...))
				if n := strings.Count(strings.Join(page(), " "), "desktop answered for a different range"); n != 1 {
					t.Errorf("the note `desktop answered for a different range` appears %d times at 23 cells, want once", n)
				}

				h.change(func(w *usageWorld) { w.History["desktop"][2].From = w.History["desktop"][2].From.Add(-24 * time.Hour) })
				h.hold("dev-server", "history")
				h.press("ctrl+r")
				head([]string{"30d  nov 10 – dec 9", "", "≈$7,287.00", "7.43B tokens", "146 sessions · reading…", "",
					"by machine", journeyNarrow("macbook", "≈$4,416"), journeyNarrow("dev-server", "reading…"), journeyNarrow("desktop", "≈$2,871")})
				h.release("dev-server", "history")

				for _, step := range []struct {
					key  string
					want []string
				}{
					{"m", []string{"30d  nov 10 – dec 9", "only macbook"}},
					{"p", []string{"30d  nov 10 – dec 9", "only macbook", "only codex"}},
					{"m", []string{"30d  nov 10 – dec 9", "only dev-server", "only codex"}},
					{"m", []string{"30d  nov 10 – dec 9", "only desktop", "only codex"}},
					{"m", []string{"30d  nov 10 – dec 9", "only codex"}},
					{"p", []string{"30d  nov 10 – dec 9", "only claude"}},
					{"p", []string{"30d  nov 10 – dec 9"}},
					{"1", []string{"24h  dec 8 15:10 –", "dec 9 15:10"}},
					{"3", []string{"30d  nov 10 – dec 9"}},
				} {
					h.press(step.key)
					head(append(step.want, ""))
				}

				narrow(false)
				journeyCursorTo(h, "gpt-5.5-codex")
				narrow(true)
				h.press("enter")
				rows := page()
				fold := []string{"price", "usd per million tokens", "saves to macbook,", "dev-server, desktop",
					"input        1.25▏", "output       10", "cache read   —", "  uses the input price", "cache write  —", "  uses the input price"}
				if at := slices.Index(rows, "price"); at < 0 || !slices.Equal(rows[at:min(at+len(fold), len(rows))], fold) {
					t.Errorf("the price fold at 23 cells:\n got %q\nwant %q\n%s", rows[max(0, at):min(max(0, at)+len(fold), len(rows))], fold, strings.Join(rows, "\n"))
				}

				h.hold("dev-server", "price")
				h.fail("desktop", "price", http.StatusServiceUnavailable)
				h.press("tab", "ctrl+u", "1", "2", "enter")
				rows = page()
				saving := []string{"macbook  saved", "dev-server  saving…", "desktop  unconfirmed", "  service unavailable"}
				if at := slices.Index(rows, saving[0]); at < 0 || !slices.Equal(rows[at:min(at+len(saving), len(rows))], saving) {
					t.Errorf("the saving lines at 23 cells:\n got %q\nwant %q\n%s", rows[max(0, at):min(max(0, at)+len(saving), len(rows))], saving, strings.Join(rows, "\n"))
				}
				h.release("dev-server", "price")
			})
		})
	}
}

// sheet, status row: "a refusal names its field as the fold labels it" (its
// note 22: `cache read` and `cache write` lose ` (optional)`); "a refusal
// (`input needs a nonnegative price`) is the fold's problem line" (price fold).
// Each field refuses in turn and nothing is sent.
// red on baseline: the cache refusals read "error · cache write (optional)
// needs a nonnegative price" and "error · cache read (optional) needs …".
func TestJourneySpendPriceRefusals(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 70)
		journeyOpenSpend(h)
		rows, _ := journeyPage(h)
		save := "enter"
		if strings.HasPrefix(journeyLine(rows, 0), "usage   now   history") {
			// The baseline edits prices on the screens behind c and saves with ctrl-s.
			h.press("c")
			for i := 0; i < 10 && !strings.Contains(strings.Join(h.frame(), "\n"), "› claude-opus-5-5"); i++ {
				h.press("down")
			}
			save = "ctrl+s"
		} else {
			journeyCursorTo(h, "claude-opus-5-5")
		}
		n := len(h.requests())
		h.press("enter", "tab", "tab", "tab")
		for _, step := range []struct {
			keys []string
			want string
		}{
			{[]string{"."}, "error · cache write needs a nonnegative price"},
			{[]string{"ctrl+u", "shift+tab", "."}, "error · cache read needs a nonnegative price"},
			{[]string{"ctrl+u", "shift+tab", "."}, "error · output needs a nonnegative price"},
			{[]string{"shift+tab", "."}, "error · input needs a nonnegative price"},
		} {
			h.press(append(step.keys, save)...)
			if got := h.status(); got != step.want {
				t.Errorf("a refused price field = %q, want %q", got, step.want)
			}
		}
		if len(h.requests()) != n {
			t.Errorf("refused prices sent %d requests", len(h.requests())-n)
		}
	})
}

// "saving replaces the fields with one line per target: … `desktop  not sent ·
// <reason>` ember" (price fold); sheet, saving lines not sent and not sent
// unread, the issue `error · desktop · price change not sent · …`, keys `esc
// close  f2 issues` while waiting after a machine failed. desktop holds no
// price for gpt-5.5-codex, so a save that leaves input untouched never builds
// its request; with its history unread it cannot read its current prices.
// red on baseline: no fold opens on a model row.
func TestJourneySpendPriceNotSent(t *testing.T) {
	w := usageDefaultWorld()
	price := api.UsagePrice{Input: new(1.25), Output: new(10.0)}
	w.Prices = map[string]map[string]api.UsagePrice{"macbook": {"gpt-5.5-codex": price}, "dev-server": {"gpt-5.5-codex": price}}
	usageJourney(t, w, func(h *usageHarness) {
		t := h.t
		h.resize(120, 70)
		journeyOpenSpend(h)
		if !journeyCursorTo(h, "gpt-5.5-codex") {
			t.Errorf("the cursor never rested on the gpt-5.5-codex row")
		}
		h.hold("macbook", "price")
		n := len(h.requests())
		h.press("enter", "tab", "ctrl+u", "1", "2", "enter")
		saving := []string{"    macbook  saving…", "    dev-server  saved", "    desktop  not sent · input needs a nonnegative price"}
		rows, top := journeyPage(h)
		at := slices.Index(rows, saving[0])
		if got := rows[max(0, at):min(len(rows), max(0, at)+3)]; at < 0 || !slices.Equal(got, saving) {
			t.Fatalf("a machine without an input price is not `not sent` beside one still saving:\n got %q\nwant %q\n%s", got, saving, strings.Join(rows, "\n"))
		}
		if style := journeyStyle(h, top+at+2, "not sent · input needs a nonnegative price"); !journeyEmber(style) {
			t.Errorf("`not sent` is drawn %q, want ember", style)
		}
		if got, want := h.keys(), "esc close  f2 issues"; got != want {
			t.Errorf("keys while waiting after a machine failed = %q, want %q", got, want)
		}
		if got, want := h.status(), "error · desktop · price change not sent · input needs a nonnegative price"; got != want {
			t.Errorf("status after a request never built = %q, want %q", got, want)
		}
		sent := `{"model":"gpt-5.5-codex","price":{"inputCostPerMillionTokens":1.25,"outputCostPerMillionTokens":12}}`
		if got, want := journeyWrites(h, n), map[string][]string{"macbook": {sent}, "dev-server": {sent}}; !maps.EqualFunc(got, want, slices.Equal) {
			t.Errorf("a save desktop cannot build wrote\n got %q\nwant %q", got, want)
		}
		h.release("macbook", "price")
		saving[0] = "    macbook  saved"
		if rows, _ = journeyPage(h); !slices.Equal(rows[max(0, at):min(len(rows), max(0, at)+3)], saving) || h.keys() != "enter retry  esc close  f2 issues" {
			t.Errorf("once every machine answered the lines are not kept with `enter retry`:\n got %q, keys %q\nwant %q", rows[max(0, at):min(len(rows), max(0, at)+3)], h.keys(), saving)
		}

		h.press("esc")
		h.fail("desktop", "history", http.StatusServiceUnavailable)
		h.press("ctrl+r")
		if !journeyCursorTo(h, "claude-opus-5-5") {
			t.Errorf("the cursor never rested on the claude-opus-5-5 row")
		}
		h.press("enter", "ctrl+u", "3", "tab", "ctrl+u", "1", "5", "enter")
		rows, _ = journeyPage(h)
		if want := "    desktop  not sent · could not read current prices: service unavailable"; !slices.Contains(rows, want) {
			t.Errorf("a machine whose prices could not be read does not read %q:\n%s", want, strings.Join(rows, "\n"))
		}
	})
}

// "a hint appears only while its key acts. `enter` leads the row"; "`?` swaps
// the body for the view's keys, one per line … `?` or `esc` returns" (page);
// sheet, keys row for spend and the price fold, wide and in a 28-column
// window, and the spend `?` list; its notes 9, 10 and 12.
// red on baseline: spend offers "n now  tab model/time  p provider  a account
// ? keys  esc back  1–4 24h/7d/30d/90d".
func TestJourneySpendKeys(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 70)
		journeyOpenSpend(h)
		keys := func(where, want string) {
			t.Helper()
			if got := h.keys(); got != want {
				t.Errorf("keys on %s = %q, want %q", where, got, want)
			}
		}
		keys("a machine row", "1–4 24h/7d/30d/90d  m machine  p provider  a account  ←→ step view  ↑↓ jk row  ctrl-r refresh  ? keys  esc close")
		journeyCursorTo(h, "gpt-5.5-codex")
		keys("a model row with a price", "enter set price…  x clear price  1–4 24h/7d/30d/90d  m machine  p provider  a account  ←→ step view  ? keys  esc close")
		h.press("?")
		list := []string{"", "enter set price…", "x clear price", "1–4 24h/7d/30d/90d", "m machine", "p provider", "a account",
			"←→ step view", "↑↓ jk row", "pgup pgdown scroll", "ctrl-r refresh"}
		if rows, _ := journeyPage(h); !slices.Equal(rows[min(1, len(rows)):], list) {
			t.Errorf("? on a model row with a price does not list spend's keys under the title:\n got %q\nwant %q", rows[min(1, len(rows)):], list)
		}
		keys("the keys list", "esc back")
		h.press("?")
		if got := journeyCursor(h); got != "gpt-5.5-codex" {
			t.Errorf("? again returned to the page with the cursor on %q, want gpt-5.5-codex", got)
		}
		h.press("down")
		keys("a model row", "enter set price…  1–4 24h/7d/30d/90d  m machine  p provider  a account  ←→ step view  ↑↓ jk row  ? keys  esc close")

		h.fail("desktop", "history", http.StatusServiceUnavailable)
		h.press("ctrl+r", "up")
		keys("a model row with a price, an issue", "enter set price…  x clear price  1–4 24h/7d/30d/90d  m machine  p provider  a account  ? keys  esc close  f2 issues")
		h.press("down")
		keys("a model row, an issue", "enter set price…  1–4 24h/7d/30d/90d  m machine  p provider  a account  ←→ step view  ? keys  esc close  f2 issues")
		journeyCursorTo(h, "input")
		keys("a kind row, an issue", "1–4 24h/7d/30d/90d  m machine  p provider  a account  ←→ step view  ↑↓ jk row  ? keys  esc close  f2 issues")
		h.press("?")
		keys("the keys list, an issue", "esc back  f2 issues")
		h.press("esc")
		if rows, _ := journeyPage(h); journeyLine(rows, 1) != "30d  nov 10 – dec 9" {
			t.Errorf("esc from the keys list did not return to the page:\n%s", strings.Join(rows, "\n"))
		}

		h.resize(28, 70)
		keys("a kind row in a 28-column window, an issue", "? keys  esc close  f2 issues")
		h.fail("desktop", "history", 0)
		h.press("ctrl+r")
		keys("a kind row in a 28-column window", "m machine  ? keys  esc close")
		h.resize(120, 70)
		for i := 0; i < 30 && journeyCursor(h) != "gpt-5.5-codex"; i++ {
			h.press("up")
		}
		h.resize(28, 70)
		h.press("?")
		if rows, _ := journeyPage(h); !slices.Equal(rows[min(1, len(rows)):], list) {
			t.Errorf("? at 23 cells does not list spend's keys under the title:\n got %q\nwant %q", rows[min(1, len(rows)):], list)
		}
		h.press("?", "enter")
		keys("the price fold in a 28-column window", "enter save  esc cancel")
		h.press("ctrl+u", ".", "enter")
		keys("the price fold in a 28-column window, a refusal", "esc cancel  f2 issues")
	})
}

// Preservation: "usage-history status issues" (gate 3), `error · huawei · usage
// history unavailable · machine unavailable` (sheet, status_sources.go:134).
// Passes on the baseline and after.
func TestJourneyUsageHistoryIssueKept(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.fail("desktop", "history", http.StatusServiceUnavailable)
		journeyOpenSpend(h)
		if got, want := h.status(), "error · desktop · usage history unavailable · service unavailable"; got != want {
			t.Errorf("status with desktop's history failing = %q, want %q", got, want)
		}
	})
}

// Preservation: "targets are the machines in the filter, as now"; "an untouched
// field keeps each machine's own value (`usagePriceSave.change`, unchanged)"
// (price fold). macbook and dev-server hold different cache read prices for
// claude-opus-5-5 and desktop none; a save of input and output sends each
// machine the bytes the baseline sends it, first to every machine, then with
// macbook alone in the filter to macbook alone.
// Passes on the baseline and after.
func TestJourneyPriceWriteBodyKept(t *testing.T) {
	w := usageDefaultWorld()
	w.Prices = map[string]map[string]api.UsagePrice{
		"macbook":    {"claude-opus-5-5": {Input: new(2.0), Output: new(9.0), CacheRead: new(0.2)}},
		"dev-server": {"claude-opus-5-5": {Input: new(2.0), Output: new(9.0), CacheRead: new(0.3)}},
	}
	usageJourney(t, w, func(h *usageHarness) {
		t := h.t
		h.resize(120, 70)
		journeyOpenSpend(h)
		rows, _ := journeyPage(h)
		// The baseline edits prices on the screens behind c, saves with ctrl-s,
		// and narrows the machines in a checklist behind m.
		// Today's body, under either title, still carries the c and m screens.
		baseline := slices.Contains(rows, "m machines · c custom prices")
		// Until the price fold binds enter on a model row, the page still opens
		// the screens behind c, and m steps the machine filter.
		screens := false
		write := func(input, output string) {
			if !baseline {
				journeyCursorTo(h, "claude-opus-5-5")
				screens = !strings.HasPrefix(h.keys(), "enter")
			}
			if baseline || screens {
				h.press("c")
				for i := 0; i < 10 && !strings.Contains(strings.Join(h.frame(), "\n"), "› claude-opus-5-5"); i++ {
					h.press("down")
				}
				h.press("enter", "ctrl+u", input, "tab", "ctrl+u")
				h.press(strings.Split(output, "")...)
				h.press("ctrl+s")
				return
			}
			h.press("enter", "ctrl+u", input, "tab", "ctrl+u")
			h.press(strings.Split(output, "")...)
			h.press("enter")
		}
		n := len(h.requests())
		write("3", "15")
		want := map[string][]string{
			"macbook":    {`{"model":"claude-opus-5-5","price":{"inputCostPerMillionTokens":3,"outputCostPerMillionTokens":15,"cacheReadCostPerMillionTokens":0.2}}`},
			"dev-server": {`{"model":"claude-opus-5-5","price":{"inputCostPerMillionTokens":3,"outputCostPerMillionTokens":15,"cacheReadCostPerMillionTokens":0.3}}`},
			"desktop":    {journeyOpusPrice},
		}
		if got := journeyWrites(h, n); !maps.EqualFunc(got, want, slices.Equal) {
			t.Errorf("a save to every machine wrote\n got %q\nwant %q", got, want)
		}

		switch {
		case baseline:
			h.press("esc", "m", "n", "space", "enter")
		case screens:
			h.press("esc", "m")
		default:
			h.press("m")
		}
		n = len(h.requests())
		write("4", "16")
		want = map[string][]string{
			"macbook": {`{"model":"claude-opus-5-5","price":{"inputCostPerMillionTokens":4,"outputCostPerMillionTokens":16,"cacheReadCostPerMillionTokens":0.2}}`},
		}
		if got := journeyWrites(h, n); !maps.EqualFunc(got, want, slices.Equal) {
			t.Errorf("a save with macbook alone in the filter wrote\n got %q\nwant %q", got, want)
		}
	})
}
