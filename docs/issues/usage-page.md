# usage page

desktop terminal browser · implementation plan · source baseline `8d8425cd`
(the paths below are unchanged at `2b141af9`, where branch `feat/usage-page`
starts) · design approved by the owner 2026-12-09 ("lgtm") · reviewed
adversarially 2026-12-09 and revised · plan and its four questions approved
2026-12-09 ("lgtm") · build ordered 2026-12-09.

frames, the before/after page and the throwaway painter that drew them:
`~/Documents/code/usage-page-scratch` (made-up accounts; not part of the repo).
its 28-column frames are a 28-column terminal. beside a session only the body
is narrow; the status and keys rows keep the window's width (`desktop-frame.md`).

## problem

`shift-u` is the detail screen and has less structure than its summary. the
`u` band draws a gauge per account; `shift-u` prints sentences about one
account (`usage_detail_view.go:80`), each with a seconds-and-zone timestamp and
its own age. spend is a text dump (`usage_history.go:88`) with raw integers
and the same caveat on every row. six screens, three key legends, `h` bound
twice (`usage_details.go:296`, `:304`). in the 28-column list every fact wraps
over four lines.

## target

one page, two views. `quota` is what is left; `spend` is what was used.

```
    usage   ‹quota›   spend
            ━ quota left ┴ time left        refills  at

▌   personal  codex · pro · me@example.com · Personal                       2m old
▌     5h    ━━━━━━━━━━┷━━━━─────────  62%   2h 13m   17:23
▌     7d    ━━━━╾────────────┴──────  19%   5d 4h    mon 19:10
▌     2 banked resets · next expires dec 30
▌     › weekly limit reset · resets your weekly usage now · expires dec 30 15:10
▌       5-hour limit reset · expires jan 14 2027 09:00
▌     GPT-5.3-Codex-Spark
▌       5h  ━━━━━━━━━━━━━━━━━━━━━━━┷ 100%   5h 0m    20:10

    work  used up until 15:51  codex · team · me@work.example · Solid      <1m old
      5h    ───┴────────────────────   0%   41m      15:51
      7d    ━━━━┷━━━━━━━━╾──────────  56%   1d 9h    fri 00:10

    claude-work  claude · max · me@work.example · Solid                     4m old
      7d    ━━━╾───────┴────────────  14%   3d 6h    sat 21:10
      fable
        7d  ━━━━━━╌╌╌╌╌┴╌───────────  55%   3d 6h    sat 21:10  28% usable
```

```
    usage   quota   ‹spend›                                            as of 15:10
    30d  nov 10 – dec 9

    ≈$32,625.00   35,040,000,000 tokens · 750 sessions

    by machine                                         tokens       cost
    macbook                 ━━━━━━━━━━━━━━━━━━━━━━━━    19.5B   ≈$18,140
    huawei                                                    no answer

    by model                                           tokens       cost
    claude-fable-5-2        ━━━━━━━━━━━━━━━━━━━━━━━━     784M     $3,011
▌   gpt-5.5-codex           ━━━━━━━━━━━━━━━━━━━╸        5.74B    ≈$2,474  your price
    gpt-5.3-codex-spark                                 92.4M   no price
```

at 23 cells of text the quota row is `5h ━━━┷━───  62% 2h 13m`.

## rules

1. **everything is on the page.** every account, every window. the cursor adds
   only what `enter` would act on.
2. **one row grammar, one layout.** a narrower body gives up columns in a
   fixed order. a line too long breaks between ` · ` parts, then between words.
3. **samples only.** the page prints what was read, or arithmetic on one
   reading under a published rule (`usable`). no forecast (design language §17).
4. **one age per account.** a line states its own age only when its reading is
   staler than the account's.
5. **said once.** a caveat is one line in the notes and a mark on the rows it
   touches (`≈`, `no price`, `partial`, `not kept`, `no answer`).
6. **two words.** `refill` is the scheduled event. `banked reset` is the credit.
7. **a key shows its effect in the same update.** reads arrive later and
   repaint. no read precedes a paint (doherty: 400 ms, hard).
8. **the cursor is an identity** (account key, row id), never an index. it
   survives a reload; if its row does not return it takes the first row.
9. **unchanged, byte for byte:** the `u` band but for its two heads, the
   summary line, the conversation `/usage` report, and every guard on spending
   a banked reset.
10. **the band's heads say `refill`.** `┴ reset` becomes `┴ refill` and `reset`
    becomes `refill` (`usage.go:358-359`). `┴ refill` is eight cells over a
    seven-cell column: it takes one cell from the three-cell gap beside it and
    is cut with the column when large counts shorten it.

## page

- `shift-u` opens `quota` with the cursor on the focused session's profile
  (`selectedUsageKey`), else the first account. it opens on `quota` every time.
- one fold kind, `foldUsage`, replaces `foldQuota` and `foldUsageHistory`. it
  draws on the ground: `foldLines` gives it no spine and no raise. the painter
  gives the cursor's block or row the gold lip and the raise. the list draws
  no cursor of its own while it is open (`layout.go:242`, `:504`).
- title: `usage   ‹quota›   spend`; the other name is a pointer target
  (`pointerUsageTab`, values `quota`, `spend`).
- `←→` and a click on a view name do nothing while a reset is being asked or
  sent, or while the price fold is open (as `openUsageTab` refuses now).
- a blank line separates blocks and sections, always. the title stays; all
  under it scrolls, the legend too. a cursor move brings the cursor's block
  into view: whole when it fits, else its top. `pgup` and `pgdown` scroll half
  a body without moving the cursor, so a block taller than the body can be
  read. one scroll position, reset by a view step; a resize keeps the cursor's
  block in view. `↑ n more` and `↓ n more` take the first and last line under
  the title and count the lines hidden.
- `?` swaps the body for the view's keys, one per line, generated from the
  view's key table. `?` or `esc` returns.
- spend keeps its range and filters while the browser runs, as now. it reads
  when first entered after `shift-u`, and on `ctrl-r` or a filter key. stepping
  between views does not read again. replies are accepted on either view.

| key | quota | spend |
|---|---|---|
| `↑↓` `jk` | account | row |
| `pgup` `pgdown` | scroll half a body | scroll half a body |
| `←→` | step view | step view |
| `enter` | use a banked reset… · open claude usage settings | set price… (model rows) |
| `tab` | next banked reset (two or more) | — |
| `x` | — | clear price (a model row with one) |
| `1–4` | — | 24h/7d/30d/90d |
| `m` `p` `a` | — | machine · provider · account, each a cycle |
| `ctrl-r` | refresh | refresh |
| `?` | keys | keys |
| `esc` `U` `q` | close | close |

a hint appears only while its key acts. hints are `keyHints` as it stands
(`keys.go:756`): `?` and `esc` are kept, `enter` is first of the rest, and each
shows while it fits; no selector of the page's own. `esc` reads `close` on the
page, `back` while `?` shows, `cancel` while a price is typed.

## quota view

**projection.** `usageRows` (`usage.go:115`) also fills `windows`, every
window the page draws. `week`, `five` and `fable` are built exactly as now and
the band reads only them. the report keeps its own formatters.

