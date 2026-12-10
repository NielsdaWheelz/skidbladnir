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
▌       5-hour limit reset · expires jan 14 09:00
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
- a blank line separates blocks and sections, always. a page taller than the
  body follows the cursor: the cursor's block whole when it fits, else its top.
  `↑ n more` and `↓ n more` take the first and last body line.
- `?` swaps the body for the view's keys, one per line, generated from the
  view's key table. `?` or `esc` returns.
- spend keeps its range and filters while the browser runs, as now. it reads
  when first entered after `shift-u`, and on `ctrl-r` or a filter key. stepping
  between views does not read again. replies are accepted on either view.

| key | quota | spend |
|---|---|---|
| `↑↓` `jk` | account | row |
| `pgup` `pgdown` | half a body | half a body |
| `←→` | step view | step view |
| `enter` | use a banked reset… · open claude usage settings | set price (model rows) |
| `tab` | next reset (two or more) | — |
| `x` | — | clear price (a model row with one) |
| `1–4` | — | 24h/7d/30d/90d |
| `m` `p` `a` | — | machine · provider · account, each a cycle |
| `ctrl-r` | refresh | refresh |
| `?` | keys | keys |
| `esc` `U` `q` | close | close |

a hint appears only while its key acts. `enter` leads the row.

## quota view

**projection.** `usageRows` (`usage.go:115`) also fills `windows`, every
window the page draws. `week`, `five` and `fable` are built exactly as now and
the band reads only them. the report keeps its own formatters.

| provider | own windows (meter `""`) | named meters |
|---|---|---|
| codex | `FiveHour`, `SevenDay` | every `Meters[i]`, its windows shortest first. the meter labelled `codex` is left out when each of its windows equals an own window in length, percent and refill |
| claude | `FiveHour`, `SevenDay`. a window with a `Reset` and no amount is kept (the band's `claudeWindow` drops it) | `fable`: `FableSevenDay` |
| antigravity | — | one per bucket, no length |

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
| indent | 2 | 2 | 0 | |
| label | 6 | 3 | 3 | `5h`, `7d` (`quotaDuration`); blank without a length. wide: a named meter's rows indent 2 inside the cell. narrower: its heading indents 1 |
| gauge | 24 | `min(24, w−17)` | `min(24, w−15)` | below |
| percent | 5 | 5 | 5 | `62%`; `—` unknown; the amount for a balance without a scale; `disabled` |
| countdown | 3 + 7 | 1 + 6 | 1 + 6 | `displaytext.Countdown`; ink at 0% unless quiet |
| clock | 2 + 9 | — | — | `17:23` today · `mon 19:10` within 7 days · `jan 2` later; blank once passed |
| note | 2 + text | own line under the row | own line | `28% usable` |

**gauge**: the band's cell rule, extracted and shared: `scaled`, heavy `━`, half
`╾`, light `─`, stem `┷ ┵ ┴` at `clamp(⌈time left ÷ length × cells⌉ − 1)`, the
plain path (`═`, `╧`, whole cells). no stem without a length or after the
refill passed. unknown amount: blank track. fable only: cells between `usable`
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
| no accounts declared | `no quota profiles` (`usageDeclarationState`) |
| nothing read yet | title only; rows arrive with the first read |

**banked line** (codex, ready): none at a count of 0 · `banked resets unknown`
without a count · else `2 banked resets · next expires dec 30`, or
`· no expiry`, or `· expiry not read yet` (not known, or passed). the count is
ink. ` · 3h old` when the count's stale age differs from the account's.

**facts**: the band is not drawn under the fold, so the page supplies the
demand itself: one `quotaDemand` per codex account not in conflict, built by
the band's own rule (`usage.go:397-403`, extracted), handed to `refreshUsage`
as `bankedReads`. each costs the host one prepare per read, about once a
minute. the cursor's codex account is also prepared (`prepareQuotaDetails`,
unchanged).

**resets** (cursor, codex, count above 0):

| offer | drawn |
|---|---|
| reading | `› reading reset details…` quiet |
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
  ` · only dev-server` · ` · only claude` · ` · only me@work.example on macbook`.
  24h reads `24h  dec 8 15:00 – dec 9 15:00`.
- **total**: cost, bold, to the cent · `35,040,000,000 tokens · 750 sessions`
  quiet (narrow: its own line, compact). ` · reading…` while a machine is unread.
- **sections**, in order: `by machine` (two or more counted or marked) ·
  `by model` · `by kind` · notes · `by day` (`by hour` for 24h), newest first.
- no records: `no usage in this range`, or `no usage in the history that is
  kept` when retention cuts the range. no sections.

| cell | wide (≥ 62) | narrow | content |
|---|---|---|---|
| label | 22 | `w − 9` | `…` when cut. a model's provider is prefixed only when two rows share a label |
| bar | 2 + 24 | — | cost ÷ the section's largest cost; `━`, half `╸`; at least a half for any cost |
| tokens | 2 + 7 | — | three significant digits: `5.74B`, `784M`, `92.4M` |
| cost | 2 + 9 | 1 + 8 | `$18.66` under $100, whole dollars with separators above, `<$0.01` (`usageDollars` keeps its rounding); `≈` when part is estimated (`Reported < Records − Unpriced`); `no price` with records and no cost; `—` with no records |
| note | 2 + text | — | below |

