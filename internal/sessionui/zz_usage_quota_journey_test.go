package sessionui

// Journeys for the usage page's quota view, the band and the reset guards:
// docs/issues/usage-page.md. The red ones fail on today's code. Delete them
// with the harness once the page is built and they pass.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/compositor"
)

// quotaPageText is the browser's list body as painted: the rows below the
// strip down to the first row whose gutter is not blank, less blank lines at
// either end. A line is the list's text from the body's first cell, spaces
// trimmed from its end; beside a session the list is the rail's columns.
type quotaPageText struct {
	lines []string
	rows  []int    // each line's frame row
	lips  []string // each line's first cell
}

func readQuotaPage(h *usageHarness) quotaPageText {
	var page quotaPageText
	for y, row := range h.frame() {
		cells := []rune(row)
		if h.beside {
			cells = cells[:min(len(cells), compositor.RailColumns)]
		}
		gutter, lip, text := "", " ", ""
		if len(cells) > 0 {
			lip = string(cells[0])
			gutter = string(cells[1:min(len(cells), rowNameStart)])
		}
		if len(cells) > rowNameStart {
			text = strings.TrimRight(string(cells[rowNameStart:]), " ")
		}
		if y == 0 || strings.TrimSpace(gutter) != "" {
			if len(page.lines) > 0 {
				break
			}
			continue
		}
		page.lines, page.rows, page.lips = append(page.lines, text), append(page.rows, y), append(page.lips, lip)
	}
	for len(page.lines) > 0 && page.lines[0] == "" {
		page.lines, page.rows, page.lips = page.lines[1:], page.rows[1:], page.lips[1:]
	}
	for n := len(page.lines); n > 0 && page.lines[n-1] == ""; n-- {
		page.lines, page.rows, page.lips = page.lines[:n-1], page.rows[:n-1], page.lips[:n-1]
	}
	return page
}

func (p quotaPageText) String() string {
	var b strings.Builder
	for i, line := range p.lines {
		b.WriteString(p.lips[i] + "   " + line + "\n")
	}
	return b.String()
}

func (p quotaPageText) index(line string) int { return slices.Index(p.lines, line) }

var quotaScrollMark = regexp.MustCompile(`^[↑↓] \d+ more$`)

// block is the account's lines from its name line to the next blank line or
// scroll mark, and where it starts; -1 when no line names the account.
func (p quotaPageText) block(name string) (int, []string) {
	for i, line := range p.lines {
		if line == name || strings.HasPrefix(line, name+"  ") {
			end := i
			for end < len(p.lines) && p.lines[end] != "" && !quotaScrollMark.MatchString(p.lines[end]) {
				end++
			}
			return i, p.lines[i:end]
		}
	}
	return -1, nil
}

// quotaGaugeColumn is the body cell of the line's first gauge glyph, or -1.
func quotaGaugeColumn(line string) int {
	for i, r := range []rune(line) {
		if strings.ContainsRune("━╾─┷┵┴╌═╧", r) {
			return i
		}
	}
	return -1
}

// quotaCells parses one styled() row into its cells and each cell's style.
func quotaCells(row string) ([]rune, []string) {
	var cells []rune
	var styles []string
	for row != "" {
		style, run := "", row
		if rest, ok := strings.CutPrefix(row, "⟦"); ok {
			style, rest, _ = strings.Cut(rest, "|")
			run, row, _ = strings.Cut(rest, "⟧")
		} else if i := strings.Index(row, "⟦"); i >= 0 {
			run, row = row[:i], row[i:]
		} else {
			row = ""
		}
		for _, r := range run {
			cells, styles = append(cells, r), append(styles, style)
		}
	}
	return cells, styles
}

func quotaRaised(style string) bool { return style == "raise" || strings.HasSuffix(style, ",raise") }

// quotaStyle is the style of the first sub on frame row y, the raise left out:
// one style, or each style it spans joined by " + ".
func quotaStyle(h *usageHarness, y int, sub string) string {
	cells, styles := quotaCells(h.styled()[y])
	at := strings.Index(string(cells), sub)
	if at < 0 {
		return fmt.Sprintf("absent from row %d", y)
	}
	at = len([]rune(string(cells)[:at]))
	var seen []string
	for _, style := range styles[at : at+len([]rune(sub))] {
		style = strings.TrimSuffix(strings.TrimSuffix(style, "raise"), ",")
		if !slices.Contains(seen, style) {
			seen = append(seen, style)
		}
	}
	return strings.Join(seen, " + ")
}

// quotaCursorOn checks that the lines of name's block, and only they, carry
// the gold lip and the raise from the lip to the end of their text.
func quotaCursorOn(t *testing.T, h *usageHarness, name string) {
	t.Helper()
	page := readQuotaPage(h)
	start, block := page.block(name)
	if start < 0 {
		t.Errorf("the cursor's block carries the gold lip and the raise: no block names %s\n%s", name, page)
		return
	}
	styled := h.styled()
	for i, line := range page.lines {
		cells, styles := quotaCells(styled[page.rows[i]])
		end := min(len(cells), rowNameStart+ansi.StringWidth(line))
		raised := 0
		for _, style := range styles[:end] {
			if quotaRaised(style) {
				raised++
			}
		}
		lipped := len(cells) > 0 && cells[0] == '▌' && styles[0] == "gold,raise"
		switch inside := i >= start && i < start+len(block); {
		case inside && (!lipped || raised != end):
			t.Errorf("the cursor's block carries the gold lip and the raise: %s's line %q is %q", name, line, styled[page.rows[i]])
		case !inside && (len(cells) > 0 && cells[0] == '▌' || raised != 0):
			t.Errorf("only the cursor's block (%s) carries the lip and the raise: %q is %q", name, line, styled[page.rows[i]])
		}
	}
}

// quotaDetailReads lists, per quota profiles read, its detail keys.
func quotaDetailReads(h *usageHarness) [][]string {
	var reads [][]string
	for _, r := range h.requests() {
		if u, err := url.ParseRequestURI(r.Path); err == nil && r.Method == http.MethodGet && u.Path == api.QuotaProfilesPath {
			reads = append(reads, u.Query()["detail"])
		}
	}
	return reads
}

// quotaHistoryReads lists each usage history read as "machine days", sorted:
// the plan orders machines on the page, not their reads.
func quotaHistoryReads(h *usageHarness) []string {
	var reads []string
	for _, r := range h.requests() {
		if u, err := url.ParseRequestURI(r.Path); err == nil && u.Path == api.UsageHistoryPath {
			reads = append(reads, r.Machine+" "+u.Query().Get("days"))
		}
	}
	slices.Sort(reads)
	return reads
}

func quotaRedeems(h *usageHarness) []usageRequest {
	return slices.DeleteFunc(h.requests(), func(r usageRequest) bool { return r.Method != http.MethodPost })
}

const quotaTitle = "usage   ‹quota›   spend"

// The default world's accounts as the sheet draws them at 115 cells, the
// cursor on personal.
var quotaWideBlocks = []struct {
	name  string
	lines []string
}{
	{"personal", []string{
		"personal  codex · pro · me@example.com · Personal                       2m old",
		"  5h    ━━━━━━━━━━┷━━━━─────────  62%   2h 13m   17:23",
		"  7d    ━━━━╾────────────┴──────  19%   5d 4h    mon 19:10",
		"  2 banked resets · next expires dec 30",
		"  › weekly limit reset · resets your weekly usage now · expires dec 30 15:10",
		"    5-hour limit reset · expires jan 14 2027 09:00",
		"  GPT-5.3-Codex-Spark",
		"    5h  ━━━━━━━━━━━━━━━━━━━━━━━┷ 100%   5h 0m    20:10",
		"    7d  ━━━━━━━━━━━━━━━━━━━━┷━━─  96%   6d 2h    tue 17:10",
	}},
	{"work", []string{
		"work  used up until 15:51  codex · team · me@work.example · Solid      <1m old",
		"  5h    ───┴────────────────────   0%   41m      15:51",
		"  7d    ━━━━┷━━━━━━━━╾──────────  56%   1d 9h    fri 00:10",
		"  banked resets unknown",
	}},
	{"work2", []string{
		"work2  used up until sat 11:10  codex · team · me2@work.example …       3h old",
		"  5h    ━━━━━━━━━━━━━━━━━━━┷━───  88%   4h 2m    19:12",
		"  7d    ─────────┴──────────────   0%   2d 20h   sat 11:10",
		"  1 banked reset · expiry not read yet",
	}},
	{"claude-work", []string{
		"claude-work  claude · max · me@work.example · Solid                     4m old",
		"  7d    ━━━╾───────┴────────────  14%   3d 6h    sat 21:10",
		"  fable",
		"    7d  ━━━━━━╌╌╌╌╌┴╌───────────  55%   3d 6h    sat 21:10  28% usable",
	}},
	{"claude-work2", []string{
		"claude-work2  claude · max · me2@work.example · Solid                   2h old",
		"  5h    ━━━━━━━━┷━━─────────────  45%   1h 50m   17:00",
		"  7d    ━━━━━━━━━━━━━━━━━━━─┴───  79%   6d 1h    tue 16:10",
		"  fable",
		"    7d  ━━━━━━━━━━━━━━━━━━━━┷━──  91%   6d 1h    tue 16:10",
	}},
}

