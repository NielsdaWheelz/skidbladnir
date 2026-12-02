# tabs: a number for the few sessions he steers, and a bar to show them

status: the owner approved this design on 2026-11-30 ("lgtm on all four") and
ordered the build on 2026-12-01. steps 1 and 2 are built in branch `feat/tabs`,
each its own commit, rebased onto main at `c438f907` (#479). #479 landed during
the build: a managed session now opens as a view the browser draws over the
whole window, not as a visit in the session's pane. this record was written
before it. "a managed session's view" below is the builder's reading of the
approved design on that ground, not his ruling: his to overturn. its items 1
to 6 are built on the branch over steps 1 and 2; item 7 waits for step 3. step
2 was built before his check and reverts alone if the check fails, taking the
option keys inside a view with it. his check is not done: his one logged run,
in ghostty (`spike/keys-pointer/owner-ghostty.log`), pressed letters, arrows,
esc, ctrl-c and ctrl-z, and no option key or shift+enter; apple terminal has
no log. still open: his check, his look in real ghostty and apple terminal,
steps 3 and 4. line numbers below are as of `964aac47` and have moved; the
quoted words still find their lines.

step 3 needs [floating-session](floating-session.md). the blank pane on every
switch is [switch-blank](switch-blank.md), separate work.

## problem

the owner steers two or three sessions among dozens. they sit wherever their
group puts them, often folded or in another view. to return to one from inside
another he presses `ctrl-]`, walks or searches, and presses `enter`: five or
six keys. to answer the one that asks and come back costs about eight.

under 110 columns a session fills the window and nothing shows the others.

his ask, 2026-11-30: "add tabs across the top (below the groups), clickable and
shortcut-able … shift+click/shift+enter opens a session in a new tab", with
split screen in a later pull request.

## what he approved

1. plain `enter` never changes a tab.
2. the session moves into a floating pane so the browser can draw the bar
   ([floating-session](floating-session.md)).
3. skid takes option+`1`–`9`, option+`` ` `` and option+`0` from every session,
   once he has pressed them in his own terminals.
4. the tab on screen is marked with the list's own `▐`.

decided by the design, his to overturn: nine tabs; numbers that never move;
tabs forgotten when skid quits.

## what a tab is

a tab is a number, 1 to 9, given to one session. the rules:

1. a tab names a session's lifetime (`api.SessionRef`), never one of its
   panes and never a row's position. it is opened with the row's reference as
   it reads at that moment, as the right sidebar's read is
   (`sessionui/side.go:144-148`). `enter` refuses a stale pane
   (`rail.go:134-137`), so a remembered pane would break the tab at the
   session's first pane change.
2. a number has at most one session and a session at most one number. a new
   tab takes the lowest free number. a tab's number never changes.
3. tabs change only by `t`, by shift+enter, and when the session is gone from
   every machine. `enter`, a click on a name, a digit, `` ` ``, `0`, a creation
   and `ctrl-d` never add, remove or renumber one.
4. a tab that is not on screen holds no connection. a tab key opens its
   session exactly as `enter` does, so a session in a visit still counts as
   seen only once it draws on his screen
   (`terminalclient/terminal.go:114-143`).
5. every tab key is a key in the table and in the 28-column list alike. from
   inside a session, in a visit or in a managed session's view, a digit,
   `` ` `` or `0` is that key with option held, and any tab key is `ctrl-]` and
   then the key. in a view opened inside another (a child, its parent, a
   jump) `ctrl-]` first returns to the view before it, one press each, and
   with the view's question (option+i) or diff open it does nothing: there
   the option form is the one stroke that reaches the table.
6. tabs live in the browser's memory. nothing is written to a host or to
   disk.

the browser also remembers two sessions: the one it showed most recently and
the one it showed before that. they change when the compositor starts a visit
(`rail.go:180-185`), also one whose session then fails to connect, and when a
managed session's view comes on screen, by `enter`, by a tab key or from
inside another view (a child, its parent, a jump). showing the most recent
session again changes neither. a start tmux refuses changes neither.

## the keys

| key | label | what it does |
| --- | --- | --- |
| `t` | `new tab` | the selected session gets the lowest free number. nothing else changes. |
| `t` on a session with a tab | `remove tab` | removes it. |
| `1`–`9` | `go to tab` | opens that tab's session, as `enter` on its row would. |
| `` ` `` | `last session` | the same, for the session shown before the most recent one. pressed again it goes back. |
| `0` | `open next needing input` | moves the cursor as `tab` does, then `enter`. |
| shift+enter | | `enter`, and the session gets a tab if it has none. it never removes one. |

