# tabs: a number for the few sessions he steers, and a bar to show them

status: the owner approved this design on 2026-11-30 ("lgtm on all four") and
ordered the build on 2026-12-01. steps 1 to 3 are built in branch
`feat/tabs`, which carries main at `c82a359c`, pass the scratch rig's
temporary tests, and the contract documents say what they do. main moved
twice under the build. #479 (`c438f907`) made a
managed session open as a view the browser draws over the whole window, not
as a visit in the session's pane. #480 to #488 (`c82a359c`, merged into the
branch) turned that view into the managed reader: one reader kept per session
for the browser's life, a way back to the reader it was opened from, a way
back from a visit it opened, links to its parent and children, and a reader
run alone by `skid enter` with no table. this record was written before both.
"a managed session's reader" below is the builder's reading of the approved
design on that ground, not his ruling: his to overturn. its items 1 to 7 are
built on main's reader; the rig's tests also cover main's own links and
returns beside the tab keys. step 2 was built before his check; if the check
fails the eleven bindings and the option forms go, inside a reader too. his
check is not done: his one logged run, in ghostty
(`spike/keys-pointer/owner-ghostty.log`), pressed letters, arrows, esc,
ctrl-c and ctrl-z, and no option key or shift+enter; apple terminal has no
log. step 3's bar was seen only in the rig's stand-in terminal and generated
frames. where its rules are silent the build chose; each choice is marked
"the build's choice" under the bar's rules below and is his to strike. still
open: his check, his look in real ghostty and apple terminal (the bar's too),
his word on item 3 and on the bar's choices, step 4.
line numbers below are as of `964aac47` and have moved; the quoted words still
find their lines.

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
4. a tab that is not on screen holds no terminal and reads no pages. a tab
   key opens its session exactly as `enter` does, so a session in a visit
   still counts as seen only once it draws on his screen
   (`terminalclient/terminal.go:114-143`). a managed session's reader, once
   opened, is kept by the browser with its draft and its place, tab or no tab
   (main's).
5. every tab key is a key in the table and in the 28-column list alike. from
   inside a session, in a visit or in a managed session's reader, a digit,
   `` ` `` or `0` is that key with option held. from a visit, any tab key is
   also `ctrl-]` and then the key, unless a reader opened that visit: under
   110 columns `ctrl-]` then lands in that reader. from a reader `ctrl-]`
   reaches the table only once nothing is left to step back through: it goes
   back one reader a press while the reader shows a way back, closes the
   session tree in its shelf first, and does nothing with the reader's
   question (option+i) or diff open. there the option form is the one stroke
   that works.
6. tabs live in the browser's memory. nothing is written to a host or to
   disk.

the browser also remembers two sessions: the one it showed most recently and
the one it showed before that. they change when the compositor starts a visit
(`rail.go:180-185`), also one whose session then fails to connect, and
whenever a managed session's reader comes on screen: by `enter`, by a tab
key, by a link inside another reader (a child, a parent, a sharer, a jump to
a saved passage's source), by going back to the reader before, and when a
visit a reader opened ends and the reader returns. showing the most recent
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

"opens as `enter` would" is one function (`openSession`, `keys.go`), given a
session. the right sidebar's and the reader's session links have their own
entry (main's `sessionLinkRow`, which also checks the link); all three share
the two steps in the middle:

- refuse first, with the row's own check (`attachGuard`), before anything
  moves. so a digit for an unreachable machine is refused in `enter`'s words
  and the list stays as it was. the refusal goes where he looks: the list's
  notice, or the last row of a reader on screen.
- bring the row under the cursor (main's `selectLinkedRow`): a lost draft is
  parked and a search ended; a row the view does not list is unfolded to or
  shown as a guest, `needs input` giving way to `all` for a child. a tab key
  meets a lost draft only from inside a reader: in the table and the list its
  fold takes the key, as the rest says.
- then `attach`. so a digit for the session on screen hands it the keys. a
  managed session opens as its reader, as `enter` opens it.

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
  do nothing, as every key does. inside a reader no fold applies: a fold or a
  search the list had beside a visit the reader opened stays under the reader
  when it returns (main's), and the option keys are then the table's own
  (`keys()`): one that opens a session closes it as `enter` does; one refused
  or for the reader's own session leaves it for his return.
- shift+enter reaches skid in ghostty and is plain `enter` in apple terminal.

a tab goes, and the two remembered sessions forget a session, when no
machine lists its lifetime any more (the tree `buildTree` makes,
`navigation.go:243`), not when the view stops showing its row: rows are
rebuilt on every view change. an unreachable machine keeps its sessions and
so its tabs. a machine removed from the roster takes them.

## a managed session's reader

`enter` on a managed session opens its reader, which the browser draws over
the whole window (`sessionui/reader.go`, `passages_*.go`). no visit starts, a
live one ends, and no list is drawn beside it. the reader owns every key and
every click but item 3's option keys. the browser keeps one reader per
session until it quits, with its draft, its place and its way back. `ctrl-]`
leaves it for the table, or for the reader before it (rule 5). for tabs it is
a session on screen like any other:

1. `t`, the number column and the lifetime rule do not care how a session is
   shown.
2. a digit, `` ` ``, `0` and shift+enter open a managed session's reader where
   `enter` would, with `enter`'s refusals.