// plan, gate 1: "`shift-u` paints every account; each window is one row; all
// gauges share a column." (target, "quota view").
// red on baseline: shift-u prints one account in sentences under
// "usage   now   history".
func TestJourneyQuotaPaintsEveryAccount(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 60)
		h.press("U")
		page := readQuotaPage(h)
		head := []string{quotaTitle, "        ━ quota left ┴ time left        refills  at", ""}
		if len(page.lines) < len(head) || !slices.Equal(page.lines[:len(head)], head) {
			t.Fatalf("shift-u opens the quota view: want its title, the legend and a blank line\n%s\ngot:\n%s", strings.Join(head, "\n"), page)
		}
		previous := len(head) - 1
		check := func(name string, start int) {
			if start <= previous || page.lines[start-1] != "" {
				t.Errorf("every account in fleet order, a blank line between blocks: %s's block starts at line %d after line %d\n%s", name, start, previous, page)
			}
			previous = start
		}
		for _, want := range quotaWideBlocks {
			start, got := page.block(want.name)
			if !slices.Equal(got, want.lines) {
				t.Errorf("every account, each window one row: %s's block\nwant:\n%s\ngot:\n%s\npage:\n%s", want.name, strings.Join(want.lines, "\n"), strings.Join(got, "\n"), page)
			}
			check(want.name, start)
		}
		start, agy := page.block("agy")
		buckets := [][2]string{
			{"  claude-fable", "        ━━━━━───────────────────  20%   1d 2h    thu 17:10"},
			{"  gemini-3-flash", "        ━━━━━━━━━━━━━━━━━━━━━━━╾  99%   3h 0m    18:10"},
			{"  gemini-3-pro", "        ━━━━━━━━━━━━━━━─────────  62%   3h 0m    18:10"},
		}
		if len(agy) != 1+2*len(buckets) || agy[0] != "agy  antigravity · ultra · me@example.com                               9m old" {
			t.Errorf("every account: agy's block is its name line and a heading and row per bucket\n%s", strings.Join(agy, "\n"))
		}
		for _, bucket := range buckets {
			if at := slices.Index(agy, bucket[0]); at < 0 || at+1 >= len(agy) || agy[at+1] != bucket[1] {
				t.Errorf("each bucket is a quiet heading and one row: want %q then %q\n%s", bucket[0], bucket[1], strings.Join(agy, "\n"))
			}
		}
		check("agy", start)
		start, spare := page.block("spare")
		if !slices.Equal(spare, []string{"spare  unavailable"}) || start != len(page.lines)-1 {
			t.Errorf("every account: spare is last, `spare  unavailable` and nothing more\n%s", page)
		}
		check("spare", start)
		for _, line := range page.lines {
			if at := quotaGaugeColumn(line); at >= 0 && at != 8 {
				t.Errorf("all gauges on the page start in one column, 8 cells in at 115: %q starts at %d", line, at)
			}
		}
	})
}

// plan, rule 10: "the band's heads say `refill`. `┴ reset` becomes `┴ refill`
// and `reset` becomes `refill`".
// red on baseline: the heads read reset.
func TestJourneyBandHeadsReadRefill(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.press("u")
		for _, row := range h.frame() {
			if strings.Contains(row, "━ 7d    fable  ┴") {
				want := " usage                                  ━ 7d    fable  ┴ refill     5h  refill      banked  next expiry"
				if got := strings.TrimRight(row, " "); got != want {
					t.Errorf("rule 10: the band's two heads read refill, `┴ refill` taking a cell of the gap beside it\nwant %q\ngot  %q", want, got)
				}
				return
			}
		}
		t.Fatalf("u draws no band head:\n%s", strings.Join(h.frame(), "\n"))
	})
}

// plan, gate 1: "with a 23-cell body no line is over 23 cells and no row
// wraps"; target: "at 23 cells of text the quota row is `5h ━━━┷━───  62% 2h 13m`".
// red on baseline: the narrow body wraps sentences and draws no row.
func TestJourneyQuotaNarrowBody(t *testing.T) {
	rows := []string{
		"5h ━━━┷━───  62% 2h 13m", "7d ━╾───┴──  19% 5d 4h", "5h ━━━━━━━┷ 100% 5h 0m", "7d ━━━━━━┷╾  96% 6d 2h",
		"5h ─┴──────   0% 41m", "7d ━┷━━╾───  56% 1d 9h", "5h ━━━━━━┷─  88% 4h 2m", "7d ───┴────   0% 2d 20h",
		"7d ━──┴────  14% 3d 6h", "7d ━━╌┴╌───  55% 3d 6h", "5h ━━┷╾────  45% 1h 50m", "7d ━━━━━━┵─  79% 6d 1h",
		"7d ━━━━━━┷╾  91% 6d 1h", "   ━╾──────  20% 1d 2h", "   ━━━━━━━╾  99% 3h 0m", "   ━━━━━───  62% 3h 0m",
	}
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		check := func(where string) {
			page := readQuotaPage(h)
			for _, line := range page.lines {
				if cells := ansi.StringWidth(line); cells > 23 {
					t.Errorf("%s: with a 23-cell body no line is over 23 cells: %q is %d", where, line, cells)
				}
				if at := quotaGaugeColumn(line); at >= 0 && at != 3 {
					t.Errorf("%s: every gauge starts 3 cells in at 23: %q starts at %d", where, line, at)
				}
			}
			if page.index("5h ━━━┷━───  62% 2h 13m") < 0 {
				t.Errorf("%s: at 23 cells personal's 5h row reads `5h ━━━┷━───  62%% 2h 13m`\n%s", where, page)
			}
			for _, row := range rows {
				if page.index(row) < 0 {
					t.Errorf("%s: no row wraps at 23 cells: no line reads %q", where, row)
				}
			}
			if len(page.lines) < 4 || !slices.Equal(page.lines[:4], []string{quotaTitle, "   ━ quota left", "   ┴ time left", ""}) {
				t.Errorf("%s: at 23 cells the legend is two lines under the title\n%s", where, page)
			}
		}
		h.resize(28, 80)
		h.press("U")
		check("a 28-column window")
		h.press("esc")
		h.resize(120, 80)
		h.besideSession(true)
		h.press("U")
		check("beside a session")
	})
}

// plan, gate 1: "`↑↓` moves the cursor by account and the page follows it";
// page: "the painter gives the cursor's block or row the gold lip and the
// raise" and "`↑ n more` and `↓ n more` take the first and last body line";
// rule 1: "the cursor adds only what `enter` would act on", for claude "`›
// https://claude.ai/settings/usage`, broken after `claude.ai/` when it does not
// fit".
// red on baseline: ↑↓ scroll one account's sentences; there is no cursor.
func TestJourneyQuotaCursorFollows(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 80)
		h.press("U")
		quotaCursorOn(t, h, "personal")
		whole := len(readQuotaPage(h).lines)
		h.press("down")
		quotaCursorOn(t, h, "work")
		if _, personal := readQuotaPage(h).block("personal"); len(personal) != 7 || slices.ContainsFunc(personal, func(line string) bool { return strings.Contains(line, "›") }) {
			t.Errorf("rule 1: the cursor adds only what enter would act on; off the cursor personal shows no resets\n%s", strings.Join(personal, "\n"))
		}
		h.press("up")
		h.resize(120, 24)
		page := readQuotaPage(h)
		if want := fmt.Sprintf("↓ %d more", whole-(len(page.lines)-1)); len(page.lines) == 0 || page.lines[len(page.lines)-1] != want {
			t.Errorf("a short window: the last body line reads %q\n%s", want, page)
		} else if style := quotaStyle(h, page.rows[len(page.lines)-1], want); style != "quiet" {
			t.Errorf("`↓ n more` is quiet: %q", style)
		}
		h.press("down", "down", "down", "down", "down")
		quotaCursorOn(t, h, "agy")
		page = readQuotaPage(h)
		start, agy := page.block("agy")
		if len(agy) != 7 {
			t.Errorf("the page follows the cursor: agy's block is on screen whole\n%s", page)
		}
		// The plan leaves open whether the title, the legend and the blank line under them stay.
		up := slices.IndexFunc(page.lines, func(line string) bool { return quotaScrollMark.MatchString(line) && strings.HasPrefix(line, "↑") })
		if up < 0 || up > start || slices.ContainsFunc(page.lines[:max(0, up)], func(line string) bool {
			return line != quotaTitle && line != "        ━ quota left ┴ time left        refills  at" && line != ""
		}) {
			t.Errorf("a page scrolled past its top: `↑ n more` heads the body\n%s", page)
		} else {
			if style := quotaStyle(h, page.rows[up], page.lines[up]); style != "quiet" {
				t.Errorf("`↑ n more` is quiet: %q", style)
			}
			// Hidden above: the whole page's lines before the first shown below
			// the mark, less those kept above it.
			h.resize(120, 80)
			full := readQuotaPage(h).lines
			h.resize(120, 24)
			shown := page.lines[up+1:]
			if n := len(shown); quotaScrollMark.MatchString(shown[n-1]) {
				shown = shown[:n-1]
			}
			hidden := -1
			for k := range full {
				if slices.Equal(full[k:min(len(full), k+len(shown))], shown) {
					hidden = k - up
					break
				}
			}
			if page.lines[up] != fmt.Sprintf("↑ %d more", hidden) {
				t.Errorf("`↑ n more` counts the lines hidden above, %d here\nshown:\n%s\nwhole page:\n%s", hidden, page, strings.Join(full, "\n"))
			}
		}
		h.press("k")
		quotaCursorOn(t, h, "claude-work2")
		page = readQuotaPage(h)
		start, block := page.block("claude-work2")
		if n := len(block); n == 0 || block[n-1] != "  › https://claude.ai/settings/usage" {
			t.Errorf("the claude cursor's block ends with its settings address, `  › https://claude.ai/settings/usage`\n%s", page)
		} else if mark, address := quotaStyle(h, page.rows[start+n-1], "›"), quotaStyle(h, page.rows[start+n-1], "https://claude.ai/settings/usage"); mark != "gold" || address != "" {
			t.Errorf("the address's › is gold and the address ink: %q, %q", mark, address)
		}
		h.resize(28, 80)
		page = readQuotaPage(h)
		if _, block := page.block("claude-work2"); len(block) < 2 || !slices.Equal(block[len(block)-2:], []string{"› https://claude.ai/", "  settings/usage"}) {
			t.Errorf("at 23 cells the address breaks after claude.ai/\n%s", page)
		}
		h.resize(120, 24)
		h.press("j")
		quotaCursorOn(t, h, "agy")
	})
}