| provider | own windows (meter `""`) | named meters |
|---|---|---|
| codex | `FiveHour`, `SevenDay` | every `Meters[i]`, its windows shortest first. the meter labelled `codex` is left out when each of its windows equals an own window in length, percent and refill |
| claude | `FiveHour`, `SevenDay`. a window with a `Reset` and no amount is kept (the band's `claudeWindow` drops it) | `fable`: `FableSevenDay` |
| antigravity | — | one per bucket in the host's order, no length. a fraction rounds to the nearest percent |

**block**, top to bottom: name line · identity lines (cursor only, when the name
line cannot hold it whole) · own windows, shortest first · banked line ·
resets (cursor) · each named meter: a quiet heading, then its windows ·
settings address (cursor, claude).

**name line**: name, bold · `used up` in ink when an own window is at 0% with a
refill ahead, plus ` until <clock>` when wide (the latest such refill) ·
identity, quiet: `provider · plan · account · workspace`, duplicates dropped,
whole parts only, ` …` when parts were dropped · age at the right edge of
`min(width, 78)`. a profile that is not ready prints `unavailable` or
`account conflict` (`quotaState`) in place of identity and has no rows.

**age**: the oldest reading among the account's windows. under an hour: `2m old`,
quiet, wide only. an hour or more (`claudeusage.StaleAge`): `3h old`, muted
italic, every width.

**row**:

| cell | wide (≥ 62) | 40–61 | < 40 | content |
|---|---|---|---|---|
| indent | 2 | 2 | 0 | the name line turns wide at the same 62 |
| label | 6 | 3 | 3 | `5h`, `7d` (`quotaDuration`); blank without a length. wide: a named meter's rows indent 2 inside the cell. narrower: its heading indents 1. a page with a longer label (`30d`, `150m`) widens the cell for every row to that label plus one blank, and the gauge gives up the difference |
| gauge | 24 | `min(24, w−17)` | `min(24, w−15)` | below |
| percent | 5 | 5 | 5 | `62%`; `—` unknown; the amount for a balance without a scale; `disabled`, which overhangs left into its blank track |
| countdown | 3 + 7 | 1 + 6 | 1 + 6 | `displaytext.Countdown`; ink at 0% unless quiet. in six cells a longer one keeps its first unit (`12d`) and a passed refill reads `passed` |
| clock | 2 + 9 | — | — | `17:23` today · `mon 19:10` within 7 days · `jan 2` later; blank once passed |
| note | 2 + text | own line under the row | own line | `28% usable`. on the row only when it fits after it (70 cells), else its own line |

**gauge**: the band's cell rule, extracted and shared: `scaled`, heavy `━`, half
`╾`, light `─`, stem `┷ ┵ ┴` at `clamp(⌈time left ÷ length × cells⌉ − 1)`, the
plain path (`═`, `╧`, whole cells). no stem without a length or after the
refill passed. unknown amount: a blank track, its stem kept, as the band
draws it. fable only: cells between `usable`
and `left` draw `╌` quiet. the band keeps its reveal and underline on top.

**states**:

| state | drawn |
|---|---|
| refill ahead | countdown and clock |
| refill passed | countdown reads its age (`12m ago`), no stem, row quiet |
| provider reports none pending (claude `Reset` with no time) | blank refill cells |
| refill unknown | `—` |
| reading an hour old, or refill passed | gauge and percent quiet, values kept. the page's own rule; the band's `faded` is not touched |
| fable left > 2 × week left | `usable = 2 × week left`; the note |
| ready, no window read | a quiet `—` at the gauge column, as the band |
| no accounts declared | `no quota profiles` (`usageDeclarationState`) |
| nothing read yet | title only; rows arrive with the first read |

**banked line** (codex, ready): none at a count of 0 · `banked resets unknown`
without a count · else `2 banked resets · next expires dec 30`, or
`· no expiry`, or `· expiry not read yet` (not known, or passed). the count is
ink. ` · 3h old` when its reading (the older of the count's and, while an
expiry shows, the expiry's) is an hour or more old and older than the
account's.

**facts**: the band is not drawn under the fold, so the page supplies the
demand itself: one `quotaDemand` per codex account not in conflict, built by
the band's own rule (`usage.go:397-403`, extracted), handed to `refreshUsage`
as `bankedReads`. each costs the host one prepare per read, about once a
minute. the cursor's codex account is also prepared (`prepareQuotaDetails`,
unchanged).

**resets** (cursor, codex, count above 0):

| offer | drawn |
|---|---|
| reading (none held yet) | `› reading reset details…` quiet |
| ready | one entry per selectable grant (`selectableQuotaGrants`, unchanged). chosen: `› title · description · expires dec 30 15:10`, ink. others: `  title · expires …`, quiet. missing words read `banked reset`, `coverage unavailable`, `no expiry`, as now. the year joins a date outside this year |
| none selectable, or failed | `reset details unavailable` quiet; the status issue as now |

the chosen reset is the one last marked while it stays selectable, else the
first selectable. `tab` moves the mark.

`enter` asks in the status row as now: `use this reset for <account>? [y/n]`,
or `enlarge to confirm` when it or the cursor's block does not fit. while
asking, the offer is not re-read and only `y`, `n`, `esc` and `ctrl-r` act; a
usage read that contradicts the offer withdraws the question
(`usage.go:67-75`). `y` runs `submitQuotaConfirmation`'s check and sends. while
sending, no key acts. receipts are unchanged. this code moves; it is not
rewritten.

**claude** (cursor): `› https://claude.ai/settings/usage`, broken after
`claude.ai/` when it does not fit. `enter` opens it on the viewing computer;
the failure text is unchanged.

## spend view

- **range line**: `30d  nov 10 – dec 9`, then only the filters that narrow:
  ` · only dev-server` · ` · only claude`. an account is the host's profile
  label and implies its machine and provider: ` · only work on macbook`, alone.
  24h reads to the minute, `24h  dec 8 15:10 – dec 9 15:10`. `as of` shows
  from the first frame. the dates are the read's own clock until a machine is
  counted, then that machine's window, so the line never names a range the
  numbers were not read for (a gateway that predates `at` answers for its own
  clock).
- **total**: cost, bold, to the cent · `35,040,000,000 tokens · 750 sessions`
  quiet (narrow: its own line, compact). ` · reading…` while a machine is unread.
- **sections**, in order: `by machine` (two or more counted or marked) ·
  `by model` · `by kind` · notes · `by day` (`by hour` for 24h), newest first.
- no records: the range line, then `no usage in this range`, or `no usage in
  the history that is kept` when retention cuts the range. no total, no
  sections, except what the empty line cannot say: `by machine` follows when a
  machine is marked, and the could-not-read and different-range notes follow
  when true.
- nothing counted: the total reads `reading…` while a machine reads, else
  `no answer`; only `by machine` follows.

| cell | wide (≥ 68) | narrow | content |
|---|---|---|---|
| label | 22 | what the value leaves, `w − 1 − value` | `…` when cut. a model's provider is prefixed only when two rows share a label |
| bar | 2 + 24 | — | cost ÷ the section's largest cost, to the nearest half cell; `━`, half `╸`; at least a half for any cost |
| tokens | 2 + 7 | — | three significant digits, rounded before the unit is picked: `5.74B`, `784M`, `92.4M`, and 999,996 reads `1.00M` |
| cost | 2 + 9 | at the right edge | `$18.66` under $100, whole dollars with separators above, `<$0.01` (`spendDollars` keeps its rounding); `≈` when part is estimated (`Reported < Records − Unpriced`); `no price` with records and no cost; `—` with no records |
| note | 2 + text | own line, indented 2 | below. on the row only when it fits after it |

| row | marks |
|---|---|
| machine | `reading…` quiet · `no answer` ember, with the status issue as now · `not counted` ember when its window differs |
| model | `your price` · `your price on 2 of 3` (from each counted machine's `PriceOverrides`) |
| kind | `input`, `output`, `  of it reasoning`, `cache read`, `cache write`; counts only |
| day | `partial` · `not kept` (`spendCoverage.bucket`). a day reads `wed dec 09`; an hour its bucket's start, `14:10`. a run of two or more empty days with equal coverage is one row, oldest first, `dec 03 – dec 04`; an hour run names its first and last buckets' starts, so one that crosses midnight reads `15:12 – 13:12` |

- **counted**: a machine is counted when it answered, its window equals that
  of the first answered machine the filter counts (recomputed on every reply,
  as `accept` does now),
  and, under an account filter, it is that account's machine. only counted
  machines add to totals. every machine in the filter is still read, so `a`
  can cycle.
- **order**: machines in fleet order · models by cost, largest first; unpriced
  last by tokens · days newest first.
- **notes**, each once, one a line, in this order, only when true: `≈ partly
  estimated from token counts` · `cost leaves out 7,500 of 390,000 records
  with no price` · `includes $74.40 speed premium` · `dev-server keeps history
  from nov 19` · `macbook could not read all history for work` · `desktop
  answered for a different range`.
- **filters**: `m` steps all → each machine → all, and clears the account
  filter when it leaves that account's machine. a machine no longer in the
  fleet falls back to all. `p` all → codex → claude. `a` all → each account of
  the answered machines, as now. a change clears the numbers, names the new
  filter and marks every machine `reading…` in the same update.
- **coverage**: `partial` and `not kept` mark retention only. a machine that
  did not answer, a mismatched one and a missing account are said on their own
  row or note; they no longer mark every day (`coverage.missing`).
- **cursor**: every machine, model, kind and day row. `enter` and `x` act on
  model rows only.

## price fold

`enter` on a model row opens the fold under it. the cursor row stays put.

```
▌   gpt-5.3-codex-spark                                 92.4M   no price
▌     price · usd per million tokens · saves to macbook, dev-server, desktop
▌       input        1.25▏
▌       output       10
▌       cache read   —  uses the input price
▌       cache write  —  uses the input price
```

- four fields. a field holds the value its target machines share; `mixed` when
  they differ; every field reads `unread` when a machine's prices were not
  read. typing adds to a value; the first character replaces `mixed` or
  `unread`. a focused empty field is the caret alone. an untouched field keeps
  each machine's own value (`priceSave.change`, unchanged).
- targets are the machines in the filter, as now.
- while the fold is open its keys are the only keys: `0–9 . ,` type ·
  `backspace` · `tab` `↓` next, `shift-tab` `↑` previous · `ctrl-u` clear field
  · `enter` save · `esc`. `editText` (`keys.go:46`) takes only those characters.
- a refusal (`input needs a nonnegative price`) is the fold's problem line
  (`fold.go:280`), as now, naming the field as the fold labels it (`cache read`,
  without today's ` (optional)`).
- saving replaces the fields, under the head, with one line per target: `macbook  saved` ·
  `dev-server  saving…` · `desktop  not sent · <reason>` ember (`failure`'s
  three outcomes: rejected, not sent, unconfirmed).
- all saved: the fold closes, the page reads again, the status row reads
  `price saved · <model>`.
- any failed, once every target has answered: the lines stay and the page does
  not read again. `enter` retries the failed machines (`writePrices`:
  a request already sent goes again as the same bytes; one never built is
  built then).
- `esc` while saving stops waiting, closes the fold and reads the page again.
  the row then says what each machine holds (`your price on 2 of 3`). a late
  reply is dropped. `esc` while editing closes and reads nothing: nothing was
  written.
- `x` clears the model's price on the targets: the fold opens straight on the
  saving lines under `clear price · saves to …`. no question. all saved reads
  `price cleared · <model>`. `x` is offered exactly where the row reads `your
  price`.
- narrow: the fold starts at the body's first cell, under the row's note line.
- the fold belongs to its row: `enter` and `x` put the cursor on the model row,
  and a reply that takes that row away closes the fold. a body too short for
  the fold keeps the focused field, or the last saving line, in view.
- `ctrl-r` and `?` do nothing while the fold is open. typed or pasted text is
  taken whole or not at all: `1e3` cannot become `13`.
- targets stay the machines of the machine filter under an account filter
  too; the head names them. a host keys a price by the model's trimmed name,
  so the fold and the row's mark trim it.
- gone: the price list, the results screen, resume draft, the model-name field.

## state

names are the implementer's. shapes are the contract. functional core: the
projection, painters, cursor, aggregation and price reducer take values and
return values. the reset guards, `tea` commands and the clock stay in the
shell.

```go
// usage.go
type balance interface{ isBalance() }       // sealed
type share struct{ percent int }            // 0..100
type amount struct{ value float64 }         // a balance without a scale
type unread struct{}
type disabled struct{}

type refill interface{ isRefill() }         // sealed
type refillAt struct{ until time.Duration } // negative once passed
type refillNone struct{}                    // the provider says none pending
type refillUnknown struct{}

type pageWindow struct {                    // the band's quotaWindow is untouched
    meter  string                           // "" the account's own allowance
    length time.Duration                    // 0 unknown
    left   balance
    usable int                              // -1, or the percent another window can fund
    refill refill
    age    time.Duration                    // its oldest reading
}
type usageRow struct { /* as now */ windows []pageWindow }

// usage_quota.go
type offer interface{ isOffer() }           // sealed; the cursor account's details
type offerNone struct{}
type offerReading struct{}
type offerReady struct{ preparation api.QuotaPreparation; marked *api.QuotaGrant }
type offerFailed struct{}

type quotaReview interface{ quotaReview() } // sealed; package review is imported here
type reviewNone struct{}
type reviewAsking struct{ quotaConfirmation }
type reviewSending struct{ quotaConfirmation }

// usage_spend_sources.go
type source interface{ isSource() }         // sealed; one per machine read
type sourceReading struct{}
type sourceReady struct{ page api.UsageHistory }
type sourceFailed struct{ err error }

// usage_prices.go
type priceFold interface{ isPriceFold() }   // sealed
type priceClosed struct{}
type priceEditing struct{ draft priceDraft } // four fields
type priceWriting struct{ save *priceSave }  // in flight, saved or failed per machine

func quotaLines(rows []usageRow, cursor string, o offer, width int, plain bool, now time.Time) []usageBlock // usage_quota.go
func spendLines(v spendView, width int) []usageBlock // usage_spend.go; the read's clock and zone ride in v.asOf
func counted(sources map[string]source, machines []fleetclient.Machine) (page api.UsageHistory, marks map[string]string)
```

| machine | states | leaves by |
|---|---|---|
| review | none → asking → sending → none | `enter` on the marked reset · `y` passes the check → sending, fails → none with `reset offer changed` · `n` `esc` → none · a contradicting usage read → none · the reply → none with its receipt |
| offer | none → reading → ready or failed | cursor on a codex account with a count · the reply for the current generation · a cursor move → none · once a minute, or at a grant's expiry, it is read again in place: a held offer stays shown and spendable until the reply replaces it, so nothing blinks · frozen while asking or sending: a reply that lands then is dropped |
| source | reading → ready or failed | the reply for the current generation. a filter, range or refresh → reading for every machine |
| price fold | closed → editing → writing → closed | `enter` on a model row · `enter` with valid fields · `x` → writing · every target saved → closed · `esc` from either → closed · `enter` with failures → retry |

permanent tests, `usage_test.go`, standard library only. the owner ruled
property tests in place of a tla model on 2026-12-07; this plan follows it.
the journeys do not stay.

a seeded walk of keys and replies over small worlds, asserting after every
step, a failure printing its seed:

- **cursor present.** the cursor names a drawn account or row, or the view has none.
- **stale.** a history or price reply for an old generation or a superseded
  save changes nothing.
- **totals.** every total is the sum over counted machines; every other
  machine in the filter is marked.
- **never rebuilt.** a price request that was sent is resent as the same
  bytes, and none goes to a machine that saved.
- **request.** each read asks for the view's range, provider and account,
  once per machine in the filter. each price save names the row's model,
  trimmed, and goes only to the machines the filter held when its fold
  opened; the fold closes with its receipt only when all of them have saved.
- **fit.** no drawn line is wider than the body, and the body is as wide as
  the pane gives.

the walk's fleet is the test's own: every dial reaches it over an in-memory
pipe, so the page's real commands run and no socket opens. its clock is the
test's too, so a seed replays on any day. it ends by failing if a state it
relies on was never reached (a retry, a stale reply of each kind, a filtered
save, a narrow fold, a scrolled page), so a later change cannot blind it
unseen.

two fit tables, one per view, sweep every width from 23 to 200: no line is
wider than the width, no word is cut except a label ending in `…`, and the
gauge starts in the same column on every row of the page.

two more table tests on the model:

- **spends what was shown.** each of profile, account labels, count, order,
  machine, seat and grant, changed between `enter` and `y`, makes `y` refuse
  with `reset offer changed`; unchanged, the request equals the confirmation.
- **gauge.** `gaugeCells` drawn as strings for a handful of cases: whole and
  half cells, the stem's cell, the plain ground, an unknown amount, the dashed
  usable cells.

a third table, **numbers**: `usageSignificant` and `spendDollars` at their
unit and cent boundaries, which the fit sweep cannot see (`1000M` fits).

the band's byte comparison with the baseline is a temporary test: after merge
there is no baseline to compare with. it goes with the journeys and its hashes
stay in the evidence.

## content

the content designer's sheet, 2026-12-09. journeys assert it: every string
either view prints, wide and at a 23-cell body.

**good copy here** is read at a glance and acted on.
- a fact sits in a cell a legend or head names; a row carries values only: `5h`, `62%`, `2h 13m`, `$2,474`, `784M`.
- the user's words, not the code's or the wire's: `refills`, `used up`, `your price`; no field names, raw integers, seconds or zones.
- said once: one age per account, a caveat in one note, a mark (`≈`, `no price`, `partial`) on each row it touches.
- only what was read, or arithmetic on one reading; absence and staleness are said (`—`, `no answer`, `3h old`), never filled in.
- `refill` is the scheduled event, `banked reset` the credit; neither stands in for the other.
- a narrow form drops whole parts or wraps between them, then between words; only a label ending in `…` is cut; a key keeps one label at every width.

**reading the sheet.** wide is a 120-column window: a 115-cell body whose
age and `as of` end at cell 78. 23 cells is the body of a 28-column window, or
a narrow body beside a session. a string starts at the body's first cell, so
leading spaces are indents; `a` / `b` are separate lines; accounts, machines
and models are the frames' made-up ones. the status and keys rows take the
window's width (`desktop-frame.md`): their narrow column is a 28-column window,
and a status line too long for it is cut at `…` as now (`status.go:442`),
whole under `f2 issues`. roles are §17's; bold and italic add to a role.

**page**

| surface | wide | 23 cells | role |
|---|---|---|---|
| title, quota | `usage   ‹quota›   spend` | `usage   ‹quota›   spend` | `usage` bold; `quota` bold, `‹›` gold; `spend` quiet, a pointer target |
| title, spend | `usage   quota   ‹spend›                                            as of 15:10` | `usage   quota   ‹spend›` | as quota; `as of 15:10` quiet, wide only |
| scroll marks | `↑ 3 more` / `↓ 26 more` | `↑ 3 more` / `↓ 26 more` | quiet; lines hidden above and below |
| `?` shown | title, a blank line, then the list | title, a blank line, then the list | the list replaces the view below the title |

**quota**

| surface | wide | 23 cells | role |
|---|---|---|---|
| legend | `        ━ quota left ┴ time left        refills  at` | `   ━ quota left` / `   ┴ time left` | samples as on a gauge (`━` `┴` ink); words and heads quiet. plain: `═ quota left ┴ time left` |
| name, plain | `personal  codex · pro · me@example.com · Personal                       2m old` | `personal  codex · pro …` | name bold ink; identity and ` …` quiet; age quiet |
| name, plain, cursor | `personal  codex · pro · me@example.com · Personal                       2m old` | `personal  codex · pro` / `me@example.com` / `Personal` | as plain; identity lines quiet |
| name, used up until | `work  used up until 15:51  codex · team · me@work.example · Solid      <1m old` | `work  used up  codex …` | `used up` and its clock ink |
| name, used up, stale, cut | `work2  used up until sat 11:10  codex · team · me2@work.example …       3h old` | `work2  used up   3h old` | `3h old` muted italic |
| name, no part fits | `claude-work2  claude · max · me2@work.example · Solid                   2h old` | `claude-work2     2h old` | nothing follows the name when no identity part fits |
| name, used up, stale, long name | `claude-work2  used up until 17:00  claude · max · me2@work.example …    2h old` | `claude-work2  used up` / `                 2h old` | the age wraps to the next line's right edge |
| name, unavailable | `spare  unavailable` | `spare  unavailable` | state muted italic; no rows follow |
| name, account conflict | `work  account conflict` | `work  account conflict` | state muted italic; no rows follow |
| ages under an hour | `<1m old` / `2m old` / `59m old` | dropped | quiet, at the name line's right edge |
| ages an hour or more | `1h old` / `3h old` / `2d old` / `1y old` | `1h old` / `3h old` / `2d old` / `1y old` | muted italic |
| ready, no window read | `        —` | `   —` | quiet, at the gauge column |
| row, refill today | `  5h    ━━━━━━━━━━┷━━━━─────────  62%   2h 13m   17:23` | `5h ━━━┷━───  62% 2h 13m` | label quiet; heavy and stem ink, light quiet; percent ink; countdown and clock quiet |
| row, refill within 7 days | `  7d    ━━━━╾────────────┴──────  19%   5d 4h    mon 19:10` | `7d ━╾───┴──  19% 5d 4h` | as above |
| row, refill later (a codex meter's 30d window) | `    30d ━━━━━━━━━━━━━━━━━━━━┷━━─  96%   26d 3h   jan 4` | `30d ━━━━━━┵  96% 26d 3h` | as above; the label cell is four wide on every row of this page and the gauge seven (18 below) |
| row, used up | `  5h    ───┴────────────────────   0%   41m      15:51` | `5h ─┴──────   0% 41m` | countdown ink |
| row, refill passed | `  5h    ━━━━━━━━━━━━━━━─────────  62%   12m ago` | `5h ━━━━━───  62% passed` | gauge, percent and countdown quiet; no stem; clock blank |
| row, none pending | `  5h    ━━━━━━━━━━━━━━━─────────  62%` | `5h ━━━━━───  62%` | refill cells blank |
| row, refill unknown | `  5h    ━━━━━━━━━━━━━━━─────────  62%   —` | `5h ━━━━━───  62% —` | `—` quiet |
| row, amount unknown | `  7d               ┴                —   3d 6h    sat 21:10` | `7d    ┴        — 3d 6h` | blank track, stem ink; `—` quiet |
| row, an hour old | `  5h    ━━━━━━━━━━┷━━━━─────────  62%   2h 13m   17:23` | `5h ━━━┷━───  62% 2h 13m` | same words; gauge and percent quiet |
| meter heading | `  GPT-5.3-Codex-Spark` | ` GPT-5.3-Codex-Spark` | quiet; the provider's words |
| meter row | `    5h  ━━━━━━━━━━━━━━━━━━━━━━━┷ 100%   5h 0m    20:10` | `5h ━━━━━━━┷ 100% 5h 0m` | as an own row |
| fable heading | `  fable` | ` fable` | quiet |
| fable row and note | `    7d  ━━━━━━╌╌╌╌╌┴╌───────────  55%   3d 6h    sat 21:10  28% usable` | `7d ━━╌┴╌───  55% 3d 6h` / `             28% usable` | `╌` quiet; `28%` ink, `usable` quiet. narrow: own line, its percent under the row's |
| bucket heading | `  gemini-3-pro` | ` gemini-3-pro` | quiet; the provider's words |
| bucket row, no length | `        ━━━━━━━━━━━━━━━─────────  62%   3h 0m    18:10` | `   ━━━━━───  62% 3h 0m` | label blank |
| bucket, amount without a scale | `                                1.50K   3h 0m    18:10` | `           1.50K 3h 0m` | blank track; amount ink, three significant digits |
| bucket, disabled | `                             disabled` | `        disabled` | blank track; `disabled` quiet, its last cell on the percent's |
| banked, expiry known | `  2 banked resets · next expires dec 30` | `2 banked resets` / `next expires dec 30` | count ink; rest quiet |
| banked, one | `  1 banked reset · next expires dec 30` | `1 banked reset` / `next expires dec 30` | as above |
| banked, no expiry | `  2 banked resets · no expiry` | `2 banked resets` / `no expiry` | as above |
| banked, expiry unread or passed | `  1 banked reset · expiry not read yet` | `1 banked reset` / `expiry not read yet` | as above |
| banked, another year | `  2 banked resets · next expires jan 14 2027` | `2 banked resets` / `next expires` / `jan 14 2027` | as above |
| banked, count or expiry staler than account | `  2 banked resets · next expires dec 30 · 3h old` | `2 banked resets` / `next expires dec 30` / `3h old` | `3h old` muted italic |
| banked, no count | `  banked resets unknown` | `banked resets unknown` | quiet |
| resets, reading | `  › reading reset details…` | `› reading reset` / `  details…` | quiet |
| resets, chosen | `  › weekly limit reset · resets your weekly usage now · expires dec 30 15:10` | `› weekly limit reset` / `  resets your weekly` / `  usage now` / `  expires dec 30 15:10` | `›` gold; words ink; the provider's title and description |
| resets, other | `    5-hour limit reset · expires dec 31 09:00` | `  5-hour limit reset` / `  expires dec 31 09:00` | quiet |
| resets, words missing | `  › banked reset · coverage unavailable · no expiry` | `› banked reset` / `  coverage unavailable` / `  no expiry` | as chosen |
| resets, another year | `    5-hour limit reset · expires jan 14 2027 09:00` | `  5-hour limit reset` / `  expires` / `  jan 14 2027 09:00` | as other |
| resets, none selectable or failed | `  reset details unavailable` | `reset details` / `unavailable` | quiet |
| claude address | `  › https://claude.ai/settings/usage` | `› https://claude.ai/` / `  settings/usage` | `›` gold; address ink |
| no accounts | `no quota profiles` | `no quota profiles` | muted italic, as the band draws it (`usage.go:426`) |
| before the first read | title only | title only | rows arrive with the first read |

**spend**

| surface | wide | 23 cells | role |
|---|---|---|---|
| range, 24h | `24h  dec 8 15:10 – dec 9 15:10` | `24h  dec 8 15:10 –` / `dec 9 15:10` | range ink; dates quiet |
| range, 7d | `7d  dec 3 – dec 9` | `7d  dec 3 – dec 9` | as above |
| range, 30d | `30d  nov 10 – dec 9` | `30d  nov 10 – dec 9` | as above |
| range, 90d | `90d  sep 11 – dec 9` | `90d  sep 11 – dec 9` | as above |
| range, another year | `90d  oct 18 2026 – jan 15` | `90d  oct 18 2026 –` / `jan 15` | as above |
| range, machine | `30d  nov 10 – dec 9 · only dev-server` | `30d  nov 10 – dec 9` / `only dev-server` | `only …` ink |
| range, provider | `30d  nov 10 – dec 9 · only claude` | `30d  nov 10 – dec 9` / `only claude` | as above |
| range, account | `30d  nov 10 – dec 9 · only work on macbook` | `30d  nov 10 – dec 9` / `only work on macbook` | as above |
| range, machine and provider | `30d  nov 10 – dec 9 · only dev-server · only codex` | `30d  nov 10 – dec 9` / `only dev-server` / `only codex` | as above |
| total | `≈$32,625.00   35,040,000,000 tokens · 750 sessions` | `≈$32,625.00` / `35.0B tokens` / `750 sessions` | cost bold ink; counts quiet |
| total, one session, exact | `$18.66   56,340,000 tokens · 1 session` | `$18.66` / `56.3M tokens` / `1 session` | as above |
| total, a machine reading | `≈$18,139.50   19,482,240,000 tokens · 410 sessions · reading…` | `≈$18,139.50` / `19.5B tokens` / `410 sessions · reading…` | as above; `reading…` quiet |
| total, no price | `no price   92,400,000 tokens · 12 sessions` | `no price` / `92.4M tokens` / `12 sessions` | `no price` quiet |
| total, none counted yet | `reading…` | `reading…` | quiet |
| total, none answered | `no answer` | `no answer` | ember |
| section heads | `by machine                                         tokens       cost` / `by model                                           tokens       cost` / `by kind                                            tokens` / `by day                                             tokens       cost` / `by hour                                            tokens       cost` | `by machine` / `by model` / `by kind` / `by day` / `by hour` | head bold; `tokens` `cost` quiet, wide only |
| machine | `macbook                 ━━━━━━━━━━━━━━━━━━━━━━━━    19.5B   ≈$18,140` | `macbook        ≈$18,140` | name ink; bar, tokens, cost ink |
| machine, reading | `dev-server                                                  reading…` | `dev-server     reading…` | `reading…` quiet |
| machine, no answer | `huawei                                                     no answer` | `huawei        no answer` | `no answer` ember |
| machine, other range | `desktop                                                  not counted` | `desktop     not counted` | `not counted` ember |
| model | `claude-fable-5-2        ━━━━━━━━━━━━━━━━━━━━━━━━     784M     $3,011` | `claude-fable-5-2 $3,011` | as machine |
| model, estimated, your price | `gpt-5.5-codex           ━━━━━━━━━━━━━━━━━━━╸        5.74B    ≈$2,474  your price` | `gpt-5.5-codex   ≈$2,474` / `  your price` | `your price` quiet |
| model, your price on some | `gpt-5.5-codex           ━━━━━━━━━━━━━━━━━━━╸        5.74B    ≈$2,474  your price on 2 of 3` | `gpt-5.5-codex   ≈$2,474` / `  your price on 2 of 3` | as above |
| model, no price | `gpt-5.3-codex-spark                                 92.4M   no price` | `gpt-5.3-codex… no price` | `no price` quiet |
| model, under $100 | `claude-haiku-5-5        ╸                           56.3M     $18.66` | `claude-haiku-5-5 $18.66` | as machine |
| model, under a cent | `claude-haiku-5-5        ╸                           1.20K     <$0.01` | `claude-haiku-5-5 <$0.01` | as machine |
| model, shared label | `codex · auto            ━━━━━━━━                     412M    ≈$96.40` / `claude · auto           ━━╸                         88.0M     $31.20` | `codex · auto    ≈$96.40` / `claude · auto    $31.20` | provider quiet |
| model, long label | `a-model-name-past-the…  ━━                          3.10M      $4.12` | `a-model-name-pas… $4.12` | cut with `…` |
| kind | `input                                               1.12B` / `output                                               165M` / `  of it reasoning                                   52.5M` / `cache read                                          33.0B` / `cache write                                          750M` | `input             1.12B` / `output             165M` / `  of it reasoning 52.5M` / `cache read        33.0B` / `cache write        750M` | labels ink; counts ink |
| day | `wed dec 09              ━━━━                         561M      ≈$522` | `wed dec 09        ≈$522` | as machine |
| day, partial | `wed nov 18              ━━━━━━━━━━━━                1.68B    ≈$1,566  partial` | `wed nov 18      ≈$1,566` / `  partial` | `partial` quiet |
| days, not kept | `nov 10 – nov 12                                         —          —  not kept` | `nov 10 – nov 12       —` / `  not kept` | `—` and `not kept` quiet |
| days, empty | `dec 03 – dec 04                                         —          —` | `dec 03 – dec 04       —` | `—` quiet |
| hour | `14:10                   ━━━━━━                       312M      ≈$290` | `14:10             ≈$290` | as machine |
| hours, empty | `03:10 – 05:10                                           —          —` | `03:10 – 05:10         —` | as above |
| note, estimated | `≈ partly estimated from token counts` | `≈ partly estimated from` / `token counts` | faint; `≈` ink |
| note, unpriced | `cost leaves out 7,500 of 390,000 records with no price` | `cost leaves out 7,500` / `of 390,000 records with` / `no price` | faint |
| note, premium | `includes $74.40 speed premium` | `includes $74.40 speed` / `premium` | faint |
| note, retention | `dev-server keeps history from nov 19` | `dev-server keeps` / `history from nov 19` | faint |
| note, retention in 24h | `dev-server keeps history from dec 8 21:00` | `dev-server keeps` / `history from` / `dec 8 21:00` | faint |
| note, partial read | `macbook could not read all history for work` | `macbook could not read` / `all history for work` | faint |
| note, partial read, two | `macbook could not read all history for work, personal` | `macbook could not read` / `all history for work,` / `personal` | faint |
| note, other range | `desktop answered for a different range` | `desktop answered for a` / `different range` | faint |
| empty | `no usage in this range` | `no usage in this range` | ink; no sections follow |
| empty, retention | `no usage in the history that is kept` | `no usage in the history` / `that is kept` | as above |

**price fold**

| surface | wide | 23 cells | role |
|---|---|---|---|
| price head | `  price · usd per million tokens · saves to macbook, dev-server, desktop` | `price` / `usd per million tokens` / `saves to macbook,` / `dev-server, desktop` | `price` bold; rest quiet |
| price head, one machine | `  price · usd per million tokens · saves to macbook` | `price` / `usd per million tokens` / `saves to macbook` | as above |
| clear head | `  clear price · saves to macbook, dev-server, desktop` | `clear price` / `saves to macbook,` / `dev-server, desktop` | `clear price` bold; rest quiet |
| field, shared | `    input        1.25` | `input        1.25` | label quiet; value ink |
| field, focused | `    input        1.25▏` | `input        1.25▏` | label and value bold; `▏` quiet |
| field, typed | `    output       10.5▏` | `output       10.5▏` | typed text bold |
| field, machines differ | `    output       mixed` | `output       mixed` | `mixed` quiet |
| field, prices not read | `    output       unread` | `output       unread` | `unread` quiet |
| field, empty | `    input        —` | `input        —` | `—` quiet |
| field, cache empty | `    cache read   —  uses the input price` | `cache read   —` / `  uses the input price` | `—` quiet; note faint |
| field, cache write empty | `    cache write  —  uses the input price` | `cache write  —` / `  uses the input price` | as above |
| saving, saved | `    macbook  saved` | `macbook  saved` | machine ink; `saved` ink |
| saving, waiting | `    dev-server  saving…` | `dev-server  saving…` | `saving…` quiet |
| saving, rejected | `    desktop  rejected · machine unavailable` | `desktop  rejected` / `  machine unavailable` | outcome and reason ember |
| saving, not sent | `    desktop  not sent · input needs a nonnegative price` | `desktop  not sent` / `  input needs a` / `  nonnegative price` | as above |
| saving, not sent, unread | `    desktop  not sent · could not read current prices: machine unavailable` | `desktop  not sent` / `  could not read` / `  current prices:` / `  machine unavailable` | as above |
| saving, unconfirmed | `    desktop  unconfirmed · request outcome unknown` | `desktop  unconfirmed` / `  request outcome` / `  unknown` | as above |
| saving, unconfirmed, echo | `    desktop  unconfirmed · price acknowledgement differs from request` | `desktop  unconfirmed` / `  price acknowledgement` / `  differs from request` | as above |

**status row**

| surface | wide | 28-column window | role |
|---|---|---|---|
| question (close_status.go:142, status.go:31) | `use this reset for me@example.com · Personal · pro? [y/n]` | never fits: the refusal below | gold |
| question refused (status.go:264) | `enlarge to confirm [n cancels]` | `enlarge to confirm [n cance…` | gold |
| sending (close_status.go:145) | `using reset for me@example.com · Personal · pro…` | `using reset for me@example.…` | quiet |
| receipt (usage_details.go:263, :273) | `reset confirmed · me@example.com · Personal · pro` | `reset confirmed · me@exampl…` | ink |
| receipt (usage_details.go:265, :273) | `no banked reset available · me@example.com · Personal · pro` | `no banked reset available ·…` | ink |
| receipt (usage_details.go:267, :273) | `no allowance eligible for reset · me@example.com · Personal · pro` | `no allowance eligible for r…` | ink |
| receipt, other outcome (usage_details.go:255, :273) | `reset outcome unknown · me@example.com · Personal · pro` | `reset outcome unknown · me@…` | ink; not reachable today, since the client refuses any other outcome and a failure reads `error · reset outcome unknown · …` in ember |
| failure, sent (usage_details.go:255, :271) | `error · reset outcome unknown · me@example.com · Personal · pro` | `error · reset outcome unkno…` | ember |
| failure, not sent (usage_details.go:258, :271) | `error · nothing was sent · review fresh details · me@example.com · Personal · pro` | `error · nothing was sent · …` | ember |
| failure, offer changed (usage_details.go:238) | `error · reset offer changed` | `error · reset offer changed` | ember |
| failure, claude handoff (session.go:571) | `error · could not open claude usage settings · use the address shown` | `error · could not open clau…` | ember |
| issue (status_sources.go:149) | `error · reset details unavailable` | `error · reset details unava…` | ember |
| issue (status_sources.go:101) | `error · usage unavailable` | `error · usage unavailable` | ember |
| issue (status_sources.go:134) | `error · huawei · usage history unavailable · machine unavailable` | `error · huawei · usage hist…` | ember |
| issue, price write (status_sources.go:141, usage_prices.go:276-285) | `error · desktop · price change rejected · machine unavailable` | `error · desktop · price cha…` | ember |
| issue, price write | `error · desktop · price change not sent · input needs a nonnegative price` | `error · desktop · price cha…` | ember |
| issue, price write | `error · desktop · price change unconfirmed · request outcome unknown` | `error · desktop · price cha…` | ember |
| refusal, price field (usage_prices.go:127, fold.go:280) | `error · input needs a nonnegative price` | `error · input needs a nonne…` | ember |
| refusal, price field | `error · output needs a nonnegative price` | `error · output needs a nonn…` | ember |
| refusal, price field (changed: 22 below) | `error · cache read needs a nonnegative price` | `error · cache read needs a …` | ember |
| refusal, price field (changed: 22 below) | `error · cache write needs a nonnegative price` | `error · cache write needs a…` | ember |
| receipt, price saved (new) | `price saved · gpt-5.3-codex-spark` | `price saved · gpt-5.3-codex…` | ink |
| receipt, price cleared (new) | `price cleared · gpt-5.5-codex` | `price cleared · gpt-5.5-cod…` | ink |

**keys row**

| surface | wide | 28-column window | role |
|---|---|---|---|
| quota, codex, two or more resets | `enter use a banked reset…  tab next banked reset  ←→ step view  ↑↓ jk account  ctrl-r refresh  ? keys  esc close` | `? keys  esc close` | keys bold, labels quiet |
| quota, codex, one reset | `enter use a banked reset…  ←→ step view  ↑↓ jk account  ctrl-r refresh  ? keys  esc close` | `? keys  esc close` | keys bold, labels quiet |
| quota, claude | `enter open claude usage settings  ←→ step view  ↑↓ jk account  ctrl-r refresh  ? keys  esc close` | `? keys  esc close` | keys bold, labels quiet |
| quota, nothing to enter | `←→ step view  ↑↓ jk account  ctrl-r refresh  ? keys  esc close` | `? keys  esc close` | keys bold, labels quiet |
| quota, one account, nothing to enter | `←→ step view  ctrl-r refresh  ? keys  esc close` | `? keys  esc close` | keys bold, labels quiet |
| quota, codex, two or more resets, an issue | `enter use a banked reset…  tab next banked reset  ←→ step view  ↑↓ jk account  ? keys  esc close  f2 issues` | `? keys  esc close  f2 issues` | keys bold, labels quiet; `f2 issues` quiet |
| quota, reset details unavailable (its issue) | `←→ step view  ↑↓ jk account  ctrl-r refresh  ? keys  esc close  f2 issues` | `? keys  esc close  f2 issues` | as above |
| quota, asking (usage_details.go:288-289, keys.go:756-787) | `n cancel  y use reset` | `n cancel  y use reset` | unchanged |
| quota, asking, an issue | `n cancel  y use reset  f2 issues` | `y use reset  f2 issues` | unchanged |
| quota, sending (usage_details.go:283-285) | (none) | (none) | no key acts |
| quota, sending, an issue | `f2 issues` | `f2 issues` | quiet; `f2` is the status row's (`status.go:380-392`) |
| spend, model row with a price | `enter set price…  x clear price  1–4 24h/7d/30d/90d  m machine  p provider  a account  ←→ step view  ? keys  esc close` | `m machine  ? keys  esc close` | keys bold, labels quiet |
| spend, model row | `enter set price…  1–4 24h/7d/30d/90d  m machine  p provider  a account  ←→ step view  ↑↓ jk row  ? keys  esc close` | `m machine  ? keys  esc close` | keys bold, labels quiet |
| spend, other row | `1–4 24h/7d/30d/90d  m machine  p provider  a account  ←→ step view  ↑↓ jk row  ctrl-r refresh  ? keys  esc close` | `m machine  ? keys  esc close` | keys bold, labels quiet |
| spend, one machine, no account read, no rows | `1–4 24h/7d/30d/90d  p provider  ←→ step view  ctrl-r refresh  ? keys  esc close` | `? keys  esc close` | keys bold, labels quiet |
| spend, model row with a price, an issue | `enter set price…  x clear price  1–4 24h/7d/30d/90d  m machine  p provider  a account  ? keys  esc close  f2 issues` | `? keys  esc close  f2 issues` | keys bold, labels quiet; `f2 issues` quiet |
| spend, model row, an issue | `enter set price…  1–4 24h/7d/30d/90d  m machine  p provider  a account  ←→ step view  ? keys  esc close  f2 issues` | `? keys  esc close  f2 issues` | as above |
| spend, other row, an issue | `1–4 24h/7d/30d/90d  m machine  p provider  a account  ←→ step view  ↑↓ jk row  ? keys  esc close  f2 issues` | `? keys  esc close  f2 issues` | as above |
| price fold, editing | `enter save  tab next field  ctrl-u clear field  esc cancel` | `enter save  esc cancel` | keys bold, labels quiet |
| price fold, editing, a refusal | `enter save  tab next field  ctrl-u clear field  esc cancel  f2 issues` | `esc cancel  f2 issues` | as above; `f2 issues` quiet |
| price fold, waiting | `esc close` | `esc close` | keys bold, labels quiet |
| price fold, waiting, a machine already failed | `esc close  f2 issues` | `esc close  f2 issues` | as above; `f2 issues` quiet |
| price fold, a machine failed (its issue) | `enter retry  esc close  f2 issues` | `esc close  f2 issues` | as above |
| `?` shown | `esc back` | `esc back` | keys bold, labels quiet |
| `?` shown, an issue | `esc back  f2 issues` | `esc back  f2 issues` | as above; `f2 issues` quiet |

**`?` lists**

| surface | wide | 23 cells | role |
|---|---|---|---|
| quota | `enter use a banked reset…` / `tab next banked reset` / `←→ step view` / `↑↓ jk account` / `pgup pgdown scroll` / `ctrl-r refresh` | `enter use a banked` / `      reset…` / `tab next banked reset` / `←→ step view` / `↑↓ jk account` / `pgup pgdown scroll` / `ctrl-r refresh` | key bold, label quiet |
| quota, claude cursor | `enter open claude usage settings` | `enter open claude usage` / `      settings` | as above |
| spend | `enter set price…` / `x clear price` / `1–4 24h/7d/30d/90d` / `m machine` / `p provider` / `a account` / `←→ step view` / `↑↓ jk row` / `pgup pgdown scroll` / `ctrl-r refresh` | `enter set price…` / `x clear price` / `1–4 24h/7d/30d/90d` / `m machine` / `p provider` / `a account` / `←→ step view` / `↑↓ jk row` / `pgup pgdown scroll` / `ctrl-r refresh` | as above |

**where the sheet settled the plan** (accepted by the parent 2026-12-09; the
sections above now say the same):

1. below 62 cells the countdown has six cells: a passed refill reads `passed`, not `12m ago`; a countdown over six cells keeps its first unit (`12d`).
2. `disabled` is eight cells; it overhangs the five-cell percent cell into its blank track.
3. a row's note takes its own line when it does not fit after the row: quota below 70 cells (58 + `  28% usable`), spend when 68 + the note exceeds the body, and at 23 always. spend keeps `your price`, `partial` and `not kept` at 23, as rule 5 needs.
4. a narrow spend label takes the cells its value leaves (`w − 1 − value`) and is cut with `…`, so the value ends at the body's right edge and `  of it reasoning` and most models stay whole. the plan's `w − 9` label and `1 + 8` cost cell hold only values of eight cells or fewer; `no answer` is nine and `not counted` eleven.
5. heads `refills` and `at` show at 62 and wider; from 40 to 61 the legend is one line without heads.
6. ` …` follows the last identity part kept; with none kept nothing follows the name, which would read as cut. an age that cannot share the name line wraps to the next line's right edge.
7. the banked line states its age only when staler than the account's (rule 4). its age is the older of the count's reading (`CountAt`) and, while an expiry or `no expiry` is shown, the expiry's (`ExpiryAt`); the band ages each (`usage.go:558`, `:572`). the plan's banked line names only the count.
8. the year joins a date outside this year on the banked and range lines too. a date with its clock wraps as one word. a row's clock never takes one: `jan 4 2027` is ten cells against the clock's nine, and the countdown beside it fixes the date.
9. hints are `keyHints` as it stands (`keys.go:756-787`), fed by the one `usageKeys` case the plan allows: `?` and `esc` are kept, reserved first and drawn last; `enter` is the first ranked hint and the rest follow in the key table's order, each while it fits in what the kept pair leaves. an issue's `f2 issues` takes its eleven cells first (`layout.go:61-66`, `status.go:505-513`). `←→ step view` precedes `↑↓` so spend keeps it at 120 without an issue. at 28 columns the kept pair leaves nine cells: `enter` shows from 44 columns for a banked reset and 35 for a price, and only `m machine` joins the pair, on spend without an issue.
10. `esc` reads `close` on the page, `back` while `?` is shown, `cancel` while a price is typed. `enter set price…` carries §17's ellipsis: it opens a form before anything is sent.
11. `x` heads its lines `clear price · saves to …`; all saved reads `price cleared · <model>`.
12. the `?` list shows the keys that act now, one per line in the key table's order, which is also the hints' rank, drawn as a hint is (`appendHint`, `keys.go:789-794`), plus `pgup pgdown scroll`, which no hint row carries (`page` is the plan's word for the whole surface). it leaves out `?` and `esc`: the keys row names them while the list is shown (`esc back`), and `esc close` beside it would give one key two labels on one screen. a pair of arrows shows its letters (`↑↓ jk`, as `keys.go:404`); the leaving key shows `esc` alone (`keys.go:259`, `usage_details.go:297`). the title stays above it.
13. nothing counted: the total reads `reading…` while a machine reads, else `no answer`, and no section but `by machine` follows. under an account filter `by machine` holds one machine, so it is not drawn. that machine sets the window it is compared with, since `counted` (`usage_spend_sources.go`; `accept` in `usage_history_sources.go:168-185` at the baseline) passes over every other machine before it takes the first window: it is never `not counted`, and `no answer` means it did not answer.
14. an account is the host's profile label (`work`; `gateway/usage_history.go:62-66`), not an address. it implies its machine and provider, so with one set the range line shows only `only <account> on <machine>`.
15. `could not read all history for`: `Incomplete` marks an account read in part (`usagehistory/store.go:132-148`), not a missing one. the mismatch note says `range`, spend's word; `window` is quota's.
16. an hour row reads its bucket's start (`14:10`); the host cuts the 24h range to the minute (`gateway/usage_history.go:175-177`).
17. a ready account with no window draws a quiet `—` at the gauge column, as the band does.
18. settled by the parent: a page with a label longer than two characters (`30d`, `90m`, `150m`, `100d`; `quotaDuration`, `usage_report.go:102-113`) widens the label cell on every row to that label plus one blank, and the gauge gives up the difference, so the gauge keeps one column and no label touches it or is cut.
19. the narrow price fold starts at the body's first cell, its notes and reasons at 2. a saving line puts two spaces after the machine, as the plan writes it.
20. a bar is rounded to the nearest half cell, and is at least a half for any cost: 19.7 cells draws 19½ (`━━━━━━━━━━━━━━━━━━━╸`), 2.59 draws 2½ (`━━╸`).
21. a single day reads `wed dec 09`: the weekday and the padded day keep the day column ten cells wide, as the approved frames draw it. a run keeps the padding and drops the weekday (`dec 03 – dec 04`, as the plan writes it), so two weekdays never crowd the 22-cell label. the range line and notes read `dec 9`.
22. a refusal names its field as the fold labels it: `cache read` and `cache write` lose ` (optional)` (`usage_prices.go:25`, `:127`), which the fold's `uses the input price` replaces. `input` and `output` read as now.
23. `tab` reads `next banked reset`: rule 6 keeps a bare `reset` from standing for the credit beside `refills`. the plan's key table says `next reset`. `y use reset` and the question keep theirs; that code moves untouched.

## structure

`internal/sessionui` only, plus docs. no wire, gateway or android change.

| owner | file | contract |
|---|---|---|
| projection | `usage.go` | `usageRows` fills `windows`; the demand rule is one function. pure given `now` |
| gauge | `usage.go` | one cell rule for band and page |
| report | `usage_report.go` (new) | `ConversationUsageLines`, `codexQuotaWindows`, `claudeQuotaText`, `quotaLocalTime`, `quotaDeadline`, `quotaAge`, `quotaDuration`, `quotaAccount`: moved, not edited |
| page | `usage_page.go` (new) | open, close, the view step, the cursor's move and the scroll, the keys both views share, the title, the page's lines, and the text helpers both views use (packing, words, dates, significant digits) |
| quota | `usage_quota.go` (new) | `quotaLines`, the offer and review unions, the reset guards moved from `usage_details.go`, the quota view's own keys |
| spend | `usage_spend.go` (new) | `spendView`, `spendLines`, the spend view's own keys, `spendDollars` |
| sources | `usage_spend_sources.go` (was `usage_history_sources.go`) | `loadSpend`, `acceptSpend`, `source`, `counted`, the cost-first model order. the clock is a parameter (`m.now`), not `time.Now()` |
| prices | `usage_prices.go` | `priceFold`, parse, change, write, accept, failure |
| shell | `fold.go`, `keys.go`, `layout.go`, `pointer.go`, `status_sources.go`, `close_status.go`, `session.go` | `foldUsage`; one `usageKeys` case; the page's demand; price-write issues while the fold is on its saving lines |

delete, with no successor: `usage_details.go`, `usage_detail_view.go` and
`usage_history.go` as files · `quotaText`, `codexQuotaText`, `quotaGrantTerms`,
`quotaWindow` (the func), `quotaDetailsHeader`, `scrollQuotaDetails`,
`moveQuotaProfile`, `openUsageTab` · `usageCost`,
`window`, `usageMachineKeys`, `picking`, `allMachines`, `byTime`, `showKeys`
(the history view's legend; the page's own `showKeys` is its `?` list),
`windowMismatch` as a stored field · `usageWindowLines`, `priceScreen`, `priceModels`, `priceModel`, `priceWindow`, `existing`, the name
field, `e`, `r`, `n` on the price screens (pr 4) · `quotaDetails.offset` and
the history `offset` become the page's one scroll position · the keys `h`, `n`, `c`,
`tab` as a toggle · the two fold kinds.

docs, after green: architecture "Desktop usage" (the `shift-u` paragraph and
the details bullets) · `managed-session-references.md:65` · the `shift+u`
sentence in `managed-terminal-controls.md:19` · design language §17 (the row
grammar, `╌`, the ledger marks, the two words of rule 6) · the band's column
table in architecture (`:2357`, `:2359`).

## work split

one go package, shared files: code has one owner and runs in order. three
lanes touch no production go file and run beside it.

| lane | owns | starts |
|---|---|---|
| code | every `internal/sessionui` file, the permanent tests among them | at once, one pr at a time |
| content | the sheet in this file | at once |
| journeys | temporary tests, the fixture fleet | at once, red against the baseline |
| docs | the four docs above | after green |

four prs, each a complete hard cut that leaves one working page:

1. **projection.** `windows`, the two unions, the shared gauge rule, the
   demand rule, the report's move, the band table test. one visible change:
   the band's two heads.
2. **quota view.** `foldUsage`, the title, `quotaLines`, offer and review
   unions, the page's demand. deletes the sentence screen. `spend` draws
   today's body under the new title, less its `n` key.
3. **spend view.** `spendLines`, the row cursor, `m` stepping, `source`,
   `counted`, cost-first order. deletes the dump, the picker, the toggle and
   the in-body legend. `c` still opens today's price screens.
4. **price fold.** deletes the price screens and `c`.

## gate

macbook. journeys are in process: the real `model`, a real `fleetclient.Client`
against an `httptest` fleet serving fixture json for profile usage, reset
prepare, redeem, usage history and price; key messages through `Update`;
assertions on the painted frame. no provider account is read. the harness is
new work (`create_prompt_test.go` starts a server but drives no frame): a
`fleet.Local` with fleet id, config revision, machine and quota profiles · a
peer for the redeem machine · `usageFleet` and `usageRevision` set ·
`ground.raise` set · `tea.Batch` unrolled · a fixed clock.

1. **red.** each journey fails on the baseline for its stated reason.
   - `shift-u` paints every account; each window is one row; all gauges share a column.
   - with a 23-cell body no line is over 23 cells and no row wraps.
   - `↑↓` moves the cursor by account and the page follows it.
   - a 0% own window puts `used up` on the name line; a stale account is quiet with its age.
   - fable above twice the week draws `usable` and the dashed cells.
   - a claude cleared refill is blank; an unknown one is `—`; a passed one reads its age.
   - the cursor's codex account lists its resets in the block; `tab` moves the mark; `enter` asks; `y` sends exactly the marked grant.
   - a marked reset that expires hands the mark to the next; `enter` still acts.
   - with the fold open, expiry detail is requested for every codex account not in conflict.
   - `←→` steps views and is refused while asking; `shift-u` again opens on quota; spend kept its range and did not read twice.
   - spend paints the first frame before any machine answers, each machine `reading…`.
   - a machine that fails reads `no answer`, adds nothing and marks no day; the rest total.
   - models are ordered by cost; an unpriced model reads `no price`; estimated costs carry `≈`; each note appears once.
   - `1–4`, `m`, `p`, `a` rename the range line in the same update; `m` off an account's machine clears the account.
   - `enter` on a model opens the fold with shared values, `mixed` where machines differ; `1` types into the field and does not change the range.
   - a valid save closes the fold and the row reads `your price`; an invalid field refuses with its reason.
   - one failing machine keeps the lines; `enter` resends identical bytes to it alone; `esc` leaves `your price on 2 of 3`.
   - `x` clears a price with no question.
2. **green.** all journeys and the permanent tests pass. `scripts/check` passes.
3. **preservation**, passing before and after: the `u` band below its head
   row, and its reveal ·
   the summary line (the temporary byte test) · the `/usage` report · the reset question's words and its
   refusal after a changed offer · the receipts and their status issues · the
   claude address and its handoff · usage-history status issues · the pointer
   on the view names · android's usage history (untouched wire).
4. **timing.** the built binary in a private `tmux -L` server against the
   same fixture fleet (dev-server's `scripts/rehearse-worktree` was retired). input to first
   matching frame, ten samples each, monotonic clock, ≤ 10 ms polling:
   `shift-u`, `↓`, `→`, `3`, `m`, `enter` on a model, a typed digit, `enter` to
   `saving…`. the maximum plus sampling uncertainty is under 400 ms.
5. **look.** the owner reads both views in ghostty at full width and beside a
   session: gauges, `╌`, bars, the raise and lip. not run by an agent.
6. **refactor.** remove duplicate logic. measure `git diff --numstat 8d8425cd
   -- 'internal/sessionui/*.go' ':!*_test.go'`. the four prs together are net
   negative; the six usage files are 2,200 lines today and an estimate, not a
   promise, is 300 to 600 fewer.
7. **finish.** delete the journeys and the fixture fleet. save named frames,
   inputs and timings outside scratch, reopen and hash them. report checks and
   teardown separately.

## decisions

owner, 2026-12-09 ("lgtm" to the proposal): two views named `quota` and
`spend` · every account on one long page, nothing opened by the cursor but its
action · `m` steps through machines; the checklist goes · the price is set in
place · prices stay per machine.

owner, 2026-12-09 ("lgtm" to this plan and its four questions, each as
recommended): `esc` during a price save stops waiting, closes and reads again
· a price whose model has no records in 90 days is not listed · the
old-gateway retry (in `loadSpend`, `usage_spend_sources.go`) stays until every host is
current · the band's heads are renamed (rule 10).

mine, open to veto: the forecast is out (rule 3) · the reset question and its
guards are moved untouched · `x` asks nothing · `?` lists keys from the key
table · the `codex` meter shows only when it differs from the own windows ·
the mark falls to the first selectable reset when its own expires.

build rulings, 2026-12-09, mine, open to veto. the content designer and the
journey authors found gaps; each is settled in the section it belongs to and
listed under the content sheet: the scroll rule and `pgup`/`pgdown` · hints
through `keyHints` unchanged, so `enter` is not shown in a 28-column window ·
`passed` in the six-cell countdown · the label cell widening for long lengths
· notes on their own line when they do not fit · spend's wide form from 68
cells · an account named by its profile label · the reworded notes · typing
rules in the price fold · the band byte test made temporary and a gauge table
test made permanent.

build rulings, 2026-12-10, mine, open to veto, each settled in its section:
an empty range still draws a marked machine and the two notes the empty line
cannot say · the range line follows the counted window · three significant
digits round before the unit · an hour run across midnight reads its bucket
starts · the viewer's zone is read once, when the model is built, so no key
waits on a file (rule 7) · a held reset offer stays shown and spendable while
it is read again · the numbers table test is permanent · the price fold's
`esc`, `x`, `ctrl-r`, row and short-body rules above.

## trade-offs

- `m` cannot pick a subset. an absent machine costs one row instead.
- a model cannot be priced before it has a record. a price set later still
  covers older records, because prices apply when history is read.
- two machines that differ show `mixed`, not both values. the per-machine
  price list is gone; `m` to one machine shows its value.
- the undercount from unpriced records is one note, not a mark on every row.
  a day made mostly of unpriced records looks cheap until the note is read.
- a machine that did not answer no longer marks every day `partial`.
- below 62 cells a passed refill reads `passed` and loses how long ago; a
  countdown over six cells loses its second unit.
- in a 28-column terminal the keys row has room for `?`, `esc` and little
  else; `enter` still acts and the `?` list names it.
- `usable` is twice the week's last reading even when that week's refill has
  passed, as the band's underline is.
- `esc` during a price save loses the failure reasons, and a write that lands
  late shows only on the next refresh.
- a price whose model has no records in 90 days cannot be seen or cleared on
  the page. it changes no number and stays in that machine's `usage-prices.json`.
- the band's weekly head overhangs its column by one cell.
- the long page scrolls on a short window. nothing is hidden behind a key.
- one function builds the band's three windows and the page's list, as two
  shapes: the band's stay as they are so its bytes cannot drift. the `/usage`
  report keeps its own sixty lines for the same reason.
- the page demands expiry detail for every codex account while it is open:
  one host prepare each, about once a minute.
- journeys run in process, not through the outer terminal. the look and the
  timing are checked on the built binary; nothing else is.
- property tests replace the tla model the brief asked for (owner,
  2026-12-07). they sample walks; they do not cover every reachable state.
- fivefold fewer lines is not reachable: the reset guards, per-machine price
  writes and retention coverage keep their branches.
- deleting the journeys leaves the permanent tests and saved evidence.

## non-goals

the `u` band beyond its two heads · the summary line · the `/usage` report ·
the old-gateway retry in the spend loader · the wire, the
gateway and the quota projection on the host · android · fleet-owned prices ·
a forecast · mouse beyond the view names · antigravity in spend · remembering
the last view · adding a price by model name.

## follow-ups to record at merge

- prices owned by the fleet, one value per model: deletes `mixed`, partial
  saves and retry.
- normalised windows on the wire, so the phone draws the same rows and the
  report can read them.
- the `/usage` report in the page's words.
- delete the old-gateway retry once every host is current.