3. inside a reader, option with a digit, `` ` `` or `0` reaches the browser's
   key table and nothing else changes for the reader's keys: its plain digits
   and letters stay its own. the key leaves the reader as it is (draft,
   place, way back, an open question) and opens the tab's session, in a visit
   or in its own reader; like every way out of a reader it drops a send still
   waiting for the draft to save. what it opens does not lead back to the
   reader he left: a tab key is not a link. so two readers flipped with
   option+`` ` `` never stack up ways back, a reader he returns to by a tab
   key is as he left it, and a visit the key asks for that then fails to start
   says so in the table, not over the reader. main's own links differ on
   purpose: a child, a parent or a jump shows a way back, and a visit opened
   from a reader returns to it.
4. option+digit for the session whose reader is on screen changes nothing.
5. a refusal from inside a reader (`tab 7 is empty; nothing was opened.`, an
   unreachable machine) leaves it on screen and is written on its notice
   line, its last row. shift+enter's `no tab was added.` is written there
   too.
6. the session on screen is the reader's own: another's once he moved there
   by a link or by going back.
7. step 3's bar is the window's first line over a reader, at every width, in
   windows of 9 rows or more (a reader needs 8). the reader starts on line 2
   and is one row shorter. its tab wears `▐` in gold: a reader always has the
   keys. a reader run alone by `skid enter` has no bar.

not this record's, and main's own: a reader never marks its session seen; a
managed row is refused by the session pane's size rule though it uses no
pane; what the reader does with its other keys; a reader run alone by
`skid enter` has no table, so no tab key does anything there; each reader
opened leaves its local draft's lock file
(`passage-viewer/<handle>/<uuid>.json.lock` in the state folder) after quit,
so then the home is not unchanged. what was found wrong in the reader while
fitting tabs to it is in [managed-reader-findings](managed-reader-findings.md).

## what he sees

**in the list.** a session with a tab shows its number, quiet, in a column of
its own after the name lane, so the digits line up. the column is there only
while a tab exists. its two cells come out of the names' room before the
other lanes are admitted, as the cell for `▐` does (`layout.go:107-111`).
the tab bar (step 3, below) shows the tabs too.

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
  over a managed session's reader it is the window's first line at every
  width.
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
- from 162 columns the bar is as wide as the session. the right sidebar keeps
  its own first line.