// plan, quota view: "`used up` in ink when an own window is at 0% with a
// refill ahead, plus ` until <clock>` when wide" and "an hour or more: `3h
// old`, muted italic, every width"; states: "reading an hour old: gauge and
// percent quiet, values kept".
// red on baseline: no name line, no `used up`, ages per sentence.
func TestJourneyQuotaUsedUpAndStale(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 60)
		h.press("U")
		page := readQuotaPage(h)
		at, work := page.block("work")
		if len(work) == 0 || work[0] != "work  used up until 15:51  codex · team · me@work.example · Solid      <1m old" {
			t.Fatalf("a 0%% own window with a refill ahead: work's name line reads `used up until 15:51`\n%s", page)
		}
		for _, sub := range []string{"used up", "15:51"} {
			if style := quotaStyle(h, page.rows[at], sub); style != "" {
				t.Errorf("`used up` and its clock are ink: %q is %q", sub, style)
			}
		}
		if style := quotaStyle(h, page.rows[at], "<1m old"); style != "quiet" {
			t.Errorf("an age under an hour is quiet: %q", style)
		}
		at, work2 := page.block("work2")
		if len(work2) < 3 || work2[0] != "work2  used up until sat 11:10  codex · team · me2@work.example …       3h old" {
			t.Fatalf("a stale account states its age: work2's name line\n%s", page)
		}
		if style := quotaStyle(h, page.rows[at], "3h old"); style != "muted,italic" {
			t.Errorf("an age of an hour or more is muted italic: %q", style)
		}
		for i, parts := range [][2]string{{"━━━━━━━━━━━━━━━━━━━┷━───", "88%"}, {"─────────┴──────────────", "0%"}} {
			for _, part := range parts {
				if style := quotaStyle(h, page.rows[at+1+i], part); style != "quiet" {
					t.Errorf("a reading an hour old draws its gauge and percent quiet: %q on %q is %q", part, work2[1+i], style)
				}
			}
		}
		h.resize(28, 80)
		page = readQuotaPage(h)
		for _, want := range [][2]string{{"work", "work  used up  codex …"}, {"work2", "work2  used up   3h old"}, {"claude-work2", "claude-work2     2h old"}} {
			if _, block := page.block(want[0]); len(block) == 0 || block[0] != want[1] {
				t.Errorf("at 23 cells %s's name line reads %q\n%s", want[0], want[1], page)
			}
		}
		if _, personal := page.block("personal"); slices.ContainsFunc(personal, func(line string) bool { return strings.Contains(line, "old") }) {
			t.Errorf("at 23 cells an age under an hour is dropped\n%s", strings.Join(personal, "\n"))
		}
	})
}

// plan, quota view: "fable left > 2 × week left | `usable = 2 × week left`;
// the note" and "fable only: cells between `usable` and `left` draw `╌` quiet".
// red on baseline: the fable allowance is a sentence with no usable note.
func TestJourneyQuotaFableUsable(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 60)
		h.press("U")
		page := readQuotaPage(h)
		row := page.index("    7d  ━━━━━━╌╌╌╌╌┴╌───────────  55%   3d 6h    sat 21:10  28% usable")
		if row < 0 {
			t.Fatalf("fable above twice the week: claude-work's fable row draws the dashed cells and `28%% usable`\n%s", page)
		}
		for _, want := range [][2]string{{"╌╌╌╌╌", "quiet"}, {"28%", ""}, {"usable", "quiet"}, {"fable", "quiet"}} {
			y := page.rows[row]
			if want[0] == "fable" {
				y = page.rows[row-1]
			}
			if style := quotaStyle(h, y, want[0]); style != want[1] {
				t.Errorf("the fable row's roles: %q is %q, want %q", want[0], style, want[1])
			}
		}
		if _, other := page.block("claude-work2"); slices.ContainsFunc(other, func(line string) bool { return strings.ContainsAny(line, "╌") || strings.Contains(line, "usable") }) {
			t.Errorf("fable within twice the week draws no usable note and no dashed cell\n%s", strings.Join(other, "\n"))
		}
		h.resize(28, 80)
		page = readQuotaPage(h)
		if at := page.index("7d ━━╌┴╌───  55% 3d 6h"); at < 0 || at+1 >= len(page.lines) || page.lines[at+1] != "             28% usable" {
			t.Errorf("at 23 cells the usable note takes its own line, its percent under the row's\n%s", page)
		}
	})
}

// plan, quota view states: "provider reports none pending (claude `Reset` with
// no time) | blank refill cells", "refill unknown | `—`", "refill passed |
// countdown reads its age (`12m ago`), no stem, row quiet"; projection: "a
// window with a `Reset` and no amount is kept".
// red on baseline: claude windows are sentences ("refill cleared").
func TestJourneyQuotaClaudeRefillStates(t *testing.T) {
	world := usageDefaultWorld()
	minutes := func(n int) time.Time { return usageNow.Add(time.Duration(n) * time.Minute) }
	saturday := time.Date(2026, 12, 12, 21, 10, 0, 0, time.UTC)
	claude := func(key string, reading api.QuotaClaudeView) api.QuotaProfileView {
		return api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: key, Provider: "Claude"}, State: api.QuotaReady,
			AccountLabel: "me@work.example", WorkspaceLabel: "Solid", Plan: "max", ClaudeUsage: &reading}
	}
	used := &api.ClaudeAmount{UsedPercent: 38, FetchedAt: minutes(-2)}
	world.Profiles = []api.QuotaProfileView{world.Profiles[1],
		claude("claude-cleared", api.QuotaClaudeView{
			FiveHour: api.ClaudeWindow{Usage: used, Reset: &api.ClaudeReset{FetchedAt: minutes(-2)}},
			SevenDay: api.ClaudeWindow{Reset: &api.ClaudeReset{ResetsAt: &saturday, FetchedAt: minutes(-2)}}}),
		claude("claude-unknown", api.QuotaClaudeView{FiveHour: api.ClaudeWindow{Usage: used}}),
		claude("claude-passed", api.QuotaClaudeView{FiveHour: api.ClaudeWindow{Usage: used, Reset: &api.ClaudeReset{ResetsAt: new(minutes(-12)), FetchedAt: minutes(-2)}}}),
	}
	usageJourney(t, world, func(h *usageHarness) {
		t := h.t
		h.press("U")
		page := readQuotaPage(h)
		for _, want := range []struct{ name, row, why string }{
			{"claude-cleared", "  5h    ━━━━━━━━━━━━━━━─────────  62%", "a claude cleared refill leaves the refill cells blank"},
			{"claude-cleared", "  7d               ┴                —   3d 6h    sat 21:10", "a refill with no amount keeps its row: blank track, its stem, `—`"},
			{"claude-unknown", "  5h    ━━━━━━━━━━━━━━━─────────  62%   —", "an unknown refill reads `—`"},
			{"claude-passed", "  5h    ━━━━━━━━━━━━━━━─────────  62%   12m ago", "a passed refill reads its age and has no stem"},
		} {
			if _, block := page.block(want.name); !slices.Contains(block, want.row) {
				t.Errorf("%s: %s's block lacks %q\n%s", want.why, want.name, want.row, page)
			}
		}
		if at := page.index("  5h    ━━━━━━━━━━━━━━━─────────  62%   12m ago"); at >= 0 {
			for _, sub := range []string{"━━━━━━━━━━━━━━━─────────", "62%", "12m ago"} {
				if style := quotaStyle(h, page.rows[at], sub); style != "quiet" {
					t.Errorf("a passed refill draws its row quiet: %q is %q", sub, style)
				}
			}
		}
		h.resize(28, 60)
		page = readQuotaPage(h)
		for _, want := range [][2]string{{"claude-cleared", "5h ━━━━━───  62%"}, {"claude-unknown", "5h ━━━━━───  62% —"}, {"claude-passed", "5h ━━━━━───  62% passed"}} {
			if _, block := page.block(want[0]); !slices.Contains(block, want[1]) {
				t.Errorf("at 23 cells %s's 5h row reads %q\n%s", want[0], want[1], page)
			}
		}
		if _, block := page.block("claude-cleared"); !slices.Contains(block, "7d    ┴        — 3d 6h") {
			t.Errorf("at 23 cells a refill with no amount reads `7d    ┴        — 3d 6h`\n%s", page)
		}
	})
}