"opens as `enter` would" is one function, given a session and where to put a
refusal. the right sidebar's click on a session already has its steps
(`side.go:269-294`); the tab keys share them:

- refuse first, with the row's own check (`attachGuard`, `keys.go:403-411`),
  before anything moves. so a digit for an unreachable machine is refused in
  `enter`'s words and the list stays as it was.
- if the view does not list the row: for a child while the view is
  `needs input`, change the view to `all`; then `selectVisit` and `rebuild`.
- then `attach` (`keys.go:415`). so a digit for the session on screen hands it
  the keys. a managed session opens as its view, as `enter` opens it.
- the sidebar passes its own last row for the refusal; the tab keys pass the
  list's notice.

the rest:

- `1`–`9` are nine entries in the key table (an entry cannot see which key
  was pressed, `keys.go:115-124`). one shows `1–9`, the first a press would
  admit, so the map draws it available while any digit opens a tab; the
  others show nothing.
- `0`'s next is after the cursor, as `tab`'s is (`keys.go:454-463`). it moves
  first and then makes `enter`'s check, so a refusal leaves the cursor on
  that row. with the cursor on the only row needing input it is refused as
  `tab` is.
- refusals: `tab 7 is empty; nothing was opened.` · `all nine tabs are in
  use; nothing was added.` · `no session selected; nothing was added.` ·
  `no earlier session; nothing was opened.` shift+enter with nine in use
  opens the session and says `all nine tabs are in use; no tab was added.`
- in the search box `t`, digits and `` ` `` are text, as every printable key
  is. shift+enter works there (`keys.go:196`). it is disarmed where `enter`
  is (`keys.go:62`). with option held a digit, `` ` `` or `0` is no text and
  does nothing there.
- with a fold open these keys are what the fold makes them. from the key map
  they close it and act (`keys.go:180-195`). while a write is in flight they
  do nothing, as every key does.
- shift+enter reaches skid in ghostty and is plain `enter` in apple terminal.

a tab goes, and the two remembered sessions forget a session, when no
machine lists its lifetime any more (the tree `buildTree` makes,
`navigation.go:243`), not when the view stops showing its row: rows are
rebuilt on every view change. an unreachable machine keeps its sessions and
so its tabs. a machine removed from the roster takes them.

## a managed session's view

since #479 `enter` on a managed session opens a view the browser draws over
the whole window (`sessionui/passages_*.go`). no visit starts, a live one
ends, and no list is drawn beside it. the view owns every key and every
click but item 3's option keys; `ctrl-]` leaves it for the table, or for the
view it was opened from (rule 5). for tabs it is a session on screen like any
other:

1. `t`, the number column and the lifetime rule do not care how a session is
   shown.
2. a digit, `` ` ``, `0` and shift+enter open a managed session's view where
   `enter` would, with `enter`'s refusals.
3. inside the view, option with a digit, `` ` `` or `0` reaches the browser's
   key table and nothing else changes for the view's keys: the view closes, as
   `ctrl-]` pressed back to the table would close it and the views it was
   opened from, and the tab's session opens, in a visit or in its own view.
   the view's plain digits and letters stay its own.
4. option+digit for the session whose view is on screen changes nothing.
5. a refusal from inside the view (`tab 7 is empty; nothing was opened.`, an
   unreachable machine) leaves the view on screen and is written on the
   view's notice line, its last row. shift+enter's `no tab was added.` is
   written there too.
6. the session on screen is the view's own: a child's or a parent's once he
   moved there inside the view.
7. step 3's bar is the window's first line over a view, at every width, in
   windows of 9 rows or more (a view needs 8). the view starts on line 2 and
   is one row shorter. its tab wears `▐` in gold: a view always has the keys.

not changed here, and main's own: a view never marks its session seen; a
managed row is refused by the session pane's size rule though it uses no
pane; what the view does with its other keys; each view opened leaves its
local draft's lock file (`passage-viewer/<handle>/<uuid>.json.lock` in the
state folder) after quit, so then the home is not unchanged.