- the bar keeps its ink whoever has the keys, as the right sidebar does; only
  `▐` changes. it is the map for the option keys, read while the session has
  them. (the build's choice, 2026-12-02, not his ruling.)
- over a reader the pointer underlines no tab: a reader's screen hears the
  pointer only while a button is held, and nothing on it is underlined. a
  click on a tab still acts. (the build's choice, as above.)

the rules above are silent on these, and each is the build's choice
(2026-12-02), not his ruling:

- the last tab's two blanks never count toward the fit: nobody sees them.
  counting them dropped the name on screen and its `▐` at 22 columns, where
  both fitted.
- with no tab on screen (the table, or a session on screen without a tab)
  names drop from the right end.
- every name is cut to 20 cells, the one on screen too.
- a name is quiet where the list's is: a row that cannot be attached.
- in the table the bar's one blank margin is the table's own and, as every
  table line, the bar leaves the window's last column blank. it stays under
  the strip while the strip shows the search box.
- a whole tab, number to mark cell, is the click's target. the pointer there
  underlines its name, or a nameless tab from its number to its sign.
- a click on a tab presses its digit's key, by the same code. so it is
  admitted where the digit is: from the key map it closes the map and acts,
  beneath a reader it parks a lost draft as option+digit does, and it does
  nothing where a fold or the search box takes the digit, a write is in
  flight or a quota reset waits. a tab is underlined only where its click is
  admitted, over the key map too. (a click on a row still acts in the search
  box and on a lost draft in the table.)
- a click that finds the listing changed under it says so where a refused key
  does: on the reader's notice line over a reader. the one change with no
  tab: in the list under a lost rename, group or parent draft, that notice is
  now cleared by the draft's next save, as a refused key's is; before it
  stayed.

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
  from a search begun in `needs input`. in a reader that shows a way back,
  `ctrl-]` goes back to the reader before and `t` is typed there (rule 5).
- under 110 columns `ctrl-]` ends the visit first, as today. to give the
  session he is in a tab he comes back with `enter`. if a reader opened that
  visit, `ctrl-]` lands in the reader and `t` is typed into its draft.
- the first tab moves every later lane two cells right, and the last one's
  removal moves them back. in the 28-column list a name of 12 or 13 cells
  then loses the `work` lane.
- the first tab made while a session is on screen takes one row from it, and
  it redraws once. removing the last tab gives the row back.
- in the table, from 13 rows, the first tab takes a line of the list for the
  bar and the last tab's removal gives it back.
- a drag the session's program began and released on the bar's line loses
  its last motion and its release, as one released on a divider, the list or
  the sidebar already does; that line was the session's before a tab
  existed. tmux ends the drag on the browser's pane, and
  `send-keys -M` sends a pointer event only to the pane under the pointer
  (evidence); only a report the browser forged in the program's own encoding
  could reach the session, which this build does not do.
- a session opened under the bar is one row shorter for every client attached
  to it, the phone too.
- from inside a session under 110 columns a refused option key shows
  nothing: its notice is in the list, which is covered. option+`0` walks the
  list's view from its cursor, both unseen from there.
- a notification's click opens its own window (`skid enter`); the tabs of a
  running browser do not learn of it.
- no list is drawn beside a managed session's reader (main's choice), so
  there the tab numbers are seen only on the bar. the session tree a reader
  can open in its shelf (162 columns and up) draws the list's rows without
  the numbers.
- a managed session's reader under the bar is one row shorter.
- a refusal on a reader's last row stands until the reader writes a notice of
  its own: it outlives leaving and reopening the reader, and while it stands
  the reader draws neither `agent needs an answer · option+i` nor its pending
  draft's line. shift+enter's `no tab was added.` stands the same way. the
  reader's own notices (`sent`, `source offline`) hold the line alike; that
  lifetime is main's.
- the reader's question (option+i), its diff and a window under 8 rows or 12
  columns draw no last row: a refused option key there shows nothing until
  the reader's last row is drawn again.
- a tab key pressed with the reader's question, its diff or its session tree
  open leaves it open. the reader shows it again when he comes back, and
  there `ctrl-]` does nothing until `esc` (rule 5). item 3: a tab key leaves
  a reader as it is.
- a reader can keep a way back from an earlier opening: it shows `← name`
  when reopened from the table or by a tab key, and `ctrl-]` there goes back
  to that reader, not to the table. after he tabbed away from a reader that
  showed one, that is item 3. after he went back from it, it is main's
  ([managed-reader-findings](managed-reader-findings.md)).
- inside a reader the browser reads the keys itself, and its key reader
  (escape timeout 50 ms) joins an escape and a digit, `` ` `` or `0` that
  follow within it into the option key: a tab key, and neither stroke reaches
  the reader. tmux's 1 ms join above is the session's; this is the reader's.
- `ctrl-]` and option+digit for the reader's own session, arriving in one
  read, end on the table: the option key finds the reader still on screen and
  changes nothing (item 4), then main's leave runs. typed apart they end in
  the reader. for another session the same read opens it and the late leave
  is ignored.
- a reader taken off screen before its first page arrives shows no page when
  it comes back, by a tab key or by `enter` (main's: it keeps the page off
  screen and every later read is told nothing changed;
  [managed-reader-findings](managed-reader-findings.md), item 8). two quick
  tab keys reach it: option+1 to a reader never opened and option+2 a tenth
  of a second later, with that reader's machine 150 ms away.
- a reader reopened within a second of its last page read can keep that
  read's poll and start another (main's; `ctrl-]` and `enter` do the same).
  option+`` ` `` between two readers makes each return one stroke, so quick
  round trips can add page reads until the reader is left for a second.
