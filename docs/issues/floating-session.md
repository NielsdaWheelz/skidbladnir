# floating session: the browser draws every cell that is not a session

the owner accepted the layout and pointer choices on 2026-12-04. the
[numbered-tab rules](tabs.md) supersede the bookmark examples in this
build record. visual checks on both real mac terminals remain open.

status: the owner approved this on 2026-11-30 as the way to draw the
[tab bar](tabs.md) ("lgtm on all four") and ordered the build on 2026-12-01.
built 2026-12-02 in branch `feat/tabs` as one cutover, the contract with it:
the conf (`skid-place`, `@skid_top` at 0, the float made at the first visit,
the shrunken layout aliases, the pointer bindings), `compositor/client.go`
(`Visit`, `State`, `Paint`, `StageSize`; `Side` gone) and `sessionui` (the
frame at the window's width, the sidebar's behaviours and the repeat press in
the pointer code, the list's own quiet, the dividers). no `%2`, sidebar
mailbox, border binding, parking window or revision counter is left; one
server option, `@skid_stage_press`, records whose gesture a drag is. the
spike's open questions are settled under evidence. [tabs](tabs.md) step 3
now sets `top` from go and draws its bar over the session. still open: his
ruling on what the build found (under 'what goes, what comes'); his look in
ghostty and apple terminal and over mosh. written against main at `964aac47`; the
branch now carries main at `c82a359c`. since the record was written main
removed F6, its mailbox and the old reader's popup, bound option with the
primary button, and made a managed session open as a reader the browser draws
over the whole window with no visit (#479, then #480 to #488). it also gave the right
sidebar more to click: links to the session's parent, children and sharers, a
children count that shows the branch in the list, a pull request row, commit,
push and pull steps, and diffs in a popup. the compositor's own files did not
change. the sentences below that main touched are brought up to it; line
numbers are as of `964aac47` and have moved, the quoted words still find their
lines.

## problem

beside a session tmux lays out three tiled panes: the list (`%0`), the session
(`%1`) and the right sidebar (`%2`), and draws the dividers. the browser paints
only the list. the sidebar is a pane with no program: the browser pipes a
picture into it (`Client.Side`, `compositor/client.go:253-264`), tmux records
its presses and releases in server options (`compositor.conf:35-38`, `:75-87`),
and the browser reads them back and matches them to the picture it sent
(`client.go:110-138`, `sessionui/side.go:246-266`).

what that structure cannot do, or does badly:

- a line over the session. tmux can lend only its status line (the window's
  very top, above the groups, no pointer underline) or a pane border (ten
  click targets, text in the divider's colour). a one-row pane over the
  session costs two rows and breaks the `window_panes` tests. so the
  [tab bar](tabs.md) has no home.
- the sidebar cannot see the pointer move, so nothing in it is underlined.
- each sidebar behaviour is built twice: once in the browser's pointer code
  for the list, once as conf bindings and revision numbers for the piped pane
  (the press fill, drag-off, the repeat press, "listing changed"). #478 added
  two aliases, three border bindings and a drag test for it
  (`compositor.conf:86-87`, `:123-124`, `:134-136`).
- a terminal resize gives the session two or three size changes (three when
  it crosses 162 columns), the last about 270 ms late, with the list squeezed
  to 3 columns in between. (the spike's measure; against the real conf the
  rig found one, the right one, on today's build too: evidence.)
- a split would be a fourth tiled pane and a second set of the conf's
  per-pane arithmetic (`compositor.conf:50-65`).

## the structure

- `%0` is the browser. it is the window's only tiled pane and always the
  whole window.
- `%1` is the session's pane: one floating pane with no border, made at the
  first visit, respawned for each visit, emptied when a visit ends, never
  destroyed.
- there is no `%2`.
- the browser draws the list, the dividers, the bar's line and the right
  sidebar, and leaves a gap. the session's pane covers the gap.

the session's rectangle, in cells, from the window's size and one number,
`top` (1 while the tab bar is drawn over a session, else 0). for a visit the
browser sets `@skid_top` to 1 while a tab exists; the rectangle takes that row only where
the window leaves the session 5 rows under it, so `top` is 0 in a window of 5
rows or fewer. (tabs step 3, review round 1: the conf's resize hook places the
session before the browser hears a resize, so the 6-row rule is the
rectangle's own, in `StageSize` and in `skid-place`, not the browser's.)

| window width | left | width |
| --- | --- | --- |
| under 110 | 0 | all of it |
| 110 to 161 | 29 | width − 29 |
| 162 and up | 29 | width − 29 − 33 |

its first row is `top`; its height is the window's height − `top`.

rules:

1. `%0` is the whole window at all times. no command resizes it.
2. the session's pane is `%1` for the server's life. it is the first pane the
   server makes after `%0`, so nothing else may make a pane, a window or a
   session there before the first visit. a popup takes no id.
3. the rectangle is that table and nothing else. the conf states it once, in
   `skid-place`. go states it once, in one function that `StageSize` and the
   browser's frame both use.
4. the pane is placed only while a visit is live, and before the session is
   spawned in the same command list, so a session starts at its final size.
5. with no session on screen the browser's pane is zoomed, as today
   (`compositor.conf:59-65`). that hides the session's pane and changes no
   pane's size.
6. the browser may paint any cell. tmux clips what the session's pane covers.
7. a visit is unchanged: one at a time, its id, its three ends (`rail`,
   `narrow`, `exit`), its outcome file, the keys and the returns counter. so
   is what the browser hangs on it: a visit opened from a managed session's
   reader returns to that reader on each end and on a failed start
   (`visit.returnTo`, `sessionui/rail.go`).
8. a managed session's reader is not a visit and uses no pane. it is on
   screen with no visit live, so the browser's pane is zoomed under it as
   under the table (rule 5) and the session's pane is hidden. the one
   exception lasts a single compositor call: a reader opened over a live
   visit is drawn before tmux has ended the visit. a reader run alone by
   `skid enter` has no compositor and is outside this record.

`skid-place` as it runs since tabs step 3, with the five numbers written out.
in the conf they come from `launch.go`'s substitutions (`SPLIT_COLUMNS`,
`WIDE_COLUMNS`, `RAIL_COLUMNS` + 1, `SIDE_COLUMNS` + 1, `MINIMUM_ROWS`), and
`@skid_top` starts at 0:

```
set -s command-alias[10] "skid-place=run-shell -C -t %0 'resize-pane -t %1 -x #{e|-:#{e|-:#{window_width},#{?#{e|<:#{window_width},110},0,29}},#{?#{e|>=:#{window_width},162},33,0}} -y #{e|-:#{window_height},#{?#{e|<:#{e|-:#{window_height},#{@skid_top}},5},0,#{@skid_top}}} ; move-pane -t %1 -X #{?#{e|<:#{window_width},110},0,29} -Y #{?#{e|<:#{e|-:#{window_height},#{@skid_top}},5},0,#{@skid_top}}'"
```

a visit is one list (`Client.Visit`, `client.go`), as built:

- the first visit: `new-pane -d -B none -E -t %0`, unplaced; `skid-place`
  places it below, so the conf states the rectangle once (rule 3). every
  later one: `skid-retire rail` if a visit is live.
- unzoom the browser if zoomed; set `@skid_top` (since tabs step 3);
  `skid-place`; `skid-select-stage`. the place
  comes first: `run-shell -C` runs the hooks the list has queued so far
  (evidence), so a selection before it would run the layout hook while no
  visit is live, which selects the list and zooms the browser over the
  session.
- `respawn-pane -k -t %1 -- skid stage …`.
- set `@skid_visit`, `@skid_live 1`, `@skid_end ''`; `skid-mark-return`. the
  selection's layout hook runs after the list, with the visit live.

`skid-layout` becomes: with one pane, nothing. with no live visit,
`skid-select-rail` unless the browser is active and zoomed, then zoom the
browser. with a live visit, `skid-place`. the `window-resized` hook keeps its
test (live, the list has the keys, under 110: retire) and then runs
`skid-layout`. `top` changes only while a visit is live.

## the pointer

today the conf decides what a press does by which pane it lands on. with one
pane for everything the browser draws, the rule is:

- every press, drag and release on the browser's pane reaches the browser,
  whoever has the keys. today a release needs the pane to be active
  (`compositor.conf:120-122`).
- a press moves the keys in two cases only: on the list's 28 columns, to the
  list (110 columns and up, as `skid-press` does today, `compositor.conf:72-74`);
  on the session, to the session. a press on a divider, the bar's line or the
  sidebar moves nothing. what the click then does may move them, as its own
  act: the table under the sidebar's behaviours says which.
- so under 110 a press on the bar cannot give a hidden list the keys.
- `MouseDown1Pane`, `SecondClick1Pane` and `TripleClick1Pane` bind
  `skid-press`. the border bindings go; no tiled border is left.
- a drag or a release reaches the session only in a gesture begun on it.
  tmux sends a drag's motion to the pane it began on but its end to the pane
  under the pointer, so `skid-press` records whether the press was the
  session's (`@skid_stage_press`) and the up, drag and drag-end bindings
  (`skid-pointer`) read it. this keeps today's "a gesture that began on the
  side stays with the side", and also ends today's unpaired release into the
  session from a gesture begun on a divider.
- `browserInput` (`sessionui/rail.go:236-240`) admits pointer events whose
  target is on the bar or the sidebar while the session has the keys. it
  still drops everything else then.
- the wheel reaches only the pane with the keys, as today.
- option with the primary button (press, drag, release) never moves the keys.
  it reaches the pane under the pointer if that pane has the keys and asked
  for the mouse, as #479 bound it: the browser's pane with no visit live (a
  managed session's reader saves a selection so), the session's program in a
  visit. those four bindings stay as they are.

the sidebar's behaviours (architecture, "The right sidebar publishes the
revision of its controls") move into the browser's pointer code and stay:

1. a press fills its row. drawn from the browser's own record of the press
   (`touch.pressed`), in place of `State.SideDown`. it fills while a fold or
   a write holds the list too, as today, and its release then acts on
   nothing (`admitsClick`).
2. a release acts on the same control if the fresh frame still holds it with
   the same operand; else, where the fresh frame holds another control or the
   screen still shows the pressed one, `listing changed. click again.`; a
   control gone to blank asks nothing, as today. the revision numbers go. as
   built, the fresh frame is read where the control was pressed, and a release
   off the control does nothing, as today's mailbox did. the list keeps its
   own rule (`sessionui/pointer.go`): a release off
   the pressed control in the frame on screen does nothing, and one on it
   that the fresh frame no longer holds answers so. a session
   link keeps its own second check, of the exact pane and of the family edge
   against the inventory (`sessionLinkRow`), and the children count its check
   that the session shown is still the link's (`revealFamily`).
3. dragging off the row cancels.
4. the press moves no keys. the answer to a click is written in the sidebar
   (`answerSide`), on the row above its rule where a commit's receipt shows
   (`sideReceipt`), not in the list's caption. (this record and main's
   architecture said its last row; `sideLines`, which this work leaves as
   main has it, puts it above the rule and the buttons.)
5. a click on a session (a sharer, the parent, a child) brings its row under
   the list's cursor first (`selectLinkedRow`): unfold, or show it where the
   view leaves it out, or change to `all` for a child in `needs input`; then
   it opens it.

what a click on each control does to the keys, unchanged by this work:

| control | the keys after the click |
| --- | --- |
| the folder or title (opens the editor), the branch (copies it), the pull request row (opens or copies its address), `commit`, `push`, `pull`, `resolve`, `create pull request` | where they were |
| a sharer, `↑ parent`, a child | with the session it opens: a visit's session, or the reader |
| the children count (`see all 7 children`) | with the list; the visit stays |
| a diff heading, a commit subject, `n to pull`, a changed file | with the popup while it is open, then where they were |

and the repeat press: a press on the sidebar within 300 ms of the last one
there does nothing. today tmux's double-click timer does this through the
`again` latch (`compositor.conf:85-86`), with a quirk on the fourth press
(architecture 2314–2316) that goes.

## colour

- **the list's quiet.** today tmux turns the list's default ink quiet while
  the session has the keys (`Client.Paint`, `client.go:245-248`), and only
  where the terminal's colours are known. the browser now does it itself: on
  that same path only, for spans in default ink only, on the list's 28 columns
  of every line, by giving the span the quiet role (bold kept; coloured spans
  untouched; a pointer underline keeps no colour of its own). the sidebar
  and the dividers are never quieted.
- **the session's quiet.** tmux still quiets the session's pane while the
  list has the keys. `Paint` keeps the window's two styles and exempts `%0`
  with its own `window-style fg=terminal`. it sets nothing on `%1`, which
  does not exist before the first visit, and a failed `Paint` ends the
  browser (`rail.go:271-273`).
- **the dividers** are the browser's own `│`. where the colours are known:
  gold while the session has the keys, quiet otherwise. on the plain 16-colour
  path: bright yellow, and default ink otherwise. with no colour, and before
  the colours are read: default.

## what goes, what comes

goes:

- the conf: the side's four options; `skid-down`, `skid-side-up`,
  `skid-again`, `skid-side-cancel`, `skid-side-clear`; the side branches of
  the up, drag and drag-end bindings; the three border bindings; the break,
  join, zoom-the-session and re-pin steps of the two layout aliases; the
  side's clear in the focus-out hook (`compositor.conf:35-38`, `:50-65`,
  `:75-87`, `:96`, `:120-136`).
- `State.Side`, `SideClicks`, `SideClick`, `SideDown`, their parsing and the
  pane count (`client.go:41`, `:44-46`, `:102-104`, `:110-138`, `:141`);
  `Client.Side` (`:253-264`); the parking window in `Visit` (`:152`); the
  border half of `Paint` (`:238-244`).
- in `side.go`: the piping of frames, the revision counter and
  `sameSideControls`, the matching of a recorded click to a sent frame (the
  first half of `sideClick`). what the sidebar says does not change;
  `sideLines` stays. the second half of `sideClick`, which opens a session
  link and shows a branch, stays in `side.go` as `sideClick`, which the
  pointer code calls for a release on the sidebar: a list row and a sidebar
  sharer are both `pointerAttach`, and only the sidebar's selects the linked
  row first.

comes:

- `skid-place`, and the float made at the first visit.
- the browser's frame at the window's width. the list keeps its 28 columns
  (`rail.go:176-179`); `paint` (`view.go`) pads each list line to 28 and
  appends a divider, the gap as blanks (or the bar on line 1), a divider and
  the sidebar's line. under 110 with a session on screen it is blank, or the
  bar's line. hover, clicks and the fresh-frame check use this one frame.
- "the sidebar is drawn" becomes a fact the browser computes (a visit is
  live and the window is 162 columns or more) for the places that read
  `state.Side` today (`side.go:130-153`, `side_actions.go:43`, `:74`, `:313`).
- the pointer rules and the colour rules above.
- the pointer underlines sidebar controls like any other.

what he will see change: the underline in the sidebar; the fourth-press quirk
gone; and the dividers and the list's quiet now change on the browser's
repaint after the keys move, a moment after tmux's own redraw would have.

the build recorded five more choices on 2026-12-02. the owner accepted them
on 2026-12-04.

- on a terminal skid holds to be 256-colour (the rig plays Apple Terminal so:
  `TERM=xterm-256color`, no `COLORTERM`; a real one and mosh are NOT_RUN),
  three of the sidebar's inks change shade: muted `#aaa69d` becomes colour 248 (a
  terminal's `$`, an idle `·`), moss `#76b082` becomes 108 (a ready `●`, the
  counts of additions), frost `#78a9c6` becomes 110 (a working `▸`; by the
  same renderer, not captured, the double underline of a sign whose work
  continues). these are the codes the list beside it already gets for those
  roles. cause: skid starts tmux's client with `-T RGB`
  (`compositor/launch.go`), so tmux sends truecolor to every terminal, and
  today's sidebar frame went to its pane past the browser's colour profile.
  the sidebar is now the browser's own cells and passes the profile as the
  list does. chosen because the alternative is a second painter that sends
  truecolor to a terminal the browser holds unable to show it. ghostty is
  truecolor and shows the same cells as today (evidence).