| row | marks |
|---|---|
| machine | `reading…` quiet · `no answer` ember, with the status issue as now · `not counted` ember when its window differs |
| model | `your price` · `your price on 2 of 3` (from each counted machine's `PriceOverrides`) |
| kind | `input`, `output`, `  of it reasoning`, `cache read`, `cache write`; counts only |
| day | `partial` · `not kept` (`usageCoverage.bucket`). a run of empty days with equal coverage is one row, `dec 03 – dec 04` |

- **counted**: a machine is counted when it answered, its window equals the
  first answered machine's (recomputed on every reply, as `accept` does now),
  and, under an account filter, it is that account's machine. only counted
  machines add to totals. every machine in the filter is still read, so `a`
  can cycle.
- **order**: machines in fleet order · models by cost, largest first; unpriced
  last by tokens · days newest first.
- **notes**, each once, only when true: `≈ partly estimated from token counts` ·
  `cost leaves out 7,500 of 390,000 records with no price` · `includes $74.40
  speed premium` · `dev-server keeps history from nov 19` · `macbook is missing
  me@work.example` · `desktop answered for a different time window`.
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
  they differ; `unread` when a machine's prices were not read. an untouched
  field keeps each machine's own value (`usagePriceSave.change`, unchanged).
- targets are the machines in the filter, as now.
- while the fold is open its keys are the only keys: `0–9 . ,` type ·
  `backspace` · `tab` `↓` next, `shift-tab` `↑` previous · `ctrl-u` clear field
  · `enter` save · `esc`. `editText` (`keys.go:46`) takes only those characters.
- a refusal (`input needs a nonnegative price`) is the fold's problem line
  (`fold.go:280`), as now.
- saving replaces the fields with one line per target: `macbook  saved` ·
  `dev-server  saving…` · `desktop  not sent · <reason>` ember (`failure`'s
  three outcomes: rejected, not sent, unconfirmed).
- all saved: the fold closes, the page reads again, the status row reads
  `price saved · <model>`.
- any failed, once every target has answered: the lines stay and the page does
  not read again. `enter` retries the failed machines (`writeUsagePrices(true)`:
  a request already sent goes again as the same bytes; one never built is
  built then).
- `esc` at any time stops waiting, closes the fold and reads the page again.
  the row then says what each machine holds (`your price on 2 of 3`). a late
  reply is dropped.
- `x` clears the model's price on the targets: the fold opens straight on the
  saving lines. no question.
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

type review interface{ isReview() }         // sealed
type reviewNone struct{}
type reviewAsking struct{ quotaConfirmation }
type reviewSending struct{ quotaConfirmation }

// usage_spend.go
type source interface{ isSource() }         // sealed; one per machine read
type sourceReading struct{}
type sourceReady struct{ page api.UsageHistory }
type sourceFailed struct{ err error }

type priceFold interface{ isPriceFold() }   // sealed
type priceClosed struct{}
type priceEditing struct{ draft usagePriceDraft } // four fields
type priceWriting struct{ save *usagePriceSave }  // in flight, saved or failed per machine

func quotaLines(rows []usageRow, cursor string, o offer, width int, plain bool, now time.Time) []block
func spendLines(s spend, width int, now time.Time) []block
func counted(sources map[string]source, filter filter) (page api.UsageHistory, marks map[string]string)
```

| machine | states | leaves by |
|---|---|---|
| review | none → asking → sending → none | `enter` on the marked reset · `y` passes the check → sending, fails → none with `reset offer changed` · `n` `esc` → none · a contradicting usage read → none · the reply → none with its receipt |
| offer | none → reading → ready or failed | cursor on a codex account with a count · the reply for the current generation · a cursor move → none · once a minute, or at a grant's expiry, → reading · frozen while asking or sending |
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
- **never rebuilt.** a price request that was sent is resent as the same bytes.
- **fit.** for every width from 23 to 200: no line is wider than the width, no
  word is cut except a label ending in `…`, and the gauge starts in the same
  column on every row of the page.

two table tests on the model:

- **spends what was shown.** each of profile, account labels, count, order,
  machine, seat and grant, changed between `enter` and `y`, makes `y` refuse
  with `reset offer changed`; unchanged, the request equals the confirmation.
- **band.** the band and summary line equal bytes captured from the baseline
  for fixed fixtures at 69, 78, 100 and 120 columns, the two heads aside.

## content

the content designer completes this sheet before red: every string either view
prints, at 120 and at 23 cells. journeys assert the sheet. good copy here is
lowercase, literal, the user's word and not the code's, a number with its
unit, and no sentence where a cell will do.

| surface | good | not |
|---|---|---|
| view names | `quota` · `spend` | `now` · `history` |
| legend | `━ quota left ┴ time left` · heads `refills`, `at`; two lines at 23 cells | a legend per row |
| row | `5h ━━━┷━───  62% 2h 13m` | `5h · 62% left · refills 2026-12-09 17:23:00 -08:00 PST · in 2h 13m · 2m old` |
| empty allowance | `work  used up until 15:51` · narrow `work  used up` | a 0% row under a healthy-looking one, unexplained |
| fable cap | `28% usable` | `the week funds 28%` |
| age | `2m old` once · `3h old` muted | an age on every line |
| banked | `2 banked resets · next expires dec 30`; narrow: two lines | `banked resets: 2 · 3m old` then a timestamp line |
| reset | `› weekly limit reset · resets your weekly usage now · expires dec 30 15:10`; narrow: one part a line, indented 2 under the mark | a second screen to read the details |
| question | `use this reset for <account>? [y/n]`, as now | a new question |
| receipts | `reset confirmed · <account>` and the rest, as now | new outcome words |
| total | `≈$32,625.00   35,040,000,000 tokens · 750 sessions` | `35040000000 tokens` |
| cost | `≈$2,474` · `no price` · `—` | `$2474.22 priced subtotal · reported + estimated · no known rate for 0 of 27600 records` |
| machine | `huawei   no answer` | a page that waits for it |
| notes | `cost leaves out 7,500 of 390,000 records with no price`; narrow: wrapped by words | the same words on every row |
| filters | `30d  nov 10 – dec 9 · only dev-server` | `all providers · all accounts` |
| price | `price · usd per million tokens · saves to macbook, dev-server` | a list screen, then a form screen |
| price row | `your price` · `your price on 2 of 3` | a results screen |
| hints | `enter use a banked reset…  tab next reset  ↑↓ jk account  ←→ step view` | a legend in the body |

roles follow design language §17: bold names and keys, quiet labels and
identity, ink values, muted italic staleness, gold lip and marks, ember for
failures. the status row draws its question as now.

## structure

`internal/sessionui` only, plus docs. no wire, gateway or android change.

| owner | file | contract |
|---|---|---|
| projection | `usage.go` | `usageRows` fills `windows`; the demand rule is one function. pure given `now` |
| gauge | `usage.go` | one cell rule for band and page |
| report | `usage_report.go` (new) | `ConversationUsageLines`, `codexQuotaWindows`, `claudeQuotaText`, `quotaLocalTime`, `quotaDeadline`, `quotaAge`, `quotaDuration`, `quotaAccount`: moved, not edited |
| quota | `usage_quota.go` (new) | `quotaLines`, the offer and review unions, the reset guards moved from `usage_details.go`, the quota key table |
| spend | `usage_spend.go` (new) | `spendLines`, the row cursor, the spend key table, number formats |
| sources | `usage_history_sources.go` | load, `source`, `counted`, the cost-first model order. the clock is a parameter, not `time.Now()` (`:109`) |
| prices | `usage_prices.go` | `priceFold`, parse, change, write, accept, failure |
| shell | `fold.go`, `keys.go`, `layout.go`, `pointer.go`, `status_sources.go`, `close_status.go`, `session.go` | `foldUsage`; one `usageKeys` case; the page's demand; price-write issues while the fold is on its saving lines |

delete, with no successor: `usage_details.go`, `usage_detail_view.go` and
`usage_history.go` as files · `quotaText`, `codexQuotaText`, `quotaGrantTerms`,
`quotaWindow` (the func), `quotaDetailsHeader`, `scrollQuotaDetails`,
`moveQuotaProfile`, `openUsageTab`, `quotaDetails.offset` · `usageCost`,
`window`, `usageMachineKeys`, `picking`, `allMachines`, `byTime`, `showKeys`,
`windowMismatch` as a stored field · `usageWindowLines`, `offset`,
`priceScreen`, `priceModels`, `priceModel`, `priceWindow`, `existing`, the name
field, `e`, `r`, `n` on the price screens (pr 4) · the keys `h`, `n`, `c`,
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
   the summary line · the `/usage` report · the reset question's words and its
   refusal after a changed offer · the receipts and their status issues · the
   claude address and its handoff · usage-history status issues · the pointer
   on the view names · android's usage history (untouched wire).
4. **timing.** the built binary in a private tmux server
   (`scripts/rehearse-worktree`) against the same fixture fleet. input to first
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
old-gateway retry (`usage_history_sources.go:127`) stays until every host is
current · the band's heads are renamed (rule 10).

mine, open to veto: the forecast is out (rule 3) · the reset question and its
guards are moved untouched · `x` asks nothing · `?` lists keys from the key
table · the `codex` meter shows only when it differs from the own windows ·
the mark falls to the first selectable reset when its own expires.

## trade-offs

- `m` cannot pick a subset. an absent machine costs one row instead.
- a model cannot be priced before it has a record. a price set later still
  covers older records, because prices apply when history is read.
- two machines that differ show `mixed`, not both values. the per-machine
  price list is gone; `m` to one machine shows its value.
- the undercount from unpriced records is one note, not a mark on every row.
  a day made mostly of unpriced records looks cheap until the note is read.
- a machine that did not answer no longer marks every day `partial`.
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