- from inside a reader, a tab key that starts a visit can show the table over
  the whole window for a frame. then, as on every switch, the session's pane
  is blank until the session draws ([switch-blank](switch-blank.md)), from
  110 columns beside the list. the other way the list can show for a frame
  beside the emptied pane, and the reader draws its frame before its page, as
  after `enter` (main's).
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
   - the open-as-`enter` function above.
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
   - inside a managed session's reader the browser's `Update` hands the
     table's option keys to the key table and every other key to the reader;
     the open-as-`enter` function takes the reader off screen, recording no
     way back to it, before it opens another session; a refusal goes to the
     reader's notice line. a reader run alone by `skid enter` keeps every key.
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
     `stageFits` take it. as built (review round 1): the 6th row is the
     rectangle's own rule, in `StageSize` and in `skid-place`, so `@skid_top`
     is 1 while a tab exists and only the first and the last tab need the
     call. tmux's resize hook places the session before the browser hears a
     resize, so a call for the 6th row came late.
   - `chrome` (`layout.go:50`) gives the table its bar line: no visit live,
     the groups drawn, 13 rows.
   - each tab is a pointer target that acts as its digit.
   - over a managed session's reader the browser draws the bar as line 1 and
     the reader below it: the reader is given the window's height less one
     wherever it is given a size (`resumeReader`, a resize), and pointer
     events their row less one; a press on the bar is the browser's. the
     reader's own layout, hit areas, diff and session tree then need no
     change: they are all in the reader's own rows. the reader asks the
     terminal for pointer motion only while a button is held, and that
     stays: over a reader no tab is underlined. a reader run alone by
     `skid enter` has no bar.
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
- **a managed session's reader,** with a stand-in worker in the rig: `t` on a
  managed row; a digit, `` ` `` and shift+enter open its reader; option+digit
  from inside a reader to a session in a visit, to another managed session,
  to itself and to an empty number; `` ` `` across a reader and a visit, both
  ways; from inside a visit, option+digit to a managed tab ends the visit and
  opens the reader; the reader's own keys, typed text and option+letter keys
  unchanged. what a tab key opens leads back to nothing: after option+digit
  from a reader to another reader, `ctrl-]` there shows the table; after ten
  option+`` ` `` flips between two readers, one `ctrl-]` shows the table;
  after option+digit from a reader to a visit under 110 columns, `ctrl-]`
  shows the table, not the reader. a reader left by a tab key with text in
  its draft has the text when he returns.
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
  `ctrl-]` left. the diff was then read from the code, not run; 2026-12-02 it
  was run on the merged tree (below).
- the same day, the rig, frames sampled while option+1 went from the
  stand-in's view to a bytelog session's visit and option+2 back, six of each
  at 130 and at 90 columns: to the visit, the table over the whole window for
  4 to 13 ms in 7 of 12, then at 130 the list beside a blank pane; the session
  drew 49 to 128 ms after the key. back to the view, no whole table; the list
  beside the emptied pane for 3 to 10 ms in 5 of 12, and at 130 the view
  without its page for 10 to 45 ms in 3 of 6.
- the same day, the rig at `c438f907`: `enter` on the stand-in's row,
  `ctrl-]` and quit added the view's
  `passage-viewer/<handle>/<uuid>.json.lock` to the home.
- the evidence above that names a view was run before main's reader
  (`c82a359c`). 2026-12-02, read from the merged code, not run: a reader's
  replies now reach it off screen and a late leave is ignored, so the
  in-flight state that stuck and the leave that closed a newly opened view
  are gone; one page read is in flight per reader, so the poll counts above
  are an upper bound; a click on conversation rows at 110 to 161 columns no
  longer selects a shelf row.
- 2026-12-02, the rig on the merged tree: 212 of 214 temporary tests passed
  unchanged; the two that failed check the home after quit, where main now
  also writes `quota/profile-bindings-v2.json`.
- 2026-12-02, the rig, on `c82a359c` and on the merged tree alike: a reader,
  a visit and quit add to east's home (the browser's) the reader's
  `passage-viewer/…/<uuid>.json.lock` and `quota/profile-bindings-v2.json`
  with its `.lock`, and to west's only the bindings and their `.lock`.
- 2026-12-02, the rig on the merged tree, 130 columns: a reader returned by
  the end of a visit it opened (its program's exit or `ctrl-d`) over a list
  left with `/zz` typing, a rename open or `x`'s question open: option+1 opened
  nothing and said nothing, or closed the hidden question, until `keys()`
  gave the table's keys under a reader; then each opened tab 1, option+7 was
  refused on the reader's last row, and without an option key the question
  was still there when `ctrl-]` left the reader. at 170 columns: a reader's
  diff open, option+1 started a visit and option+`` ` `` brought the reader
  back with the diff open; `ctrl-]` did nothing there and `esc` closed it.