// plan, quota view: "**banked line** (codex, ready): none at a count of 0 ·
// `banked resets unknown` without a count · else `2 banked resets · next
// expires dec 30`, or `· no expiry`, or `· expiry not read yet` (not known, or
// passed). the count is ink. ` · 3h old` when the count's stale age differs
// from the account's."; content note 7: its age is the older of the count's
// and, while an expiry is shown, the expiry's. Every reading but the stale
// one is as old as the account's windows.
// red on baseline: the band's banked column and the sentence screen say
// "banked resets: 2 · 3m old".
func TestJourneyQuotaBankedLine(t *testing.T) {
	world := usageDefaultWorld()
	december30, january14, passed := time.Date(2026, 12, 30, 15, 10, 0, 0, time.UTC), time.Date(2027, 1, 14, 9, 0, 0, 0, time.UTC), usageNow.Add(-10*time.Minute)
	read := usageNow.Add(-2 * time.Minute)
	codex := func(key string, count *int, known bool, next *time.Time) api.QuotaProfileView {
		return api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: key, Provider: "Codex"}, State: api.QuotaReady,
			AccountLabel: key + "@example.com", Plan: "pro", WindowsAt: read,
			FiveHour:    &api.QuotaWindow{UsedPercent: 38, ResetsAt: new(time.Date(2026, 12, 9, 17, 23, 0, 0, time.UTC))},
			BankedCount: count, CountAt: read, ExpiryKnown: known, NextExpiry: next, ExpiryAt: read}
	}
	staleCount, staleExpiry := codex("stale", new(2), true, &december30), codex("stale-expiry", new(2), true, &december30)
	staleCount.CountAt, staleExpiry.ExpiryAt = usageNow.Add(-3*time.Hour), usageNow.Add(-3*time.Hour)
	world.Profiles = []api.QuotaProfileView{
		codex("zero", new(0), true, nil),
		codex("unknown", nil, false, nil),
		codex("two", new(2), true, &december30),
		codex("one", new(1), true, &december30),
		codex("forever", new(2), true, nil),
		codex("unread", new(1), false, nil),
		codex("passed", new(1), true, &passed),
		staleCount,
		staleExpiry,
		codex("nextyear", new(2), true, &january14),
	}
	banked := []struct {
		name, wide string
		narrow     []string
	}{
		{"unknown", "  banked resets unknown", []string{"banked resets unknown"}},
		{"two", "  2 banked resets · next expires dec 30", []string{"2 banked resets", "next expires dec 30"}},
		{"one", "  1 banked reset · next expires dec 30", []string{"1 banked reset", "next expires dec 30"}},
		{"forever", "  2 banked resets · no expiry", []string{"2 banked resets", "no expiry"}},
		{"unread", "  1 banked reset · expiry not read yet", []string{"1 banked reset", "expiry not read yet"}},
		{"passed", "  1 banked reset · expiry not read yet", []string{"1 banked reset", "expiry not read yet"}},
		{"stale", "  2 banked resets · next expires dec 30 · 3h old", []string{"2 banked resets", "next expires dec 30", "3h old"}},
		{"stale-expiry", "  2 banked resets · next expires dec 30 · 3h old", []string{"2 banked resets", "next expires dec 30", "3h old"}},
		{"nextyear", "  2 banked resets · next expires jan 14 2027", []string{"2 banked resets", "next expires", "jan 14 2027"}},
	}
	usageJourney(t, world, func(h *usageHarness) {
		t := h.t
		h.resize(120, 60)
		h.press("U")
		page := readQuotaPage(h)
		if _, zero := page.block("zero"); len(zero) != 2 || slices.ContainsFunc(zero, func(line string) bool { return strings.Contains(line, "banked") }) {
			t.Errorf("a count of 0 draws no banked line: zero's block is %q\n%s", zero, page)
		}
		for _, want := range banked {
			start, block := page.block(want.name)
			if len(block) != 3 || block[2] != want.wide {
				t.Errorf("%s's banked line reads %q after its row\n%s", want.name, want.wide, page)
				continue
			}
			y := page.rows[start+2]
			switch want.name {
			case "unknown":
				if style := quotaStyle(h, y, "banked resets unknown"); style != "quiet" {
					t.Errorf("`banked resets unknown` is quiet: %q", style)
				}
			case "two":
				if count, rest := quotaStyle(h, y, "2 "), quotaStyle(h, y, "banked resets · next expires dec 30"); count != "" || rest != "quiet" {
					t.Errorf("the banked count is ink and the rest quiet: %q, %q", count, rest)
				}
			case "stale", "stale-expiry":
				if style := quotaStyle(h, y, "3h old"); style != "muted,italic" {
					t.Errorf("%s: the banked line's own age is muted italic: %q", want.name, style)
				}
			}
		}
		h.resize(28, 90)
		page = readQuotaPage(h)
		for _, want := range banked {
			if _, block := page.block(want.name); len(block) < 2+len(want.narrow) || !slices.Equal(block[2:], want.narrow) {
				t.Errorf("at 23 cells %s's banked line breaks between parts: want %q\n%s", want.name, want.narrow, strings.Join(block, "\n"))
			}
		}
	})
}

// plan, gate 1: "the cursor's codex account lists its resets in the block;
// `tab` moves the mark; `enter` asks; `y` sends exactly the marked grant."
// red on baseline: resets are sentences ("[weekly limit reset] · expires
// 2026-12-30 15:10:00 +00:00 UTC") outside any block.
func TestJourneyQuotaResetsMarkAndRedeem(t *testing.T) {
	world := usageDefaultWorld()
	route := world.Preparations["personal"].Route
	usageJourney(t, world, func(h *usageHarness) {
		t := h.t
		h.resize(120, 60)
		h.press("U")
		page := readQuotaPage(h)
		start, block := page.block("personal")
		marked := []string{"  2 banked resets · next expires dec 30",
			"  › weekly limit reset · resets your weekly usage now · expires dec 30 15:10",
			"    5-hour limit reset · expires jan 14 2027 09:00"}
		at := slices.Index(block, marked[0])
		if at < 0 || !slices.Equal(block[at:min(len(block), at+3)], marked) {
			t.Fatalf("the cursor's codex block lists its resets under the banked line, the first marked\nwant:\n%s\ngot:\n%s", strings.Join(marked, "\n"), page)
		}
		if style := quotaStyle(h, page.rows[start+at+1], "›"); style != "gold" {
			t.Errorf("the mark › is gold: %q", style)
		}
		h.press("tab")
		_, block = readQuotaPage(h).block("personal")
		moved := []string{marked[0], "    weekly limit reset · expires dec 30 15:10",
			"  › 5-hour limit reset · resets your 5-hour usage now · expires jan 14 2027 09:00"}
		if !slices.Equal(block[at:min(len(block), at+3)], moved) {
			t.Fatalf("tab moves the mark to the next reset\nwant:\n%s\ngot:\n%s", strings.Join(moved, "\n"), strings.Join(block, "\n"))
		}
		h.press("enter")
		if status, keys := h.status(), h.keys(); status != "use this reset for me@example.com · Personal · pro? [y/n]" || keys != "n cancel  y use reset" {
			t.Fatalf("enter asks in the status row: status %q, keys %q", status, keys)
		}
		h.press("y")
		redeems := quotaRedeems(h)
		if len(redeems) != 1 || redeems[0].Machine != "desktop" || redeems[0].Path != api.QuotaProfilesPath+"/personal/redeem" {
			t.Fatalf("y sends one redeem to desktop: %+v", redeems)
		}
		var body api.QuotaRedeem
		if err := json.Unmarshal(redeems[0].Body, &body); err != nil || !body.Grant.Equal(route.Grants[1]) || body.AccountScope != route.AccountScope ||
			body.Seat != route.Seat || body.Count == nil || *body.Count != route.Count || body.Order.Compare(route.Order) != 0 {
			t.Errorf("y sends exactly the marked grant (5-hour) on the shown route: %s (%v)", redeems[0].Body, err)
		}
		if status := h.status(); status != "reset confirmed · me@example.com · Personal · pro" {
			t.Errorf("the receipt: status %q", status)
		}
	})
}