## what he sees

**in the list.** a session with a tab shows its number, quiet, in a column of
its own after the name lane, so the digits line up. the column is there only
while a tab exists. its two cells come out of the names' room before the
other lanes are admitted, as the cell for `▐` does (`layout.go:107-111`).
until the bar ships this is the whole display.

```
 jarvis
 ?  Dvalin  1  work
 ▸  Nori    2  work2

 nexus
▏· ▾Bifur   3  work       ▐
 ·    Bofur    work
```

**hints.** `t new tab` or `t remove tab` is ranked after `enter` and shows
where it fits, which is the table. the 28-column list keeps today's hints. the
`?` map lists `t`, `1–9`, `` ` `` and `0` under `session`.

**the tab bar** (step 3). one line, drawn only while a tab exists.

- beside a session it is line 1, right of the divider, level with the groups.
  the session's pane starts on line 2.
- under 110 columns, with a session on screen, it is the window's first line.
  over a managed session's view it is the window's first line at every width.
- it is drawn over a session only in windows of 6 rows or more; a session's
  pane needs 5.
- in the table with nothing on screen it is line 2, under the groups, with the
  blank line kept under it: from 13 rows, and only where the groups are drawn.

```
  needs input ? ‹all› 3→    │ 1 ? Dvalin   2 ▸ Nori   3 · Bifur▐
```

- one blank margin, then each tab: number (quiet), blank, status sign as the
  list draws it, blank, name, one cell for the mark, two blanks.
- the name is the session's name, cut as the list cuts names, without the
  list's suffixes. it is bold when the session's row is in the needs-input
  queue. the cursor never bolds a tab.
- the tab of the session on screen has `▐` in its mark cell: gold while the
  session has the keys, quiet while the list has them. this is the list's
  mark and its rule (`layout.go:437-443`). a session on screen without a tab
  marks nothing.
- too many to fit: names shorten together from 20 cells to 7, the tab on
  screen keeping its name. then tabs drop their names, the farthest from the
  tab on screen first, the right end first on a tie. a tab without its name
  is number, blank, sign, two blanks. the name on screen goes last and takes
  its `▐` with it. when even that does not fit, the line is cut at the edge.

```
 1 ?  2 ▸ Nori   3 · Bifur   4 · Bofur   5 ● Thorin▐  6 · Fundin   7 $ Ori   8 ?  9 ■
```

- a click on a tab does what its digit does. the pointer underlines its name.
  a click on the bar's other cells does nothing and moves no keys
  ([floating-session](floating-session.md), the pointer).
- with no colour: numbers, signs and `▐`.

generated pictures of every state are on macbook: `./run.sh tour` in
`~/Documents/code/tabs-scratch/mockup` (truecolor, 170x45). their names,
signs and screens are invented; this record's rules are the authority.

## costs, said once

- `T` sits beside `t`: a stray shift starts a terminal session.
- a stray digit, `` ` `` or `0` opens another session and marks its `ready`
  as seen; from inside a session, so does the same key with option held.
