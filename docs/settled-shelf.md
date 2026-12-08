# pin the settled shelf

desktop terminal browser · spec and plan · baseline `cf61d3a8` (main after `v0.40.2`). replaces the fit-only dock of `v0.40.0`. the [window notices contract](desktop-window-notices.md) still governs status, catalog warnings and the footer.

## decisions

owner, 2026-12-08. each cost is under [costs accepted](#costs-accepted).

- settled is a region of the list, not a row in its flow. its bottom edge is fixed.
- the inline drawer stays (opened about half the time). door-only history is rejected.
- open state does not survive a restart. one flag serves all, group and search.
- under four list-body lines the shelf is absent. `shift+r` still reaches history.
- any open fold reduces the shelf to its heading. the chats return when the fold closes.
- no count flash. the count ticks and the existing five-second `undo settle` caption is the feedback.
- every row's text starts on the name lane. the gutter fix covers all row kinds and lands first.
- heading: column 2, quiet bold label, plain quiet count, no chevron, no group suffix.
- `x` keeps the [full-terminal close review](session-shortcuts.md) introduced on main. cancel restores the browser on the same shelf line and selected key.

## target

```text
 folded                      open, list body 8           rename fold open
 unassigned                  unassigned                  unassigned
 $  stock-gateway-reo…       $  stock-gateway-reo…       $  stock-gateway-reo…
 · ▸Codex · Personal         · ▸Codex · Personal        ▌· ▸Codex · Personal
                                                        ▌   name  hull-two
                            ▌settled 12
                                fix sidebar scro… 2h
                                port plate fille… 5h
 settled 12                     show 10 more             settled 12
 7d quota left …             7d quota left …             7d quota left …
```

vertical order: live work and pending changes → gap → shelf → usage → status → caption → keys. applies to the full browser and the 28-column list, in all, group and search. needs-input and agent history have no shelf.

## arithmetic

- **list body `B`**: the body after strip, tab bar and blank, before any fold and before usage. it depends on window size, tabs and stage only.
- **room** `R(B) = 0` when `B < 4`, otherwise `⌊B/2⌋`.
- **total `T`**: verified matches in scope, as counted today.
- **chats shown `k`**, open only: `T` when `T ≤ min(10, R−1)`; otherwise `min(10, R−2)` followed by the continuation `show n more`, `n = min(T, 35) − k`. folded, `k = 0` and there is no continuation.
- **shelf rows**: heading, `k` chats, optional continuation. at most `R` lines by construction.
- **shelf lines `s`**: `0` when `R = 0` or the view has no shelf; `1` while any fold is open (`fold.kind != foldNone` or `fold.lost != nil`); otherwise the number of shelf rows.
- **live lines**: `B − s`, shared by the list, any fold and usage exactly as the body is shared today. usage takes at most half of what the list and fold leave.
- **history entry** from the continuation is unchanged: it reads 35 rows and lands after the last shown chat, so `n` is exact.

## invariants

these hold while the browser is painted.

1. **bottom.** when `s > 0` the last shelf row is on the last line above usage. no key, refresh, fold or scroll moves it. it moves only with usage: a fold that hides usage (chat preview, usage pages) lowers it by the usage height.
2. **heading.** the heading is placed whenever `s > 0`. it is the first shelf line.
3. **budget.** `s ≤ max(1, R)`. a fold implies `s ≤ 1`.
4. **order.** placed lines increase with row index. every live line is above every shelf line. no row is placed twice.
5. **cursor.** with no fold open, the cursor's row is placed whenever its region has a line. under a fold the existing fold rules decide.
6. **scroll.** the scroll origin follows only a live cursor. while rows are hidden above, no line below the last live row is unused. this holds in every view.
7. **inert gap.** lines between the last live row and the heading carry no target.
8. **anchors.** an inline fold anchors to a placed live row. the shelf's chat preview, verified open and restore, and global controls use foot folds. visibility and row actions belong to full history.
9. **one order.** up and down walk live rows, heading, chats, continuation, one step each.

## structure

client only. wire, storage, settings and catalog reads do not change. three owners, each with a narrow contract.

| owner | contract | where |
|---|---|---|
| rows | when `R > 0` and the view is all, group or search, `m.rows` ends with the shelf rows above. row count is a pure function of catalog, view, flag and `R`. | `savedBrowserRows`, `openScopedHistory` in `browser_saved.go` |
| frame | `chrome()` subtracts `s` from the body before fold and usage, so `frame.body` means live lines and every existing fold and usage rule holds unchanged. `viewport()` places live rows only. `frame()` appends the shelf placements at lines `body … body+s−1` after composing any fold, and `tableLines` allocates `body + s` lines. | `layout.go`, `fold.go` (`foldRoom`) |
| paint | one gutter for every row: lip, sign or attention, `1 + 2·depth` blanks, one disclosure cell, text. the heading paints label and count as separate spans in column 2, and the row carries them separately. its text keeps today's `pointerAttach` target, so a click and pane navigation both toggle it. | `browserEntryLine` in `browser_actions.go` |

- two pure functions carry the arithmetic: `shelfRoom(body int) int` and `shelfChats(total, room int) int`. no i/o, no model.
- `m.listBody()` is `chrome()`'s first step, extracted. rows read it; it never reads rows. that keeps construction acyclic.
- rows depend on `R`. `savedBrowserRows` records it after `buildTree` settles the tabs, which are part of `B`. `Update` reconciles this value before persisting the viewport. native rail input also reconciles before dispatch, because that input can be the first to observe a resize. both paths use ordinary keyed refresh reconciliation.
- **a size check measures the frame its fold will have.** `chrome` takes the fold it lays out for and reads no other; `chrome()` passes `m.fold` and `foldRoom(f)` passes `f`. otherwise `n` and `N` refuse beside an open drawer that their own fold would shut.
- `tableViewport` stops at the shelf start; its signature and callers do not change. the gap translation and its `len(m.rows) <= tableHeight` branch are deleted.
- `viewport()` follows only a live cursor. it clamps the origin to the live range, or zero when there are no live rows. tail backfill measures to the last live row and serves every view.
- the caption's `n of m` compares and counts live rows only.
- a vanished cursor row reconciles by the existing key rule and lands on the next surviving row with activation disarmed. a live editor stays with its exact session if only the writer key changed. losing the session itself keeps the existing lost-draft behavior.
- shelf chats and the continuation take depth 0. with the one gutter that is column 5.
- the toggle no longer calls `scrollToFirstChild`. `settledPreviewSize` stays `10`; `settledMoreSize` stays `25`.
- the right sidebar's `sideSection` windows rows at paint time. shelf rows are cursor stops and must exist at rebuild, so it is not reused. only its `label count` grammar is shared, by convention.

## content

a content designer owns copy and examples before code.

| element | good |
|---|---|
| heading | `settled 12` complete. `settled 3+` three verified, coverage incomplete. `settled` incomplete and none verified. `settled 0` complete and empty. never a group suffix. |
| chat | title on column 5, quiet; bold ink under the cursor. project after ` · ` when it fits. settlement age right-aligned: `now`, `7m`, `2h`, `5d`. |
| continuation | `show 10 more` on column 5, quiet; bold under the cursor. |
| keys | heading: `enter expand` or `enter collapse`, `space` the same. chat: existing `space preview`, `enter` open. |
| caption | blank on the heading and continuation. a chat keeps its existing caption. |

## work

two small pull requests, in order. files do not overlap within a pull request's parallel units.

| pr | unit | files |
|---|---|---|
| a `fix/row-gutter` | one gutter for every row; text at column `5 + 2·depth` | `browser_actions.go`, `layout.go` (live indent), [design language §17](design-language.md#17-terminal-browser) |
| b `feat/pinned-settled-shelf` | 0 · model | `docs/models/SettledShelf.tla`, `.cfg`, weak configs |
| | 1 · rows | `browser_saved.go`, `navigation.go` (toggle), `session.go` (the defer), `browser_settled_test.go` with one table over `B` and `T` |
| | 2 · frame | `layout.go`, `fold.go` (`foldRoom`) |
| | 3 · paint | `browser_actions.go` (heading, quiet chats) |
| | 4 · docs | this file, [window notices](desktop-window-notices.md) vertical order, [architecture](architecture.md) browser paragraph, [design language §17](design-language.md#17-terminal-browser), the [frame](desktop-frame.md) sketch |

**model.** [settled shelf](models/SettledShelf.tla) models body, live count, match count, usage, disclosure, fold, cursor and scroll origin. it checks invariants 1–9 over unit-height rows. on macbook tlc exhausted 531,360 distinct states to depth 17. `fitOnly`, `noCap`, `followShelf` and `foldKeepsRows` each produced the expected counterexample. the macbook evidence directory has the model sources, replay, logs, receipt and hashes under `model-check-01`.

**layout proof.** when all matches fit, `s = 1 + T ≤ R`. otherwise `k ≤ R−2`, so `s = 2 + k ≤ R`. because `k < T` and `k ≤ 10 < 35`, the continuation is positive. appending the shelf after the live body makes its final zero-based line `B−usage−1`. a fold takes only the heading from the drawer. with no fold, usage can take at most half of `B−s`, so it cannot consume the last live line.

section headings and spacers use room left by rows. when the live tail has a spare line and an earlier row is hidden, start at `max(0, liveCount−liveHeight)`. if at least a page of rows exists, that entire tail fits with no spare line for decoration. otherwise the origin is zero, so no earlier row stays hidden.

## gate

red, green, refactor, delete. on macbook with dev-server's `scripts/rehearse-worktree`, a private tmux server, disposable sessions and catalog fixtures. journeys drive the real `skid` entry point and capture the outer grid.

1. **red.** write the journeys for the acceptance list. show them failing on the baseline.
2. **green.** smallest change that passes, pull request a then b.
3. **refactor.** remove displaced logic. count net production lines and branches. `scripts/check` passes.
4. **delete.** remove the journeys. keep the model and the updated `browser_settled_test.go`. save frames, inputs, timings and the fixture recipe under `~/.local/state/dev-server/evidence/pinned-settled-shelf/`, reopen and hash them. report checks and teardown separately.

## acceptance

1. folded, sparse list: `settled 3` in column 2 on the last line above usage, at 28 columns and full width.
2. thirty live rows in twelve list-body lines: the heading holds that line while live rows scroll above it.
3. heading line is identical before, during and after `?`, `n`, `N` and `r`. `x` lends the terminal to close review. cancel confirms nothing and restores the shelf on the same line with the same selected key. a chat preview and the usage pages lower the shelf by the usage height and restore it. with the drawer open at 80×24, `n` and `N` open, the fold leaves only the heading, and closing restores the chats and the cursor's key.
4. for `B` in 3, 4, 5, 6, 18, 40 and `T` in 0, 1, 2, 12, 40: shelf rows, `k` and `n` match the arithmetic. the continuation lands history on chat `k+1`; escape returns to it.
5. one down-arrow from the last live row selects the heading across any gap. gap cells ignore a click. a click anywhere on the heading text toggles, and pane navigation reaches the heading.
6. `B = 3`: no heading. `shift+r` opens history.
7. shrink with the cursor on a chat past the new `k`: the cursor lands on the continuation and enter is disarmed. grow after scrolling to the end: hidden rows return.
8. all, group and search show the shelf and count their scope; needs-input and history do not. no heading carries a group.
9. usage on and off moves the heading by exactly the usage height. with a multi-line usage band and an open drawer the list keeps at least one line.
10. at 28 columns and wider, to depth 2: tasks, requests, terminals, pending changes, drafts and history chats start text at column `5 + 2·depth`; the disclosure cell is the column before.
11. the keys map at 80×24 shows every binding it shows on the baseline.
12. plain: heading, chats and cursor remain distinguishable by weight, lip and position. `NO_COLOR`: by lip and position alone.
13. input to first matching frame is under 400 ms for move across the gap, toggle, fold open and close with the drawer open, and resize. ten samples each, monotonic clock, ≤10 ms polling. remote reads are timed separately.
14. tlc exhausts the model; each weak config yields its counterexample.

## non-goals

phone. right sidebar. agent history layout. catalog, wire, storage. working or snoozed shelves. persisted open state. count flash. drag or reorder. the `f2` inspector, which still covers the whole body. retyping the source row ids. noticing a stale client, recorded in [its own issue](issues/desktop-stale-client.md).

## costs accepted

- one list line always, and up to half the list body while open.
- the heading can no longer be scrolled away.
- the heading drops by the usage height while a chat preview or a usage page hides usage. usage stays between the shelf and status, as decided for window notices.
- opening a fold shuts the drawer for the fold's duration.
- full-terminal close review hides the entire browser while it owns the terminal. the shelf returns when the browser does.
- usage pages lose one line. the key map can cover one more live line to preserve its usual binding window while the shelf is visible.
- section headings and spacers yield to live rows when they would leave a hole in the scrolled list.
- the shelf exposes preview and verified open, not visibility actions. full history keeps visibility.
- if inline quota values do not fit and no selected profile can supply a compact value, the usage line keeps its place and points to the usage page.
- an open drawer plus a multi-line usage band can leave the list a quarter of the body.
- `settled 0` remains a cursor stop that does nothing.
- row count now depends on window height. one recorded value and one check in `Update` pay for no inner scroll. a resize therefore reconciles selection like a refresh: a guest row's enter is disarmed until the next move.
- pull request a shifts five row kinds by one cell.
- agent history also recovers hidden rows when its window grows, because the backfill loses its gate.
- no fivefold cut exists here. expect roughly neutral lines: the gap translation and one gate go; the room rule arrives.