// plan, state: "once a minute, or at a grant's expiry, the offer is read
// again in place: the held offer stays shown and spendable until the reply
// replaces it"; rule 7. a question keeps the offer it asked about.
func TestJourneyQuotaRereadKeepsOffer(t *testing.T) {
	world := usageDefaultWorld()
	route := world.Preparations["personal"].Route
	usageJourney(t, world, func(h *usageHarness) {
		t := h.t
		h.resize(120, 60)
		h.press("U", "tab")
		h.advance(61 * time.Second)
		h.hold("macbook", "prepare")
		h.press("ctrl+r")
		_, block := readQuotaPage(h).block("personal")
		marked := "  › 5-hour limit reset · resets your 5-hour usage now · expires jan 14 2027 09:00"
		if !slices.Contains(block, marked) || !strings.HasPrefix(h.keys(), "enter use a banked reset…") {
			t.Fatalf("while the offer is read again its resets, the mark and enter stay: keys %q\n%s", h.keys(), strings.Join(block, "\n"))
		}
		h.press("enter")
		if status := h.status(); status != "use this reset for me@example.com · Personal · pro? [y/n]" {
			t.Fatalf("enter asks about the held offer: status %q", status)
		}
		h.release("macbook", "prepare")
		h.press("y")
		redeems := quotaRedeems(h)
		var body api.QuotaRedeem
		if len(redeems) != 1 || json.Unmarshal(redeems[0].Body, &body) != nil || !body.Grant.Equal(route.Grants[1]) || body.Order.Compare(route.Order) != 0 {
			t.Fatalf("y spends the reset the question named, whatever the later reply held: %+v", redeems)
		}
	})
}

// plan, gate 1: "a marked reset that expires hands the mark to the next;
// `enter` still acts."; resets: "the chosen reset is the one last marked
// while it stays selectable, else the first selectable".
// red on baseline: no reset is listed in a block.
func TestJourneyQuotaMarkedResetExpires(t *testing.T) {
	world := usageDefaultWorld()
	soon := usageNow.Add(2 * time.Minute)
	preparation := world.Preparations["personal"]
	route := *preparation.Route
	route.Grants = []api.QuotaGrant{
		{ID: "grant-soon", Type: "weekly_limit_reset", Title: "weekly limit reset", Description: "resets your weekly usage now", ExpiresAt: &soon},
		route.Grants[1],
	}
	preparation.Route = &route
	world.Preparations["personal"] = preparation
	world.Profiles[0].NextExpiry = &soon
	usageJourney(t, world, func(h *usageHarness) {
		t := h.t
		h.resize(120, 60)
		h.press("U")
		_, block := readQuotaPage(h).block("personal")
		if !slices.ContainsFunc(block, func(line string) bool {
			return strings.HasPrefix(line, "  › weekly limit reset · resets your weekly usage now · expires ")
		}) {
			t.Fatalf("the cursor's block marks the first reset, the one expiring at 15:12\n%s", strings.Join(block, "\n"))
		}
		h.advance(3 * time.Minute)
		h.resize(120, 60)
		_, block = readQuotaPage(h).block("personal")
		if !slices.Contains(block, "  › 5-hour limit reset · resets your 5-hour usage now · expires jan 14 2027 09:00") ||
			slices.ContainsFunc(block, func(line string) bool { return strings.Contains(line, "weekly limit reset") }) {
			t.Fatalf("an expired marked reset leaves the list and hands the mark to the next\n%s", strings.Join(block, "\n"))
		}
		h.press("enter")
		if status := h.status(); status != "use this reset for me@example.com · Personal · pro? [y/n]" {
			t.Fatalf("enter still asks after the mark moved: status %q", status)
		}
		h.press("y")
		redeems := quotaRedeems(h)
		var body api.QuotaRedeem
		if len(redeems) != 1 || json.Unmarshal(redeems[0].Body, &body) != nil || !body.Grant.Equal(route.Grants[1]) {
			t.Errorf("y sends the grant the mark moved to: %+v", redeems)
		}
	})
}

// plan, quota view resets: "reading | `› reading reset details…` quiet",
// "ready | ... missing words read `banked reset`, `coverage unavailable`, `no
// expiry`" and "none selectable, or failed | `reset details unavailable`
// quiet; the status issue as now"; content: the keys rows with one reset and
// with reset details unavailable.
// red on baseline: no reset line sits in an account's block.
func TestJourneyQuotaResetOffer(t *testing.T) {
	world := usageDefaultWorld()
	world.Preparations["personal"].Route.Grants = []api.QuotaGrant{{ID: "grant-bare", Type: "weekly_limit_reset"}}
	usageJourney(t, world, func(h *usageHarness) {
		t := h.t
		check := func(name, wide, sub, role string, narrow ...string) {
			page := readQuotaPage(h)
			start, block := page.block(name)
			if at := slices.Index(block, wide); at < 0 {
				t.Errorf("%s's block reads %q\n%s", name, wide, page)
			} else if style := quotaStyle(h, page.rows[start+at], sub); style != role {
				t.Errorf("%q is %q, want %q", sub, style, role)
			}
			h.resize(28, 80)
			page = readQuotaPage(h)
			_, block = page.block(name)
			if at := slices.Index(block, narrow[0]); at < 0 || !slices.Equal(block[at:min(len(block), at+len(narrow))], narrow) {
				t.Errorf("at 23 cells %s's block reads %q\n%s", name, narrow, page)
			}
			h.resize(120, 60)
		}
		h.resize(120, 60)
		h.hold("macbook", "prepare")
		h.press("U")
		check("personal", "  › reading reset details…", "reading reset details…", "quiet", "› reading reset", "  details…")
		h.release("macbook", "prepare")
		check("personal", "  › banked reset · coverage unavailable · no expiry", "banked reset", "", "› banked reset", "  coverage unavailable", "  no expiry")
		if keys := h.keys(); keys != "enter use a banked reset…  ←→ step view  ↑↓ jk account  ctrl-r refresh  ? keys  esc close" {
			t.Errorf("quota, codex, one reset: no tab hint: %q", keys)
		}
		h.fail("macbook", "prepare", http.StatusServiceUnavailable)
		h.press("down", "down")
		check("work2", "  reset details unavailable", "reset details unavailable", "quiet", "reset details", "unavailable")
		if status, keys := h.status(), h.keys(); status != "error · reset details unavailable" ||
			keys != "←→ step view  ↑↓ jk account  ctrl-r refresh  ? keys  esc close  f2 issues" {
			t.Errorf("failed reset details raise their status issue: status %q, keys %q", status, keys)
		}
	})
}

// content: "quota, one account, nothing to enter | `←→ step view  ctrl-r
// refresh  ? keys  esc close`".
// red on baseline: the keys row reads `h history  ↑↓ scroll  ctrl-r refresh
// esc back  ←→ profile`.
func TestJourneyQuotaOneAccountKeys(t *testing.T) {
	world := usageDefaultWorld()
	world.Profiles = world.Profiles[5:6]
	usageJourney(t, world, func(h *usageHarness) {
		h.press("U")
		if keys := h.keys(); keys != "←→ step view  ctrl-r refresh  ? keys  esc close" {
			h.t.Errorf("one account with nothing to enter: no ↑↓ and no enter hint: %q", keys)
		}
	})
}

// plan, quota view facts: "one `quotaDemand` per codex account not in
// conflict ... handed to `refreshUsage` as `bankedReads`. each costs the host
// one prepare per read" and "the cursor's codex account is also prepared".
// red on baseline: under shift-u the band is not drawn and no read asks detail.
func TestJourneyQuotaDemandsExpiryDetail(t *testing.T) {
	world := usageDefaultWorld()
	conflict := api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: "work3", Provider: "Codex"}, State: api.QuotaAccountConflict}
	world.Profiles = slices.Insert(world.Profiles, 3, conflict)
	usageJourney(t, world, func(h *usageHarness) {
		t := h.t
		h.resize(120, 60)
		h.press("U")
		reads := quotaDetailReads(h)
		if len(reads) == 0 {
			t.Fatalf("shift-u reads the quota profiles")
		}
		want := []string{"personal", "spare", "work", "work2"}
		if last := slices.Sorted(slices.Values(reads[len(reads)-1])); !slices.Equal(last, want) {
			t.Errorf("with the page open, expiry detail is requested for every codex account not in conflict: the last profiles read asks %q, want %q (reads %q)", last, want, reads)
		}
		prepares := 0
		for _, r := range h.requests() {
			if strings.HasSuffix(r.Path, "/prepare") {
				prepares++
				if r.Path != api.QuotaProfilesPath+"/personal/prepare" {
					t.Errorf("only the cursor's codex account is prepared: %s", r.Path)
				}
			}
		}
		if prepares != 1 {
			t.Errorf("the cursor's codex account is prepared once: %d prepares", prepares)
		}
	})
}