- no program in a session receives option+`1`–`9`, option+`` ` `` or
  option+`0`: a shell loses readline's and zsh's digit argument.
- an escape and then a digit that tmux joins are option+digit: a tab key, and
  neither reaches the session, as with vim's escape and then a count. the
  compositor's escape-time is 0, so tmux joins them only within about 1 ms,
  except while one of its questions to the terminal is unanswered, when it
  waits 500 ms: any question in skid's first 5 s, and the window's size in
  pixels (`CSI 14 t`) for as long as the terminal leaves it unanswered, as
  mosh may (GUESS). a link that bunches keys, as ssh or mosh to the machine
  running skid might under lag (GUESS), joins them too.
- a key typed within about 16 ms after an option stroke reaches the session
  he is leaving: tmux hands the stroke to the browser at once, and the keys
  move only when the browser starts the visit. `ctrl-]` and then a digit never
  sends such a key to the session left.
- apple terminal sends the option keys only with "use option as meta key" on.
  without it option+digit types its symbol into the session, as before.
- `ctrl-]` then `t` acts on the cursor's row. that is the session on screen,
  except when a creation returned while he typed in the session, when the
  session took the keys while a write was pending, or for a child entered
  from a search begun in `needs input`. in a view opened inside another,
  `ctrl-]` returns to the view before and `t` is typed there (rule 5).
- under 110 columns `ctrl-]` ends the visit first, as today. to give the
  session he is in a tab he comes back with `enter`.
- the first tab moves every later lane two cells right, and the last one's
  removal moves them back. in the 28-column list a name of 12 or 13 cells
  then loses the `work` lane.
- the first tab made while a session is on screen takes one row from it, and
  it redraws once. removing the last tab gives the row back.
- a session opened under the bar is one row shorter for every client attached
  to it, the phone too.
- from inside a session under 110 columns a refused option key shows
  nothing: its notice is in the list, which is covered. option+`0` walks the
  list's view from its cursor, both unseen from there.
- a notification's click opens its own window (`skid enter`); the tabs of a
  running browser do not learn of it.
- no list is drawn beside a managed session's view (main's choice in #479), so
  there the tab numbers are seen only on the bar.
- a managed session's view under the bar is one row shorter.
- a refusal on a view's last row stands until the view writes a notice of its
  own: it outlives leaving and reopening the view, and while it stands the
  view draws neither `agent needs an answer · option+i` nor its pending
  draft's line. shift+enter's `no tab was added.` stands the same way. the
  view's own notices (`sent`, `source offline`) hold the line alike; that
  lifetime is #479's.
- the view's question (option+i), its diff and a window under 8 rows or 12
  columns draw no last row: a refused option key there shows nothing until
  the view's last row is drawn again.
- a tab key pressed in the view's question or its diff closes the view with
  it open. the view reopened by any key shows it again, and there `ctrl-]`
  does nothing until `esc` (rule 5). before, no key left a view from either.
  closing them on leaving is the view's own work (#479), not this record's.
- inside a view the browser reads the keys itself, and its reader (escape
  timeout 50 ms) joins an escape and a digit, `` ` `` or `0` that follow
  within it into the option key: a tab key, and neither stroke reaches the
  view. tmux's 1 ms join above is the session's; this is the view's.