- a key the browser hears ends a press on the sidebar, as it ends one on the
  list; today's mailbox kept the press. one rule for a press.
- a gesture begun on a divider no longer ends with an unpaired release in the
  session. the press record that keeps a sidebar gesture out of the session
  closes it too.
- main's old rows after a resize ([rail-resize-repaint], removed with this
  change) are gone: after 162x32 → 162x10 → 161x10 → 162x32 beside a visit
  and the keys back to the list, the list equals a freshly opened one row for
  row; today's build leaves 17 rows wrong (evidence). the browser's pane no
  longer changes width when a visit starts or ends, and tmux resizes it once
  with the window. which of the two cured it was not isolated.
- the pointer's underline leaves a cell's own underline alone, so a sharer's
  sign keeps its double line for work that continues while its row is
  underlined.

[rail-resize-repaint]: https://github.com/NielsdaWheelz/skidbladnir/blob/c82a359c/docs/issues/rail-resize-repaint.md

this is not a small change. the code comes out about level (GUESS). the gain
is one painter, one map of what a click hits, and each pointer behaviour
written once.

## plan

one pull request.

1. the conf: `skid-place`, `@skid_top`, the shrunken layout aliases, the
   pointer bindings.
2. `compositor/client.go`: `Visit`, `State`, `Paint`, `StageSize` with `top`;
   `Side` goes.