// plan, gate 1: "`←→` steps views and is refused while asking; `shift-u`
// again opens on quota; spend kept its range and did not read twice."
// red on baseline: ←→ move between profiles; the views are `now` and `history`.
func TestJourneyUsageViewsStep(t *testing.T) {
	spendTitle := "usage   quota   ‹spend›                                            as of 15:10"
	// pr 2 draws today's spend body under the new title, whose first line names
	// the range this way; pr 3's range line reads "24h  dec 8 15:10 – dec 9 15:10".
	day := "24h · all providers · all accounts"
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		title := func() string {
			page := readQuotaPage(h)
			if len(page.lines) == 0 {
				return ""
			}
			return page.lines[0]
		}
		h.resize(120, 60)
		h.press("U")
		if got := title(); got != quotaTitle {
			t.Fatalf("shift-u opens quota: title %q", got)
		}
		h.press("enter", "right", "left")
		if got, status := title(), h.status(); got != quotaTitle || len(quotaHistoryReads(h)) != 0 || !strings.HasPrefix(status, "use this reset for") {
			t.Errorf("←→ are refused while a reset is asked: title %q, status %q, history reads %q", got, status, quotaHistoryReads(h))
		}
		h.press("n", "right")
		if got := title(); got != spendTitle {
			t.Errorf("→ steps to spend: title %q", got)
		}
		thirty := []string{"desktop 30", "dev-server 30", "macbook 30"}
		if reads := quotaHistoryReads(h); !slices.Equal(reads, thirty) {
			t.Errorf("spend reads each machine when first entered: %q", reads)
		}
		h.press("1")
		one := []string{"desktop 1", "dev-server 1", "macbook 1"}
		h.press("left")
		if got := title(); got != quotaTitle {
			t.Errorf("← steps back to quota: title %q", got)
		}
		h.press("right")
		if page := readQuotaPage(h); len(page.lines) < 2 || page.lines[1] != day {
			t.Errorf("stepping keeps spend's range: want %q\n%s", day, page)
		}
		if reads := quotaHistoryReads(h); !slices.Equal(reads, slices.Sorted(slices.Values(slices.Concat(thirty, one)))) {
			t.Errorf("stepping between views does not read again: %q", reads)
		}
		h.press("esc", "U")
		if got := title(); got != quotaTitle {
			t.Errorf("shift-u opens on quota every time: title %q", got)
		}
		h.press("right")
		if page := readQuotaPage(h); len(page.lines) < 2 || page.lines[1] != day {
			t.Errorf("spend keeps its range while the browser runs: want %q\n%s", day, page)
		}
		if reads := quotaHistoryReads(h); !slices.Equal(reads, slices.Sorted(slices.Values(slices.Concat(thirty, one, one)))) {
			t.Errorf("spend reads once when first entered after shift-u: %q", reads)
		}
	})
}

// plan, page: "`?` swaps the body for the view's keys, one per line,
// generated from the view's key table" and "a hint appears only while its key
// acts. `enter` leads the row."; content: the keys row and `?` lists.
// red on baseline: the keys row leads with `h history`; `?` is not a key.
func TestJourneyUsageKeysAndHints(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.resize(120, 60)
		h.press("U")
		if keys := h.keys(); keys != "enter use a banked reset…  tab next banked reset  ←→ step view  ↑↓ jk account  ctrl-r refresh  ? keys  esc close" {
			t.Errorf("quota, codex, two resets: enter leads the keys row, each hint while its key acts: %q", keys)
		}
		h.press("?")
		list := []string{quotaTitle, "", "enter use a banked reset…", "tab next banked reset", "←→ step view", "↑↓ jk account", "pgup pgdown scroll", "ctrl-r refresh"}
		if page := readQuotaPage(h); !slices.Equal(page.lines, list) || h.keys() != "esc back" {
			t.Errorf("? swaps the body for the view's keys, one per line, under the title; keys %q\nwant:\n%s\ngot:\n%s", h.keys(), strings.Join(list, "\n"), page)
		}
		h.press("?")
		if page := readQuotaPage(h); len(page.lines) < 2 || page.lines[1] != "        ━ quota left ┴ time left        refills  at" {
			t.Errorf("? again returns to the view\n%s", page)
		}
		h.press("down")
		if keys := h.keys(); keys != "←→ step view  ↑↓ jk account  ctrl-r refresh  ? keys  esc close" {
			t.Errorf("quota, nothing to enter: no enter or tab hint: %q", keys)
		}
		h.press("down", "down")
		if keys := h.keys(); keys != "enter open claude usage settings  ←→ step view  ↑↓ jk account  ctrl-r refresh  ? keys  esc close" {
			t.Errorf("quota, claude cursor: %q", keys)
		}
		h.press("?")
		list = []string{quotaTitle, "", "enter open claude usage settings", "←→ step view", "↑↓ jk account", "pgup pgdown scroll", "ctrl-r refresh"}
		if page := readQuotaPage(h); !slices.Equal(page.lines, list) {
			t.Errorf("the claude cursor's keys\nwant:\n%s\ngot:\n%s", strings.Join(list, "\n"), page)
		}
		h.press("esc")
		if page := readQuotaPage(h); len(page.lines) < 2 || page.lines[0] != quotaTitle || page.lines[1] == "" {
			t.Errorf("esc leaves the keys for the view, not the page\n%s", page)
		}
		h.press("up", "up", "up")
		h.resize(28, 60)
		if keys := h.keys(); keys != "? keys  esc close" {
			t.Errorf("a 28-column window keeps ? and esc: %q", keys)
		}
		h.press("?")
		list = []string{quotaTitle, "", "enter use a banked", "      reset…", "tab next banked reset", "←→ step view", "↑↓ jk account", "pgup pgdown scroll", "ctrl-r refresh"}
		if page := readQuotaPage(h); !slices.Equal(page.lines, list) {
			t.Errorf("at 23 cells a key's label wraps under itself\nwant:\n%s\ngot:\n%s", strings.Join(list, "\n"), page)
		}
	})
}

// plan, quota view states: "no accounts declared | `no quota profiles`",
// "nothing read yet | title only; rows arrive with the first read"; name
// line: "a profile that is not ready prints `unavailable` or `account
// conflict` ... in place of identity and has no rows".
// red on baseline: the screen is titled "usage   now   history".
func TestJourneyQuotaEmptyStates(t *testing.T) {
	t.Run("nothing read yet", func(t *testing.T) {
		usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
			t := h.t
			h.hold("macbook", "profiles")
			h.press("U")
			if page := readQuotaPage(h); !slices.Equal(page.lines, []string{quotaTitle}) {
				t.Errorf("nothing read yet: the page is its title only\n%s", page)
			}
			h.release("macbook", "profiles")
			if _, block := readQuotaPage(h).block("personal"); len(block) == 0 {
				t.Errorf("rows arrive with the first read\n%s", readQuotaPage(h))
			}
		})
	})
	t.Run("no declared accounts", func(t *testing.T) {
		world := usageDefaultWorld()
		world.Profiles, world.Preparations = nil, nil
		usageJourney(t, world, func(h *usageHarness) {
			t := h.t
			h.press("U")
			page := readQuotaPage(h)
			at := page.index("no quota profiles")
			if len(page.lines) == 0 || page.lines[0] != quotaTitle || at < 0 {
				t.Fatalf("no declared accounts: the page reads `no quota profiles` under its title\n%s", page)
			}
			if style := quotaStyle(h, page.rows[at], "no quota profiles"); style != "muted,italic" {
				t.Errorf("`no quota profiles` is muted italic: %q", style)
			}
		})
	})
	t.Run("not ready", func(t *testing.T) {
		world := usageDefaultWorld()
		conflict := api.QuotaProfileView{QuotaProfile: api.QuotaProfile{Key: "work3", Provider: "Codex"}, State: api.QuotaAccountConflict}
		world.Profiles = slices.Insert(world.Profiles, 3, conflict)
		usageJourney(t, world, func(h *usageHarness) {
			t := h.t
			h.resize(120, 70)
			h.press("U")
			page := readQuotaPage(h)
			if len(page.lines) == 0 || page.lines[0] != quotaTitle {
				t.Fatalf("a profile that is not ready keeps its line on the quota page\n%s", page)
			}
			for _, account := range [][2]string{{"work3", "account conflict"}, {"spare", "unavailable"}} {
				name, state := account[0], account[1]
				start, block := page.block(name)
				if !slices.Equal(block, []string{name + "  " + state}) {
					t.Errorf("%s reads `%s  %s` and has no windows\n%s", name, name, state, page)
					continue
				}
				if style := quotaStyle(h, page.rows[start], state); style != "muted,italic" {
					t.Errorf("the state is muted italic: %q", style)
				}
			}
		})
	})
}