- a view reopened within a second of its last page read keeps that read's
  poll and starts another (#479's: `ctrl-]` and `enter` do the same).
  option+`` ` `` between two views makes each return one stroke, so quick
  round trips multiply the page reads until the view is left for a second.
- from inside a view, a tab key that starts a visit can show the table over
  the whole window for a frame. then, as on every switch, the session's pane
  is blank until the session draws ([switch-blank](switch-blank.md)), from
  110 columns beside the list. the other way the list can show for a frame
  beside the emptied pane, and the view draws its frame before its page, as
  after `enter` (#479's).
- the four entries make the `?` map four lines longer. it now also takes the
  lines below the list's last row, so beside a short list it shows more than
  before. beside a list that fills the body, three columns show every key
  from 34 rows, where 26 were enough before; below that the last keys give way
  to `… n more keys` (at 30 rows `shift-tab`, `e` and `d`). in one column,
  under 72 cells, four more keys give way (at 60x40 `↑↓ jk move`,
  `←→ hl step view`, `ctrl-r refresh` and `e open in editor`).
- `t new tab` ranked after `enter` can push a hint that fitted off the
  table's hint line: `N new session…` at 130 columns (`p parent…`, shorter,
  takes its place), `g group…` at 90 and `r rename…` at 60.
- under 10 columns the digits' two cells leave names one cell at 8 columns and
  two at 9.
- in `needs input` a digit or `` ` `` for a top-level session outside the
  queue shows its row as a guest captioned `left the queue`, as the right
  sidebar's click already does.

## plan

each step is one pull request and ships alone.

1. **the keys.** the browser's own code; no compositor change.
   - the model gains the nine numbers and the two remembered sessions
     (`rail.go:19-27`); `readRail` sets the two where it adopts a visit
     (`rail.go:180-185`).
   - `tableKeys` (`keys.go:218`) gains `t`, nine digit entries, `` ` ``, `0` and
     shift+enter; the search box gains shift+enter.
   - the open-as-`enter` function above, shared with the sidebar's click.
   - tabs and the two sessions are dropped by lifetime where the tree is
     built.
   - `frame` and `fitColumns` (`layout.go:105`, `:220`) reserve the number
     column; `tableLines` (`:348`) draws it.
   - the code calls the groups' entries `tab` (`view.go:281-349`). they become
     views, so the word means one thing. the same in architecture (1654, 1656,
     1664, 1818, 1825, 2348, 2471).
   - the contract. architecture: what the model holds (1518); invariant 12,
     "A visit starts on `enter`, a session name click or a creation" (1630),
     gains the tab keys; a sentence for their change to `all`, beside the
     sidebar's (1688–1689); the table's lanes (1952–1968) gain the number
     column; the key paragraph (2100–2106); the costs (2328–2332, 2366–2367,
     2374–2376); the note that rejected digits for views (2470–2471) says why
     a tab differs: its number is its own, not a position. the design
     language's terminal browser section gains the column and the labels.
   - size: about 100 lines of go (GUESS).
2. **one stroke from inside a session.** built before his check (below); it
   ships only once that check passes, in its own pull request.
   - the conf binds `M-1`…`M-9`, `M-0` and ``M-` `` in the root table, each as
     `send-keys -t %0` of the same key, so the browser receives it whoever has
     the keys.
   - each entry gains its `alt+` key. `browserInput` (`rail.go:231-240`) admits
     exactly these while the session has the keys; every other key is still
     dropped there. during a switch they are dropped like any input
     (`rail.go:232-233`).
   - the session keeps the keys: the visit that follows gives them to the new
     session, as every visit does. option+digit for the session on screen
     changes nothing: no cursor move, no handoff.
   - the contract: "The server binds `ctrl-]`, Home, End, the primary button
     and the plain wheel" (architecture 1719–1720) gains these. #479 removed
     F6 and the reader's popup and bound option with the primary button; the
     sentence says what the conf binds now.
   - inside a managed session's view the browser's `Update` hands the table's
     option keys to the key table and every other key to the view; `enter`
     closes the view as `ctrl-]` would before it opens another session; a
     refusal goes to the view's notice line.
   - never bound: shift, ctrl or alt with enter. claude code and codex use
     them.
3. **the tab bar.** after [floating-session](floating-session.md).
   - one function builds the line from the tabs, the width, the session on
     screen and who has the keys.
   - `top` is 1 while a tab exists, a session is on screen and the window has
     6 rows or more. `Client.Visit` sets it in its list before it places the
     pane. when it changes during a visit (the first tab, the last tab, the
     6th row) one compositor call sets it and places again, guarded by the
     visit's id as `Keys` is (`compositor/client.go:172-188`). `StageSize` and
     `stageFits` take it.
   - `chrome` (`layout.go:50`) gives the table its bar line: no visit live,
     the groups drawn, 13 rows.
   - each tab is a pointer target that acts as its digit.
   - over a managed session's view the browser draws the bar as line 1 and
     the view below it: the view is given the window's height less one, and
     pointer events their row less one; a press on the bar is the browser's.
   - the contract. architecture: a **bar** paragraph beside **strip**
     (1916–1922) with its place, order, squeeze, cut and pointer; "the view
     strip sits above it" (1857); the arrival heights (1864–1865); "under 110
     the visit fills the window" (1880–1881); what a click does and what is
     inert (1649–1657); the hover list (1662–1664); the cost sentence "29
     columns narrower" (2282–2287) gains the row. the design language (540,
     581): the bar's look, and `▐` on the tab on screen under the shown row's
     rule.
4. **split screen.** not designed. what this plan leaves ready: a tab names a
   session, not a pane; "on screen" belongs to a pane; the bar lies over the
   session's columns, not over a pane; a second floating pane sits beside the
   first with one browser-drawn column between (run). it needs its own
   design: the key that opens a tab beside, which pane a digit acts on, the
   rule that keeps one session out of two panes, where the right sidebar
   goes, the least width.

proof:

- `scripts/check verify host`.
- a worktree build with a scratch home on `127.0.0.1`, never port 7341, in a
  private tmux server, at 130 and at 90 columns.