3. `sessionui`: the frame at the window's width; the sidebar in it; its five
   behaviours and the repeat press in the pointer code; the list's own quiet;
   the dividers.
4. the contract. architecture: the compositor's paragraph (1718–1732: "a third
   pane … an empty pane with no process", the revision, the recorded cells);
   who owns the sidebar's pane (1520, 1543–1546); the hover list (1662–1664);
   what the browser's pane ignores (1675–1680); the sidebar's pointer
   paragraph (1684–1689: revisions go, behaviours stay); "the right sidebar
   excepted" (1891: still true, now by the pointer rule); the cost sentences
   (2282–2287, 2314–2321, 2338–2339); "tmux composes the rail, stage and
   right sidebar … since unzooming a live stage changes its size"
   (2472–2476); the session family section main added ("A branch reveal
   selects and unfolds that branch in the existing rail and gives it the
   keys") where it speaks of the sidebar's pane. the design language: who
   colours the dividers and who quiets the list (581–586); the press fill
   (593–595); main's family rows in the sidebar.

it must land before [tabs](tabs.md) step 3.

it constrains [switch-blank](switch-blank.md): a second pane swapped in moves
pane ids, which rule 2 forbids. that record's second way, one long-lived
program in the session's pane, fits; the first would need the session's id
kept in a server option.

proof:

- `scripts/check verify host`.
- a worktree build with a scratch home on `127.0.0.1`, never port 7341, in a
  private tmux server, the binary under `sandbox-exec` with that port denied.
- **same cells as today.** capture today's build and this one, the pointer
  outside the window, in each state that exists at 180x50, 130x40 and 100x30:
  the table; a session with the list's keys (not at 100); with the session's
  keys; the sidebar's states (at 180). every visible cell and style equal,
  the session's pane on the same rectangle. once more on the plain 16-colour
  path and with no colour.
- **same behaviour as today,** walked at each width: the first visit on a
  fresh server; `enter`; `ctrl-]` both ways; `ctrl-]` under 110 ends the
  visit; narrowing under 110 with the list's keys ends it and with the
  session's keys does not; `ctrl-d`; `x` on the session on screen; the
  session's own exit and its notice; a failed attach from the table and from
  another session; the checkout's diff (`d`, and a click on a changed file)
  over the whole window; a managed session's reader opened from the table
  and from the list beside a visit (the visit ends, the reader has the whole
  window, the session's pane hidden) and left again with `ctrl-]`; an option
  drag in that reader still saves a selection; a visit opened from a reader
  by a link returns to the reader on each of its ends; a click on the
  session and on the list each move the keys; a click on a divider moves
  none; the wheel moves none; a drag that leaves the session; Home and End;
  losing the terminal's focus ends the underline; a resize with nothing on
  screen keeps the table whole; quit.
- **the sidebar,** with the list's keys and with the session's: each control
  in the table above clicked, and the keys end where its row says; the press
  fill; drag off the row; two presses inside 300 ms; a click after the
  listing changed; a sharer outside the view; a parent and a child link, to a
  session in a visit and to a managed one; the children count; `e` and `d`.
- **resize.** 180x50 → 130x40 → 100x30 → 180x50 with a program in the session
  that logs each size change: one change on every step, grow or shrink, and
  the right one, as today (measured, evidence; the draft expected two on a
  shrink, and two or three today), the list and the bar never covered for
  more than a frame. and main's own sequence ([rail-resize-repaint]):
  162x32 → 162x10 → 161x10 → 162x32 beside a visit, then the keys to the
  list; say whether old rows still survive.
- **the bar's row.** `top` to 1 and back with a session on screen: one size
  change each way.
- the owner's look in ghostty and apple terminal, and over mosh.

## evidence

macbook, 2026-11-30, tmux 3.8 on private servers with a tmux standing in for
the terminal (`~/Documents/code/tabs-scratch/study/float-spike.md`,
`float-gaps.md`, `host-spike.md`; scripts under `spike/`; outside this
repository). the rig used the real conf's options with its own bindings.

- `new-pane -B none -x -y -X -Y` puts a pane on the exact cells asked for with
  no border cell. `-E` makes it empty.
- the first `new-pane` on a fresh server is `%1`. a popup takes no id; any new
  window or session does.
- with no bindings, presses, releases, wheel and plain pointer motion go to
  the pane under the pointer, exact at all four edges, whichever pane has the
  keys.
- with the session's pane's input off, a press on it still fires the root
  binding and names `%1`. (the F6 binding, since removed by #479, saw `%1`
  when it had the keys.)
- `respawn-pane -k` on the float keeps its id and its place. placed first in
  the same command list, the new program starts at the placed size with no
  size change.
- zooming the browser's pane hides every cell of the float; zoom and unzoom
  send neither pane a size change; the float returns to the same cells. two
  visits started from the zoomed state, sampled every half millisecond,
  never showed it in a wrong place. `new-pane` unzooms by itself. zooming
  `%0` while it is the only pane does nothing.
- `skid-place` was exact in 21 placements at 180x50, 130x40 and 100x30 with
  `top` 0 and 1.
- `top` to 1 and back with a live session: one size change each way, the
  rectangle right within 2 ms.
- resize with `skid-place` as the hook, a session live: the rectangle is
  right from 7 to 13 ms after each step. a grow gives one size change. a
  shrink gives two: tmux's own clamp, then the right size at about 270 to
  300 ms. today's conf gave three for 180 → 130 and two for 130 → 100.
- `pane-died` fires for the float. a popup covers it and leaves it intact.
  per-pane `window-style` works on it. retire (`respawn-pane -kE`), zoom and
  a later visit keep `%1` and the rectangle.
- the browser's pane repainting every cell at 120 hz changed no cell of a
  float in 407 sampled frames.
- a drag that begins in the session and ends outside it loses its release,
  for a float and for today's tiled pane alike (architecture 2320).
- two floats side by side with one column between them are exact.

macbook, 2026-12-02, tmux 3.8, the build in this branch: its browser and real
conf under the rig in `~/Documents/code/tabs-scratch/suite` (a tmux stand-in
terminal, private servers; tests `tests/float_*.py`), and probes on private
servers under `~/Documents/code/tabs-scratch/spike/` (`float-real/`,
`fix-r1/`). this settles four of the spike's open questions.

- the real conf's aliases, hooks and bindings with a float: every
  `float_*.py` test drives the browser built from this branch with its conf.
- the real browser painting under a live float: a painter redrawing every
  row 30 times a second beside the list, which repainted on each of 20 cursor
  moves, showed only its own rows in the session's rectangle in every sampled
  frame (`float_structure.py`).
- `resize-pane` on the float, `%0` zoomed: it unzooms the window and shows
  the float; `move-pane` on it fails while zoomed; the record's `skid-place`
  unzooms (`float-real/RESULTS.md`, A). rule 4 is load-bearing: the conf
  places the pane only while a visit is live, and the visit unzooms first.
- the wheel that left the float with the keys: against the real conf's wheel
  bindings, four variants, `%0` kept the keys. the spike's own binding ran
  `copy-mode -e -t =` for a program without the mouse, which put the float in
  copy mode and made it active, every time (`float-real/RESULTS.md`, B).
  `float_pointer.py` guards it across three visits.
- `run-shell -C` runs the hooks queued so far: in one command list,
  `select-pane ; set @x 1` ran `window-pane-changed` after the list (it saw
  1); with `run-shell -C` between them the hook ran inside it (it saw 0)
  (`fix-r1/hookflush.sh`).
- a drag's end goes to the pane under the pointer: before the press record,
  a press on the sidebar dragged into the session and released there gave the
  session an unpaired release (`\e[<0;52;5m`, the round-1 review's run);
  after it, none, and a gesture begun on the session still reaches it whole
  (`float_pointer.py`).
- same cells as today: 33 captures of `float_cells.py` from today's build
  (`2c767664`) and this one, the pointer outside the window, at 180x50,
  130x40 and 100x30 on the full, plain (256-colour) and no-colour paths: 29
  equal cell for cell, the session's pane on the same rectangle. the four
  plain-path captures with a sidebar differ in its muted `$` (`#aaa69d`, now
  248) and moss counts (`#76b082`, now 108), no other cell. the second verify
  pass's captures at 180 (`verify-p2/verify_extra.py`): full colour played as
  Apple Terminal differs the same way, the plain path played as ghostty
  (truecolor) is equal. a sidebar with a working, a ready and an idle sharer
  on both of those 256-colour paths (`fix-p2/inks.py`) differs in the three
  signs (`#78a9c6` now 110, `#76b082` 108, `#aaa69d` 248) and the moss
  counts, no other cell.
- a press on the sidebar while the close fold is open, or while an interrupt
  to a paused gateway is pending, fills its control on today's build and on
  this one, and its release runs nothing (`float_sidebar.py`).
- tmux 3.8, its client started with skid's `-T RGB`, sends a terminal with
  `TERM=xterm-256color` and no answers to its queries those two inks as
  `38;2;170;166;157` and `38;2;118;176;130`; without the flag it sends
  `38;5;248` and `38;5;108`, what the browser's renderer now sends
  (`fix-p1/rgb256_flags.py`, run with and without `-T RGB`; the verify pass's
  `verify-p1/rgb256_flags.py` first). the build's own reading, from a run
  without the flag (`fix-r1/rgb256.py`), had said such a terminal sees the
  same cells; it does not.
- resize against the real conf, a sizelog program in the session, the
  session's keys, 180x50 → 130x40 → 100x30 → 180x50 three times on each
  build (`fix-p1/probe_resize.py`): every step, grow or shrink, gave the
  program one size change, the right one (today 0.59 to 0.61 s after the
  resize; with the float 0.34 s on 130 → 100 and 100 → 180, 0.59 s on
  180 → 130), and `%1`, polled every 5 ms or so, went straight to its final
  rectangle 63 to 87 ms after it, with no clamp. the spike's counts (two on
  a shrink with the float; two or three on today's conf) did not reproduce;
  the spike's rig had its own bindings and hooks, and which difference
  accounts for it is not known. a terminal that reports intermediate sizes
  while its window is dragged is not modelled (the stand-in resizes in one
  step).
- main's resize sequence, 162x32 → 162x10 → 161x10 → 162x32 beside a visit
  with fourteen sessions, then the keys to the list (`float_resize.py`, run
  on both builds the same hour): today's build (`2c767664`) drew 17 of the
  list's rows unlike a freshly opened browser's at that size (row 0 read
  ` $  n04` where the view strip belongs); this build drew none unlike.
- not clicked: the pull request row and `create pull request`. the rig has no
  forge. what stands in for the run: a press on the sidebar moves no keys
  whatever control is under it (the conf's rule is by column), and `click`'s
  cases for those two controls are main's lines, unchanged.

## not known

- real ghostty: tearing and its synchronized output. apple terminal and mosh.
- floating panes are one tmux release old. 3.7 called them "an early
  release"; resize, move and swap on them arrived in 3.8.

## if it fails

the pull request is one unit and reverts as one. [tabs](tabs.md) step 3 then
waits. tmux's status line is a different design (the bar above the groups, no
underline, its own click mailbox) and needs his ruling again.

## resolved when

it ships with its proof.