// plan, rule 9: "unchanged, byte for byte: the `u` band but for its two
// heads"; gate 3: "the `u` band below its head row, and its reveal".
// The rows below the head, styled, as the baseline paints them at the
// reveal's first frame, at its fifth, and after it.
func TestJourneyUsageBandBelowHeadAndReveal(t *testing.T) {
	frames := [][]string{{
		" personal     ━━━━╾⟦quiet|╍╍╍╍╍╍╍╍╍╍╍╍⟧┴⟦quiet|╍╍╍╍╍⟧⟦gold|◕⟧   19%           ⟦quiet|5d 4h  ⟧     62%  ⟦quiet|2h 13m ⟧          2⟦quiet|  2026-12-30 ⟧",
		" work         ━━━━┷━━━━━━━━╾⟦quiet|╍╍╍╍╍╍╍╍╍⟧⟦gold|◕⟧   56%           ⟦quiet|1d 9h  ⟧      0%  41m    ⟦quiet|          ?  ?          ⟧",
		" ⟦quiet|work2        oldest sample 3h ago    ⟧ ⟦quiet|   0%⟧           ⟦quiet|2d 20h ⟧   ⟦quiet|  88%⟧  ⟦quiet|4h 2m  ⟧⟦quiet| 1 (3h old)  ?          ⟧",
		" claude-work  ━━━╾⟦quiet|╍╍╍╍╍╍╍⟧┴⟦quiet|╍╍╍╍╍╍╍╍╍╍╍⟧⟦gold|◕⟧   14%      55%  ⟦quiet|3d 6h  ⟧          ⟦quiet|       ⟧⟦quiet|                        ⟧",
		" claude-wor…  ⟦quiet|oldest sample 2h ago    ⟧   79%      91%  ⟦quiet|6d 1h  ⟧     45%  ⟦quiet|1h 50m ⟧⟦quiet|                        ⟧",
		" agy          ⟦quiet|—⟧                                                                ⟦quiet|                        ⟧",
		" spare        ⟦muted,italic|unavailable⟧                                                      ⟦quiet|          ?  ?          ⟧",
	}, {
		" personal     ━━━━╾⟦quiet|╍╍╍╍╍╍╍╍╍╍╍╍⟧┴⟦quiet|╍╍╍⟧⟦gold|●⟧⟦quiet|──⟧   19%           ⟦quiet|5d 3h  ⟧     62%  ⟦quiet|2h 12m ⟧          2⟦quiet|  2026-12-30 ⟧",
		" work         ━━━━┷━━━━━━━━╾⟦quiet|╍╍╍╍╍╍╍⟧⟦gold|●⟧⟦quiet|──⟧   56%           ⟦quiet|1d 8h  ⟧      0%  40m    ⟦quiet|          ?  ?          ⟧",
		" ⟦quiet|work2        oldest sample 3h ago    ⟧ ⟦quiet|   0%⟧           ⟦quiet|2d 19h ⟧   ⟦quiet|  88%⟧  ⟦quiet|4h 1m  ⟧⟦quiet| 1 (3h old)  ?          ⟧",
		" claude-work  ━━━╾⟦quiet|╍╍╍╍╍╍╍⟧┴⟦quiet|╍╍╍╍╍╍╍╍╍⟧⟦gold|●⟧⟦quiet|──⟧   14%      55%  ⟦quiet|3d 5h  ⟧          ⟦quiet|       ⟧⟦quiet|                        ⟧",
		" claude-wor…  ⟦quiet|oldest sample 2h ago    ⟧   79%      91%  ⟦quiet|6d 0h  ⟧     45%  ⟦quiet|1h 49m ⟧⟦quiet|                        ⟧",
		" agy          ⟦quiet|—⟧                                                                ⟦quiet|                        ⟧",
		" spare        ⟦muted,italic|unavailable⟧                                                      ⟦quiet|          ?  ?          ⟧",
	}, {
		" personal     ━━━━╾⟦quiet|────────────⟧┴⟦quiet|──────⟧   19%           ⟦quiet|5d 3h  ⟧     62%  ⟦quiet|2h 12m ⟧          2⟦quiet|  2026-12-30 ⟧",
		" work         ━━━━┷━━━━━━━━╾⟦quiet|──────────⟧   56%           ⟦quiet|1d 8h  ⟧      0%  40m    ⟦quiet|          ?  ?          ⟧",
		" ⟦quiet|work2        oldest sample 3h ago    ⟧ ⟦quiet|   0%⟧           ⟦quiet|2d 19h ⟧   ⟦quiet|  88%⟧  ⟦quiet|4h 1m  ⟧⟦quiet| 1 (3h old)  ?          ⟧",
		" claude-work  ━━━╾⟦quiet|───────⟧┴⟦quiet|────────────⟧   14%      55%  ⟦quiet|3d 5h  ⟧          ⟦quiet|       ⟧⟦quiet|                        ⟧",
		" claude-wor…  ⟦quiet|oldest sample 2h ago    ⟧   79%      91%  ⟦quiet|6d 0h  ⟧     45%  ⟦quiet|1h 49m ⟧⟦quiet|                        ⟧",
		" agy          ⟦quiet|—⟧                                                                ⟦quiet|                        ⟧",
		" spare        ⟦muted,italic|unavailable⟧                                                      ⟦quiet|          ?  ?          ⟧",
	}}
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.press("u")
		for i, step := range []time.Duration{0, 5 * time.Second / 15, 4 * time.Second} {
			h.advance(step)
			head := slices.IndexFunc(h.frame(), func(row string) bool { return strings.Contains(row, "━ 7d    fable  ┴") })
			if head < 0 {
				t.Fatalf("u draws no band head:\n%s", strings.Join(h.frame(), "\n"))
			}
			if got := h.styled()[head+1 : head+1+len(frames[i])]; !slices.Equal(got, frames[i]) {
				t.Errorf("the band below its head row is unchanged at reveal step %d\nwant:\n%s\ngot:\n%s", i, strings.Join(frames[i], "\n"), strings.Join(got, "\n"))
			}
		}
	})
}

// plan, rule 9: "unchanged, byte for byte: ... the summary line"; gate 3:
// "the summary line".
func TestJourneyUsageSummaryLine(t *testing.T) {
	world := usageDefaultWorld()
	world.Profiles = []api.QuotaProfileView{world.Profiles[0], world.Profiles[2], world.Profiles[3], world.Profiles[6]}
	usageJourney(t, world, func(h *usageHarness) {
		t := h.t
		h.press("u", "u")
		for _, want := range []struct {
			width int
			row   string
		}{
			{120, " 7d quota left  personal 19%  ⟦quiet|work2⟧ ⟦quiet|0% (3h old)⟧  claude-work 14%  spare ⟦quiet|—⟧ ⟦muted,italic|unavailable⟧"},
			{28, " ⟦quiet|7d quota · shift-u⟧"},
		} {
			h.resize(want.width, 50)
			at := slices.IndexFunc(h.frame(), func(row string) bool { return strings.HasPrefix(row, " 7d quota") })
			if at < 0 || h.styled()[at] != want.row {
				t.Errorf("the summary line is unchanged at %d columns\nwant %q\n%s", want.width, want.row, strings.Join(h.frame(), "\n"))
			}
		}
	})
}

// plan, rule 9: "unchanged, byte for byte: ... the conversation `/usage`
// report"; structure: "`ConversationUsageLines` ... moved, not edited".
func TestJourneyConversationUsageReport(t *testing.T) {
	world := usageDefaultWorld()
	minutes := func(n int) time.Time { return usageNow.Add(time.Duration(n) * time.Minute) }
	views := []api.QuotaProfileView{world.Profiles[0], world.Profiles[2], world.Profiles[3], world.Profiles[6],
		{QuotaProfile: api.QuotaProfile{Key: "odd", Provider: "Codex"}, State: api.QuotaReady,
			FiveHour: &api.QuotaWindow{UsedPercent: 12.5}, SevenDay: &api.QuotaWindow{UsedPercent: 140, ResetsAt: new(minutes(-12))}, WindowsAt: minutes(-90),
			Meters: []api.QuotaMeter{{Label: "codex", MeasuredAt: minutes(-1), Windows: []api.QuotaMeterWindow{
				{DurationMinutes: 300, UsedPercent: 12.5}, {DurationMinutes: 90, UsedPercent: 3, ResetsAt: new(minutes(50))}}}}},
		{QuotaProfile: api.QuotaProfile{Key: "claude odd", Provider: "Claude"}, State: api.QuotaReady, ClaudeUsage: &api.QuotaClaudeView{
			FiveHour:      api.ClaudeWindow{Usage: &api.ClaudeAmount{UsedPercent: 38, FetchedAt: minutes(-2)}, Reset: &api.ClaudeReset{FetchedAt: minutes(-2)}},
			SevenDay:      api.ClaudeWindow{Reset: &api.ClaudeReset{ResetsAt: new(minutes(-12)), FetchedAt: minutes(-3)}},
			FableSevenDay: api.ClaudeWindow{Usage: &api.ClaudeAmount{UsedPercent: 45, FetchedAt: minutes(-30 * 60)}}}},
		{QuotaProfile: api.QuotaProfile{Key: "claude none", Provider: "Claude"}, State: api.QuotaReady},
		{QuotaProfile: api.QuotaProfile{Key: "work3", Provider: "Codex"}, State: api.QuotaAccountConflict},
	}
	for i := range views {
		views[i].Label = views[i].Key
	}
	want := [][]string{
		{"personal", "5h · 62% left · refills 2026-12-09 17:23:00 +00:00 UTC · in 2h 13m · 2m old", "7d · 19% left · refills 2026-12-14 19:10:00 +00:00 UTC · in 5d 4h · 2m old", "GPT-5.3-Codex-Spark 5h · 100% left · refills 2026-12-09 20:10:00 +00:00 UTC · in 5h 0m · 2m old", "GPT-5.3-Codex-Spark 7d · 96% left · refills 2026-12-15 17:10:00 +00:00 UTC · in 6d 2h · 2m old"},
		{"work2", "5h · 88% left · refills 2026-12-09 19:12:00 +00:00 UTC · in 4h 2m · 3h 0m old", "7d · 0% left · refills 2026-12-12 11:10:00 +00:00 UTC · in 2d 20h · 3h 0m old"},
		{"claude-work", "7d · 14% left · 4m old · refills 2026-12-12 21:10:00 +00:00 UTC · in 3d 6h · 4m old", "fable 7d · 55% left · 4m old · refills 2026-12-12 21:10:00 +00:00 UTC · in 3d 6h · 4m old"},
		{"spare", "allowance unavailable for this account"},
		{"odd", "5h · 88% left · refill time unavailable · 1h 30m old", "7d · 0% left · refill passed · 2026-12-09 14:58:00 +00:00 UTC · 1h 30m old", "5h · 88% left · refill time unavailable · 1m old", "90m · 97% left · refills 2026-12-09 16:00:00 +00:00 UTC · in 50m · 1m old"},
		{"claude odd", "5h · 62% left · 2m old · refill cleared · 2m old", "7d · amount unavailable · refill passed · 2026-12-09 14:58:00 +00:00 UTC · 3m old", "fable 7d · 55% left · 1d 6h old · refill time unavailable"},
		{"claude none", "allowance unavailable for this account"},
		{"work3", "allowance unavailable for this account"},
	}
	// Inside the journey the local zone is UTC, as the report's clock times assume.
	usageJourney(t, world, func(h *usageHarness) {
		t := h.t
		for i, view := range views {
			if got := ConversationUsageLines(view, usageNow); !slices.Equal(got, want[i]) {
				t.Errorf("the /usage report for %s is unchanged\nwant %q\ngot  %q", view.Key, want[i], got)
			}
		}
	})
}