- **step 1, the walk.** `t` on three rows and the numbers appear in a column;
  `t` on the second removes it and the others keep their numbers; a new tab
  takes 2; `t` with a 12-cell name at 28 columns; a tenth tab is refused; a
  digit from the table, from the list beside a session, after `ctrl-]`, from
  the key map, and for an empty number; a digit for the session on screen
  hands it the keys; a digit for a child while the view is `needs input`
  changes the view; a digit after the tabbed session's pane changed; `enter`
  and a creation on tabbed rows change no tab; `` ` `` twice returns;
  `` ` `` after `ctrl-d` opens the one before, not the one just left;
  `` ` `` after that session closed is refused; shift+enter in the list, in
  the search box and with nine tabs; `t` and digits typed in the search box
  are text; a digit during a pending write does nothing; `x` on a tabbed
  session frees its number; a stopped gateway's tabs stay and are refused; a
  machine removed from the roster takes its tabs; the scratch home is
  unchanged after quit. the frame matches the list picture above.
- `0` needs a row that needs input, which only a recognised agent gives
  (`api/status.go:263-276`): a fixture, or his word to spend a real account.
- **step 2.** the walk's digits, `` ` `` and `0` from inside a session with
  option held, at 130 and at 90; the bytes a program in the session receives
  for shift+enter, ctrl+enter, alt+enter and option+digit, before and after:
  the first three unchanged, the last now nothing.
- **a managed session's view,** with a stand-in worker in the rig: `t` on a
  managed row; a digit, `` ` `` and shift+enter open its view; option+digit
  from inside the view to a session in a visit, to another managed session,
  to itself and to an empty number; `` ` `` across a view and a visit, both
  ways; from inside a visit, option+digit to a managed tab ends the visit and
  opens the view; the view's own keys, typed text and option+letter keys
  unchanged.
- **step 3.** the bar by its rules at 170, 130 and 90 columns with three and
  with nine tabs; a session on screen with no tab marks none; the bar in the
  table from 13 rows; no bar over a session in a 5-row window; a click on a
  tab, on blank bar cells and, under 110, on a refused tab: the keys end
  where the rules say; no colour; the pointer's underline.
- the owner's look in ghostty and apple terminal.

