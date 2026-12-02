# tabs: a number for the few sessions he steers, and a bar to show them

status: the owner approved this design on 2026-11-30 ("lgtm on all four").
step 1, the keys and the numbers in the list, is built in branch `feat/tabs`,
its contract in architecture, the design language and the codebase map. its
walk passes in the scratch rig (private gateways and tmux, a fake agent for
`0`) at 130 and at 90 columns, except what needs the list beside a session,
which exists only from 110 and ran at 130 alone: a digit from that list, a
digit for the session on screen, `t` at 28 columns, `ctrl-d` and the list
picture. still open: step 1's look in his real ghostty and apple terminal, his
check before step 2, and steps 2 to 4. written against main at `964aac47`.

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
4. a tab that is not on screen holds no connection. a tab key starts a visit
   exactly as `enter` does, so a session still counts as seen only once it
   draws on his screen (`terminalclient/terminal.go:114-143`).
5. every tab key is a key in the table and in the 28-column list alike. from
   inside a session it is `ctrl-]` and then the key.
6. tabs live in the browser's memory. nothing is written to a host or to
   disk.

the browser also remembers two sessions: the one it showed most recently and
the one it showed before that. they change when the compositor starts a visit
(`rail.go:180-185`), also one whose session then fails to connect. a visit of
the most recent session again changes neither. a start tmux refuses changes
neither.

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
  the keys.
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
  is (`keys.go:62`).
- with a fold open these keys are what the fold makes them. from the key map
  they close it and act (`keys.go:180-195`). while a write is in flight they
  do nothing, as every key does.
- shift+enter reaches skid in ghostty and is plain `enter` in apple terminal.

a tab goes, and the two remembered sessions forget a session, when no
machine lists its lifetime any more (the tree `buildTree` makes,
`navigation.go:243`), not when the view stops showing its row: rows are
rebuilt on every view change. an unreachable machine keeps its sessions and
so its tabs. a machine removed from the roster takes them.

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
  as seen.
- `ctrl-]` then `t` acts on the cursor's row. that is the session on screen,
  except when a creation returned while he typed in the session, when the
  session took the keys while a write was pending, or for a child entered
  from a search begun in `needs input`.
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
- the four entries make the `?` map four lines longer. it now also takes the
  lines below the list's last row, so beside a short list it shows more than
  before. beside a list that fills the body, three columns show every key
  from 35 rows, where 28 were enough before; below that the last keys give way
  to `… n more keys` (at 30 rows `tab`, `shift-tab`, `e` and `d`). in one
  column, under 72 cells, four more keys give way (at 60x40 `tab`,
  `shift-tab`, `↑↓ jk move` and `←→ hl step view`).
- `t new tab` ranked after `enter` can push the last hint that fitted off the
  table's hint line: `p parent…` at 130 columns, `r rename…` at 90 and 60.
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
2. **one stroke from inside a session.** waits for his check (below).
   - the conf binds `M-1`…`M-9`, `M-0` and ``M-` `` in the root table, each as
     `send-keys -t %0` of the same key, so the browser receives it whoever has
     the keys.
   - each entry gains its `alt+` key. `browserInput` (`rail.go:231-240`) admits
     exactly these while the session has the keys; every other key is still
     dropped there. during a switch they are dropped like any input
     (`rail.go:232-233`).
   - the session keeps the keys: the visit that follows gives them to the new
     session, as every visit does.
   - the contract: "The server binds `ctrl-]`, Home, End, the primary button
     and the plain wheel" (architecture 1719–1720) gains these and F6, which
     it already omits.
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
`\x1b[13;2u` in ghostty and as a plain return in apple terminal.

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

## not known

- the keys in his real ghostty and apple terminal (his check).
- whether `send-keys -t %0` from a root binding reaches the browser while the
  session has the keys. expected from tmux's rules; not run. if it does not,
  step 2 does what F6 does: record the key and a counter, wake the browser
  (`compositor.conf:106-110`, `rail.go:166`, `:198`).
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