// plan, quota view: "`enter` asks in the status row as now: `use this reset
// for <account>? [y/n]`" and "`y` runs `submitQuotaConfirmation`'s check and
// sends"; gate 3: "the reset question's words and its refusal after a
// changed offer". The count changes between enter and y in a read that does
// not contradict the offer (its count predates the order), so the question
// stays and y refuses.
func TestJourneyUsageResetQuestionBesideSession(t *testing.T) {
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.besideSession(true)
		h.press("U", "enter")
		question := "use this reset for me@example.com · Personal · pro? [y/n]"
		if status, keys := h.status(), h.keys(); status != question || keys != "n cancel  y use reset" {
			t.Fatalf("beside a session enter asks in the window-wide status row: status %q, keys %q", status, keys)
		}
		reads := len(quotaDetailReads(h))
		h.change(func(world *usageWorld) {
			world.Profiles[0].BankedCount, world.Profiles[0].CountAt = new(3), usageNow.Add(-5*time.Minute)
		})
		h.press("ctrl+r")
		if len(quotaDetailReads(h)) == reads {
			t.Fatalf("ctrl-r acts while asking: no usage read followed")
		}
		if status := h.status(); status != question {
			t.Fatalf("a read that does not contradict the offer keeps the question: status %q", status)
		}
		h.press("y")
		if status := h.status(); status != "error · reset offer changed" {
			t.Errorf("y refuses a changed offer: status %q", status)
		}
		if redeems := quotaRedeems(h); len(redeems) != 0 {
			t.Errorf("a refused reset sends nothing: %+v", redeems)
		}
	})
}

// plan, quota view: "receipts are unchanged"; gate 3: "the receipts and their
// status issues". The client refuses an outcome it does not know, so the
// sheet's ink "reset outcome unknown" receipt is never drawn: an unknown
// outcome fails as a 503 does. The fixture fleet cannot answer an error that
// says nothing was sent, so tooLarge reaches that receipt through the client:
// a grant id past api.RequestBodyLimit is refused before it is sent.
func TestJourneyUsageResetReceipts(t *testing.T) {
	account := " · me@example.com · Personal · pro"
	for _, c := range []struct {
		outcome      string
		fail, sent   int
		status, role string
	}{
		{"reset", 0, 1, "reset confirmed" + account, ""},
		{"alreadyRedeemed", 0, 1, "reset confirmed" + account, ""},
		{"noCredit", 0, 1, "no banked reset available" + account, ""},
		{"nothingToReset", 0, 1, "no allowance eligible for reset" + account, ""},
		{"somethingNew", 0, 1, "error · reset outcome unknown" + account, "ember"},
		{"failed", http.StatusServiceUnavailable, 1, "error · reset outcome unknown" + account, "ember"},
		{"tooLarge", 0, 0, "error · nothing was sent · review fresh details" + account, "ember"},
	} {
		t.Run(c.outcome, func(t *testing.T) {
			world := usageDefaultWorld()
			world.Outcomes = map[string]string{"personal": c.outcome}
			if c.outcome == "tooLarge" {
				world.Preparations["personal"].Route.Grants[0].ID = strings.Repeat("g", api.RequestBodyLimit)
			}
			usageJourney(t, world, func(h *usageHarness) {
				t := h.t
				if c.fail != 0 {
					h.fail("desktop", "redeem", c.fail)
				}
				h.press("U", "enter", "y")
				if status := h.status(); status != c.status {
					t.Fatalf("the receipt is unchanged: status %q, want %q", status, c.status)
				}
				if sent := len(quotaRedeems(h)); sent != c.sent {
					t.Errorf("y sends %d redeems, not %d", c.sent, sent)
				}
				y := slices.IndexFunc(h.frame(), func(row string) bool { return strings.TrimRight(row, " ") == c.status })
				if role := quotaStyle(h, y, c.status); role != c.role {
					t.Errorf("the receipt's role is %q, want %q", role, c.role)
				}
				if issue := strings.HasSuffix(h.keys(), issuesHint); issue != (c.role == "ember") {
					t.Errorf("only a failed redeem raises a status issue: keys %q", h.keys())
				}
			})
		})
	}
}

// plan, quota view: "**claude** (cursor): `› https://claude.ai/settings/usage`
// ... `enter` opens it on the viewing computer; the failure text is
// unchanged"; gate 3: "the claude address and its handoff". The guard records
// the call, not its arguments, so which address is opened goes unchecked.
func TestJourneyUsageClaudeSettingsHandoff(t *testing.T) {
	world := usageDefaultWorld()
	world.Profiles = slices.Concat(world.Profiles[3:4], world.Profiles[:3], world.Profiles[4:])
	usageJourney(t, world, func(h *usageHarness) {
		t := h.t
		h.press("U")
		if !strings.Contains(strings.Join(h.frame(), "\n"), "https://claude.ai/settings/usage") {
			t.Errorf("the claude cursor shows its settings address:\n%s", strings.Join(h.frame(), "\n"))
		}
		if !strings.Contains(h.keys(), "enter open claude usage settings") {
			t.Errorf("enter opens claude usage settings: keys %q", h.keys())
		}
		h.press("enter")
		if status := h.status(); status != "error · could not open claude usage settings · use the address shown" {
			t.Errorf("a failed handoff keeps its words: status %q", status)
		}
		if execs := h.refusedExecs(); len(execs) != 1 || !strings.Contains(execs[0], "terminalclient.OpenDesktopURL < ") {
			t.Errorf("enter hands the address to the desktop opener once, on the browser's own context (the guard sees no other): %q", execs)
		}
	})
}

// plan, page: "the other name is a pointer target" and "`←→` and a click on a
// view name do nothing while a reset is being asked or sent"; gate 3: "the
// pointer on the view names". The names are today's `now` and `history`, the
// plan's `quota` and `spend`.
func TestJourneyUsageViewNameClick(t *testing.T) {
	names := map[bool][2]string{false: {"now", "history"}, true: {"quota", "spend"}}
	usageJourney(t, usageDefaultWorld(), func(h *usageHarness) {
		t := h.t
		h.press("U")
		view := names[strings.Contains(strings.Join(h.frame(), "\n"), "‹quota›")]
		title := func() (int, int) {
			for y, row := range h.frame() {
				cells := []rune(row)
				if len(cells) > rowNameStart && strings.HasPrefix(string(cells[rowNameStart:]), "usage   ") {
					if at := strings.Index(row, view[1]); at >= 0 {
						return y, len([]rune(row[:at]))
					}
				}
			}
			t.Fatalf("no title names %q:\n%s", view[1], strings.Join(h.frame(), "\n"))
			return 0, 0
		}
		h.press("enter")
		y, x := title()
		h.click(x, y)
		y, _ = title()
		if reads := quotaHistoryReads(h); len(reads) != 0 || !strings.HasPrefix(h.status(), "use this reset for") || !strings.Contains(quotaStyle(h, y, view[0]), "bold") {
			t.Errorf("a click on %q is refused while asking: history reads %q, status %q", view[1], reads, h.status())
		}
		h.press("n")
		y, x = title()
		h.click(x, y)
		y, _ = title()
		if reads := quotaHistoryReads(h); len(reads) != 3 {
			t.Errorf("a click on %q opens it, reading each machine: %q", view[1], reads)
		}
		if active, other := quotaStyle(h, y, view[1]), quotaStyle(h, y, view[0]); !strings.Contains(active, "bold") || other != "quiet" {
			t.Errorf("after the click %q is the view (%q) and %q a quiet name (%q)", view[1], active, view[0], other)
		}
	})
}