his check before step 2, two minutes, only he can press keys in a real
terminal. in ghostty and then in apple terminal, a program that prints the
bytes it receives (the round's script is `spike/keys-pointer/owner-check.sh
ghostty` and `… apple` in `~/Documents/code/tabs-scratch` on macbook).
expected: option+1 arrives as `\x1b1` in ghostty; in apple terminal it types
`¡` unless "use option as meta key" is on; shift+enter arrives as
`\x1b[13;2u` in ghostty and as a plain return in apple terminal. then, after
the first 5 s, escape and `1` typed a fifth of a second apart arrive as two
reads, `\x1b` and then `1`. one read means the terminal leaves a question of
tmux's unanswered (costs).

## evidence

all on macbook, 2026-11-30, private tmux 3.8 servers; studies and scripts in
`~/Documents/code/tabs-scratch` (`study/`, `spike/`), outside this repository.

- ghostty 1.4.0 does not report shift+click to a program; it selects text
  (its source, and its default `mouse-shift-capture = false`).
- through the compositor's key settings, in ghostty, shift+enter arrives as
  `shift+enter` and option+digit as `alt+1`; tmux names them `S-Enter` and
  `M-1`. apple terminal sends a plain return for shift+enter.
- ghostty keeps `ctrl+tab`, `ctrl+shift+tab` and every `cmd` key for itself.
- claude code and codex bind no option+digit. readline and zsh do (a digit
  argument).
- t3 code at `6d4a83b4` has no tab strip of threads; its sidebar is the working
  set, with `mod+1–9` on its visible rows.
- a guessed hour (30 answer-and-return rounds, 10 jumps to a steered session,
  5 opens by name, 3 creations) costs about 335 keys today and under 200 with
  these keys. the weights are guesses, and `0` reaches the asker in one press
  only when it is the next row needing input.
- switching sessions today takes 67.5 ms at the median on loopback.
- 2026-12-01, the scratch rig (`suite/`): a root binding's `send-keys -t %0`
  reaches the browser while the session's pane has the keys, so step 2 needs
  no mailbox. the conf turns input off only on the session's pane, never on
  `%0`, and bubble tea reads the key as `alt+1`.
- the same day, a program in the session, at `34df8dce` and with step 2:
  shift+enter, ctrl+enter and alt+enter arrive unchanged under extended keys
  off, under `on` asked as claude asks and under `csi-u` asked as codex asks.
  option+1 arrived as `\e1`, `\e[27;3;49~` and `\e[49;3u`, option+`` ` `` and
  option+`0` likewise; with step 2 none of the eleven arrives.
- the same day, tmux 3.8 with the compositor's key lines on a pty answering a
  chosen set of its questions (DA, DA2, XTVERSION, OSC 10 and 11, `CSI 14 t`
  and `18 t`, mode 2026, `?996n`), the pane bound to nothing but `M-1`. all
  answered: an escape and a `1` written 5, 100 and 300 ms apart reached the
  pane as `\e1`. any one of DA, DA2, XTVERSION, OSC 10 and 11 or mode 2026
  unanswered: 5 to 300 ms apart they fired `M-1` 1.5 to 3.3 s after the
  start, and from 6 s they did not. `CSI 14 t` unanswered: `M-1` up to 450 ms
  apart, still at 30 s; 600 ms apart never. `18 t` and `?996n` unanswered
  changed nothing. the rig's stand-in answers all of them, OSC 10 and 11 only
  on its full colour path, so its esc-then-digit proofs hold only there.
- the same day, the rig on idle loopback, `y` written after option+digit from
  inside a session, each write its own tmux client: 6 to 16 ms after the
  stroke's write it reached the session left, 9 of 9; from 17 ms the new
  session, 12 of 12.
- the same day, the rig, ten groups of one session each, the `?` map from the
  table: with the tab keys on `c438f907` three columns showed every key from
  34 rows and at 30 hid `shift-tab`, `e` and `d`; `c438f907` alone needed 26.
  at 60 columns, 30, 34 and 40 rows, one column hid four keys more than
  `c438f907` did. the table's hint line, a terminal row selected: at 130
  `N new session…` gave way to `t new tab` and `p parent…` came in, at 90
  `g group…` gave way, at 60 `r rename…`.
- the same day, the rig's stand-in managed worker, its view's question open:
  an escape and `1` written 0, 10 and 20 ms apart (each write its own tmux
  client, a few ms more) opened tab 1; 100 ms apart the escape closed the
  question and `1` was typed. timed to the second write, 47 ms apart still
  joined. a reviewer's run at `e47da82a`: the view dropped the joined key,
  both strokes lost.
- the same day, the same view reopened six times within its second, by
  option+`` ` `` from another view or by `ctrl-]` and `enter`: its page reads
  in 5 s went from 4 or 5 to 19 to 24; a reviewer's run of `ctrl-]` and
  `enter` at `e47da82a` went from 5 to 24.
- the same day, the stand-in's view, its question open: option+1 started
  another session's visit and option+2 reopened the view, its question still
  open (`enter confirms · esc returns`); `ctrl-]` stayed, `esc` and then
  `ctrl-]` left. the diff, kept with the view in `managedViews` as the
  question is, read from the code, not run.
- the same day, the rig, frames sampled while option+1 went from the
  stand-in's view to a bytelog session's visit and option+2 back, six of each
  at 130 and at 90 columns: to the visit, the table over the whole window for
  4 to 13 ms in 7 of 12, then at 130 the list beside a blank pane; the session
  drew 49 to 128 ms after the key. back to the view, no whole table; the list
  beside the emptied pane for 3 to 10 ms in 5 of 12, and at 130 the view
  without its page for 10 to 45 ms in 3 of 6.
- the same day, the rig at `c438f907`: `enter` on the stand-in's row,
  `ctrl-]` and quit added the view's
  `passage-viewer/<handle>/<uuid>.json.lock` to the home and changed the
  claude usage history's contents (the configured managed profile recorded).

## not known

- the keys in his real ghostty and apple terminal (his check), and whether
  they answer tmux's question for the window's size in pixels.
- the look in a real terminal. it was judged from generated frames.
- whether agents redraw cleanly when the bar takes or returns a row.

## left out

tabs that stay connected; `enter` replacing a tab; a tab for every visit; the
session on screen drawn on the bar when it has no tab; a bar with no tabs;
keys to step through tabs, reorder them or reopen one; middle-click and
option+click; counts for hidden tabs; `needs input` on the bar; tabs for new
sessions; tabs ordered by urgency; tabs that survive a quit.

## resolved when

steps 1 to 3 ship with their proof and split screen has its own record, or
the owner strikes what he does not want.