- the same day, the rig: `enter` and `ctrl-]` in one write on a reader never
  opened, then `enter` again: no page, on `c82a359c` too. option+1 and
  option+2 in one write, or a tenth of a second apart with the reader's
  machine 150 ms away: the same. `ctrl-]` and option+1 in one write, tab 1
  the reader's own session: the table.
- the same day, after the fixes: the whole rig (261 temporary tests) three
  times, 260 passing each time. the one failure in two of them was a reader's
  `local draft is unavailable` under load
  ([managed-reader-findings](managed-reader-findings.md), item 7); in the third
  it was the list without its rows (not known, below). each passed when
  rerun. the reader's own keys, typed text, option+letter keys
  and `ctrl-]`, captured at 130 and 90 and run alone: 28 captures, the same
  cell for cell on `c82a359c` and on the branch. three later whole runs
  passed 261 of 261.
- 2026-12-02, step 3 after its first review, the rig (`suite/`) on this
  branch's tree. same cells as today with no tab: `float_cells.py`'s 33
  captures (the table, a session with either owner of the keys, the
  sidebar's states; 180x50, 130x40 and 100x30; full, plain and no colour;
  the pointer outside the window) on `f6b881da` and on this tree,
  `--compare`: 33 the same cell for cell. the 6th row, gamma under the bar,
  130x40 to 5, 40, 6, 5 and 6, `%1` polled every 5 ms or so: before, it sat
  on (29, 1, 101, 4) going down and (29, 0, 101, 40) or (29, 0, 101, 6)
  going up for 10 to 30 ms, in every crossing the reviewers ran (36 of 36);
  after, only the old and the new window's rectangles, and one size change
  each way. a drag gamma's program began, released on the bar's line at 90:
  with the compositor's drag, drag-end and up bindings rewritten to
  `send-keys -M -t %1`, the drag's end fired on `%0` at row 0 and the program
  got only its press and the motion inside its pane (the cost above). a
  pointer moved from a tab's name down into the session leaves the underline
  until the hover's rest ends (3 s later in the reviewer's run), as a list
  row's on `f6b881da`; along the bar and on focus loss it ends at once.
  the bar's tests (`bar_*.py` and `float_bar.py`): 87 of 87; the whole suite
  (every file under `tests/` but helpers and reviewers' evidence): 468 of
  468, no process left, and the two tests added after it (the bar under the
  search box, a name quiet where the list's is) with their files, 25 of 25;
  `scripts/check verify host` passed. seen only in the stand-in
  terminal: real ghostty, apple terminal and mosh NOT_RUN.
- 2026-12-02, step 3 as committed. a fresh verifier: the whole suite 470 of
  470 twice, the 33 captures the same again, the linux build and vet. then
  two changes by hand: a click on a tab and its digit key run one function
  (`press`), so the click also answers the list's notice and caption as the
  digit does; and a click does nothing while a quota reset waits, as the
  digit. after them the whole suite 470 of 470 in one run, no process left,
  and the gate. NOT_RUN: a click during a waiting quota reset, and the
  listing changing between a press and its release over a reader (each needs
  a race the rig does not stage).

## not known

- the keys in his real ghostty and apple terminal (his check), and whether
  they answer tmux's question for the window's size in pixels.
- the look in a real terminal. it was judged from generated frames.
- whether agents redraw cleanly when the bar takes or returns a row.
- why the rig's window once showed the list beside a newly started visit
  without its rows. in a reviewer's whole-suite run on 2026-12-02 (a reader's
  question open, option+1 to a bytelog session's visit at 130) it showed the
  strip and no list rows for 5 s; in a later whole-suite run (`T` on a row
  beside a visit, no reader) it showed the strip, the new row and the hint
  line, and the rows above the new one blank. so it is not the tab keys' path
  from a reader. the list's own pane was not captured either time, so whether
  the browser or only the rig's terminal lost the rows is not known: the rig's
  terminal ignores left and right margins (its README), but a session's
  redraw beside the list did not wipe the rows when probed. both tests passed
  when rerun, and 24 switches from a reader probed under the whole suite's
  load never showed a frame without the cursor, on the window or in the
  list's own pane.

## left out

tabs that stay connected; `enter` replacing a tab; a tab for every visit; the
session on screen drawn on the bar when it has no tab; a bar with no tabs;
keys to step through tabs, reorder them or reopen one; middle-click and
option+click; counts for hidden tabs; `needs input` on the bar; tabs for new
sessions; tabs ordered by urgency; tabs that survive a quit.

## resolved when

steps 1 to 3 ship with their proof and split screen has its own record, or
the owner strikes what he does not want.
