# the session's pane goes blank on every switch

status: held separately on `feat/tabs` at `74d79b5b`. its gateway and cutover changes start at `a13ab725`. this tabs-only branch retains the earlier design record. the design
below was worked out on 2026-11-30 against main at `964aac47`
(`~/Documents/code/tabs-scratch/study/switch-blank-design.md` on macbook, with
its runs) and is fitted here to what the branch holds now: main's managed
reader (#479 to #488), the [floating session](floating-session.md) and the tab
bar. where the study and this record differ, this record is the rule. the
study's measurements and its rejected alternatives are not repeated here.

problem: opening another session kills the session's pane and starts a new
one (`respawn-pane -k` in `Client.Visit`). the pane shows nothing from the
kill until the new session's first output.

impact: every switch flashes. [tabs](tabs.md) and its numbered shortcuts make
switching more frequent. to another machine the blank lasts most of the wait.

this record is about a switch from one visit to another: sessions shown in
the session's pane. a managed session opens as a reader the browser draws,
with no pane and no attach; a switch to or from one is the browser's own
repaint and is outside this record, as is the visit a reader run alone by
`skid enter` starts on its own terminal. both keep working:
`terminalclient.Run` stays one call that owns the terminal for one session
and returns.

## what was measured before the design

macbook, 2026-11-30, loopback, a private gateway and private tmux servers;
the session's pane 131x48 (`spike/attach-latency`, `spike/float-spike`).

| switch | n | median | worst | pane blank, median / worst |
| --- | ---: | ---: | ---: | ---: |
| `enter` in the list, between two programs that redraw every row | 24 | 67.5 ms | 289 ms | 39.8 / 233.7 ms |
| `skid stage` respawned directly | 24 | 54.1 ms | 79.5 ms | 50.5 / 79.2 ms |
| a bare `tmux attach` respawned | 24 | 16.5 ms | 20.7 ms | 15.5 / 18.6 ms |

to another machine the connection is four round trips and nothing is reused:
about 150 ms at 20 ms and 310 ms at 60 ms, most of it blank (estimate).

## what a fix must hold

- **seen.** a session counts as seen once its picture is on screen. one
  drawn out of sight must not count, or a switch he abandons tells the phone
  he saw it.
- **typing during the wait** reaches neither session.
- **one visit.** the visit on screen and the one starting are told apart
  everywhere: which the list and the bar mark, whose end ends what, the
  reader a visit returns to (`visit.returnTo`), the right sidebar's poll,
  [tabs](tabs.md)' two remembered sessions. each follows the visit on
  screen.
- a failed attach leaves him in the session he was in, in every respect.

## the answer

the session's pane runs **one long-lived stage**. a switch does not respawn
it. the browser records the request in the compositor and turns off the input
to the session's pane; the keys stay where they are. it then signals the
stage. the stage dials the new session while the old connection keeps
drawing. when the new host's first redraw has arrived whole, the stage claims
the switch in the compositor, which makes the new session the visit and gives
it the keys. the stage then writes a reset and that redraw in one write,
inside a hold, and drops the old connection. tmux draws the new picture in
one pass.

six rules make it exact:

1. the gateway attaches with `-T RGB,sync` (`tmux/attachment.go`). the
   attach's first redraw then arrives between `\e[?2026h` and `\e[?2026l`,
   and the end of that first bracket is the only exact sign that the first
   picture is whole. only the first bracket is relied on.
2. the stage writes only whole sequences, by tmux's own parser rules (the
   scanner, below). a stream cut mid-sequence would leave the pane's parser
   in it.
3. the stage keeps the pane in the alternate screen: it enters it at start
   and again when a shown session ends. a screen change next to the hold
   breaks the hold.
4. the claim, the cut-over write and the change of the shown connection are
   one step of the stage's loop. input handled before that step goes to the
   old session, input handled after it to the new one.
5. while a switch is pending, `%1`'s input is turned on only by the claim or
   by the switch's failure. `skid-select-stage` turns it on only when no
   switch is pending.
6. the last thing asked for wins, and what was pending is closed unseen: a
   second switch replaces the first; a reader opened during a wait ends the
   visit and the pending switch together. nothing is refused. (the study
   refused a reader during a wait. main's reader now ends the visit it
   covers, so there is nothing to keep apart: no stage is live under a
   reader, and a visit started from one is a first visit.)

the way not taken: a second pane, attached out of sight and swapped in once
drawn. measured on the same rig: 3.9 ms median, 9.1 ms worst, never blank,
20 of 20. it moves pane ids, where the [floating session](floating-session.md)
keeps the session's pane `%1` for the server's life; the compositor would
hold two visits, with two panes to die; and an attach hidden in a pane draws
before he sees it, so "seen" would need a signal of its own. the stage
instead holds the second connection inside one pane and one visit, and it
shortens the wait to another machine too.

## who owns what

| fact or act | owner | where |
| --- | --- | --- |
| a request: `@skid_next` (visit id), `@skid_next_ref` | the browser writes it in `Client.Visit` | compositor options |
| input off from the request until the claim or the failure | tmux: the request's list runs `select-pane -d -t %1` and moves no keys | the request's list; `skid-select-stage` |
| the keys at a switch | the claim selects `%1` and turns its input on, as every visit gives the new session the keys | the claim |
| the visit on screen: `@skid_visit`, `@skid_live`, `@skid_end` | the browser for a first visit (respawn); the claim for a switch; retire and `pane-died` end it | as today, plus the claim |
| a stage that takes requests in place: `@skid_stage` (its pid) | set by the stage's first claim; cleared by the respawn list, `skid-retire` and the stage's leave | compositor option |
| dialing, holding two connections, the cut-over, the give-up, the acknowledgement | the stage | `terminalclient` |
| the command texts: request, claim, failed, leave | the compositor package | `client.go` (the browser's side), a new `stage.go` (the stage's side) |
| a bracketed first redraw | the gateway | `tmux/attachment.go` |
| the visit on screen and the one starting, in the browser | `rail.visit`, `rail.next` | `sessionui/rail.go` |

## the compositor

states: **table** (`@skid_live 0`); **live W** (`@skid_live 1`,
`@skid_visit W`, `@skid_next ''`); **live W, pending V** (also
`@skid_next V`, `@skid_next_ref R`, `%1`'s input off, the keys where they
were).

- `@skid_next` is nonempty only while a stage that has claimed is live.
  while it is nonempty `%1`'s input is off.
- `@skid_stage` names the live stage's pid or is empty.

`Client.Visit(ref, top)` is one command list with three branches. each sets
the bar's row, `@skid_top`, and places the pane, as it does today:

1. one pane in the window: the first visit on the server. the floating
   session's first visit, then the respawn list.
2. `@skid_live`, `%1` not dead and `@skid_stage == #{pane_pid}`: **in
   place**. set `@skid_top` and `skid-place`; set `@skid_next V` and
   `@skid_next_ref R`; `select-pane -d -t %1`; `run-shell -b -t %1 'kill
   -USR2 #{pane_pid}'`. it moves no keys. the place moves nothing unless the
   request made the first tab (shift+enter), when the session on screen gives
   the bar its row at once.
3. otherwise the **respawn list**, as built for the floating session, with
   `set -s @skid_stage ''` before the respawn and the stage's new flags:
   `skid stage --compositor D --tmux T --visit V --ref R`.

the stage's commands:

- **claim(PID, V)**: guarded by the pane's live process being PID and by
  `@skid_next == V || @skid_visit == V`. sets `@skid_stage PID` and
  `@skid_visit V`. if `@skid_next == V`: clears it, `select-pane -t %1 ;
  select-pane -e -t %1 ; skid-mark-return`. ends with `skid-wake` and
  prints `claimed`. a refused claim prints nothing. sent twice it does what
  it did once.
- **failed(PID, V)**: sent after the stage writes `outcome-V`. guarded by the
  pid and `@skid_next == V`. clears `@skid_next`; `select-pane -e -t %1` if
  `%1` is active; `skid-wake`; prints `failed`. a refused one prints
  nothing, and the stage removes `outcome-V`: a newer request replaced V.
- **leave(PID)**: sent when the shown connection ends with nothing pending.
  if the pid matches and `@skid_next` is empty it clears `@skid_stage` and
  prints `exit`; otherwise it prints `@skid_next` and `@skid_next_ref` and
  the stage takes that request. tmux so orders the stage's exit against
  requests.
- a lost answer (the 1 s bound): the stage reads `@skid_visit` and
  `@skid_next` once and settles it. for a claim, `@skid_visit == V` is
  claimed, `@skid_next == V` means it did not run and is sent again, else
  refused. for failed, `@skid_next == V` means send again. leave is sent
  again. a second error ends the stage with an outcome.

the conf: `@skid_next ''` and `@skid_stage ''` at start. `skid-select-stage`
becomes `if -F '#{==:#{@skid_next},}' 'select-pane -e -t %1' ; select-pane -t
%1`. `skid-retire` also clears `@skid_next` and `@skid_stage`, before `set -s
@skid_end`, which takes the alias's argument. `pane-died` for `%1` also
clears `@skid_next`.

the browser's guarded calls (`Keys`, `Table`, `Top`) name the visit
on screen. between a claim and the browser's next read tmux already names V
while the browser still holds W. so each guard accepts either id the browser
holds, the visit's and the pending one's. `Table` so ends whichever is live
and the pending switch with it.

## the stage

one process per respawn, in `%1`. it holds `shown` (zero or one connection)
and `pending` (zero or one).

- start: catch SIGUSR2; write `\e[?1049h`; pending = dial(the visit and ref
  of its arguments).
- SIGUSR2: read `@skid_next` and `@skid_next_ref`. if it names the pending
  visit, nothing. otherwise close the pending connection unseen; if the
  request is not empty, dial it.
- pending output: through the scanner, held. at its first whole
  `\e[?2026l`, claim. claimed: write the cut-over (below) in one write,
  close the shown connection, pending becomes shown, and only now does the
  acknowledgement start. refused: close the pending connection unseen.
- the pending connection fails (a dial refusal, an error frame, an attach
  that ends, or no first redraw within 10 s of its request): write
  `outcome-V`; if V came by request send failed(V); if nothing is shown
  send leave, and exit or take the newer request. a first visit that fails
  exits.
- shown output: whole sequences, written as they come.
- input: forwarded to the shown connection. during a wait tmux sends none.
- resize: the settled size goes to every open connection.
- the shown connection ends: write `\e[?1049h`; nothing is shown. with a
  pending connection, keep waiting. with none, send leave.
- exit: if a visit was claimed, write its `outcome-<visit>`, then the reset
  and `\e[?1049l`.

the scanner follows tmux 3.8's pane parser as it ran (the study's
`rvc/facts*.py`), about 50 lines; `charmbracelet/x/ansi`'s parser ends
strings elsewhere and is not used:

- ground: text and C0 controls, CAN and SUB included. a UTF-8 lead byte
  waits for its continuation bytes. a stray byte from 0x80 up is whole.
- ESC starts an escape from every state except a DCS body. then 0x20–0x2F
  are intermediates until a final 0x30–0x7E; `[` starts a CSI ended by
  0x40–0x7E, and a C0 control inside it runs and the CSI goes on; `]`
  starts an OSC ended by BEL; `_`, `^`, `X` and `k` start strings BEL does
  not end; `P` starts a DCS: parameters until a final 0x40–0x7E, then a
  body only `ESC \` ends, in which ESC, CAN, SUB and BEL are data.
- CAN and SUB end every state except a DCS body. ESC ends a string and
  starts a new escape, which makes `ESC \` an ST.
- it reports a `?2026l` only when that is a whole CSI by these rules.
- it holds at most 1 MiB (tmux's `input-buffer-size`). past that it writes
  what it holds and keeps its state.

the cut-over write, in order: ST (`\e\\`); `\e[?2026h`; the reset (today's
exit list in `terminalclient` without `1049l`, plus cursor style `\e[0 q`,
cursor colour `\e]112\e\\`, the title pop `\e[23;0;0t`, the hyperlink close
`\e]8;;\e\\` and the progress clear `\e]9;4;0\e\\`); V's held bytes through
its first `\e[?2026l`, which ends the hold; V's bytes after it in the same
read. never in the reset: `\e]104`, `\e]110`, `\e]111`, RIS, or a `1049`
that changes the screen. each ends the hold.

## the browser

`rail.next` is the visit starting; `rail.visit` the one on screen.
`readRail(attempt)` runs in this order:

1. settle the held switch. while `rail.next` is set and the compositor's
   pending id is not its id: if the compositor's visit is its id, it becomes
   the visit (the cut-over). otherwise read its outcome and, if there is
   one, say `attach failed for X · summary`. either way drop it.
2. then the attempt: the compositor's visit is its id, adopt it (the respawn
   path, or a switch already claimed); the pending id is its id, it becomes
   `rail.next`; neither, it failed.
3. then the unrequested-visit check.

what follows the visit on screen, at the cut-over and not before:

- the list's `▐`, the bar's `▐`, the right sidebar's session and its poll.
- [tabs](tabs.md)' two remembered sessions. a switch that fails or is
  replaced changes neither.
- `returnTo`. a pending visit carries its own (none: only a reader gives
  one, and a visit from a reader is a first visit). the visit on screen
  keeps its reader until it is replaced, so after a failed switch its end
  still returns there. main clears it when an onward `enter` is asked
  (`rail.go`, "an onward visit supersedes the reader that opened this
  stage"); that moves to the cut-over and to the end of a visit whose
  onward start failed.
- `rail.closing`, the close of the session on screen.

`enter`, a digit or a click for the session on screen while a switch is
pending is a new request for that session, not a key return: it replaces
the pending one. for the pending session itself it does nothing.

a managed row opened during a wait opens its reader as always: `Table` ends
the visit and the pending switch (rule 6).

## what each thing does, by state

| | live W, nothing pending | live W, pending V |
| --- | --- | --- |
| the list's mark, the bar's mark, the sidebar | W | W, until the claim |
| typing in the session | reaches W | dropped by tmux, from the request to the claim |
| the keys | where he put them | where they were at the request. at the claim V gets them |
| `ctrl-]`, 110 columns and up | keys to the list | keys to the list; the list works. at the claim the keys move to V |
| the list's `ctrl-]` back, a click on the session | keys to W | keys to `%1`, its input stays off |
| `ctrl-]` under 110 | ends the visit | ends both: V is never seen |
| `ctrl-d` from the list | ends the visit | ends both |
| a second switch, by any key or click, option keys from inside included | in place | replaces V, which is closed unseen. if V had claimed first, it is a switch from V |
| `enter` on W's row | key return | a new request for W |
| a managed row's `enter`, or a tab key to one | ends the visit, opens the reader | ends both, opens the reader |
| resize | the settled size to W | to W and V |
| W's session ends | the stage leaves; the visit ends | its host's last frame, then blank until V is claimed. if V then fails the visit ends, with both notices |
| V fails | | W stays on screen, the keys where they were, input back if `%1` has them, `attach failed for V · …` in the list's notice |
| V never draws | | given up 10 s after its request, as a failure |
| the stage crashes | the visit ends | the visit and the pending switch end together |

## what goes

- the respawn on every visit. it stays for a first visit and whenever no
  stage has claimed.
- `presented` at the first output byte: a session is seen after its claimed
  cut-over write.
- the stage's `--outcome <file>` flag and the one-connection `RunStage`,
  with the `stage bool` branches in `stream`. `skid enter` keeps `Run`, one
  connection; the two share the dial, the hello, the reader and the resize
  settle.

## costs, said once

- **the gateway changes for every attach.** the phone and `skid enter` get
  a bracketed first redraw too. a host's tmux needs `sync` (3.2 or later).
  a browser with this change cannot enter a session on a host whose gateway
  lacks it: no bracket ever comes and the attach is given up after 10 s.
  there is no fallback, by his rule. so a release updates every other host
  first and the computer he views from last. an old browser against a new
  gateway works.
- **a tear that can remain.** a full repaint of the compositor's window
  during the few milliseconds tmux parses the cut-over write draws the new
  picture half over blank. tmux repaints in full when its terminal falls
  behind, on a resize and when a popup closes. the study saw it in 1 of 240
  switches of a 106 KB picture, none in 60 plain ones.
- **typing during the wait is dropped**, 35 to 400 ms, at worst 10 s. today
  it reaches the new session.
- **nothing on screen says a switch is under way.** the old picture stays.
- **the keys go to the new session at the claim**, as at every visit. a
  `ctrl-]` to the list during the wait is overridden when the switch lands.
- **a hung switch** holds the old session with its input off for up to
  10 s. from 110 columns `enter` on the old session's row redials it. under
  110 only `ctrl-]`, which ends both.
- **keys typed between the claim and the drawn picture**, a few
  milliseconds, reach the new session before it shows.
- **a switch made before the first visit's first claim** still respawns, as
  does every visit from the table or from a reader: those blank as today.
- **the stage is a compositor client**: two tmux runs per switch, a third
  when a session ends, two connections during a wait.
- **a string longer than 1 MiB** is written as it comes; tmux discards it.
- **apple terminal** has no synchronized output: the new picture arrives in
  one burst and a paint mid-burst would show a mixed frame for under a
  millisecond, where today it shows 40 ms or more of blank.
- option+digit from inside a session: keys typed in the 20 ms before the
  browser's request still reach the old session ([tabs](tabs.md), costs).

## plan

two parts, one pull request.

1. the stage and the gateway. `-T RGB,sync`; the long-lived stage loop with
   its scanner, the alternate screen rule, the first visit's claim and
   cut-over, leave and exit, an outcome per visit; `compositor/stage.go`;
   the stage's flags. `Client.Visit` still respawns every time. after this
   part everything works as before and a session is seen at its claim.
2. the switch in place. `Client.Visit`'s in-place branch, `@skid_next`, the
   pending connection, failed, a request taken at leave, the guarded
   `skid-select-stage`, the clears; the browser's `rail.next`, the settle
   order, the guards that accept either id, and everything listed under
   "what follows the visit on screen".

the contract: the compositor's paragraph (the request, the claim, the input
rule); the stage (long-lived, its four rules, the cut-over, the lost
answer); "a visit starts on" gains the claim; the gateway's attach asks for
synchronized updates; the costs. [tabs](tabs.md): the remembered sessions
change at the claim. [floating-session](floating-session.md): `%1` is
respawned for a first visit or when no stage that has claimed is live, a
switch replaces the session inside it, and a visit has a fourth end,
replaced at a claim, which writes no `@skid_end`.

proof:

- `scripts/check verify host`.
- the real stage, a private gateway and the rig's delaying relay at 20 ms
  and 60 ms, in a private compositor under `sandbox-exec`. the stand-in
  terminal sampled together with its hold flag. 30 switches each: no blank
  frame, and no torn frame outside a hold on switches where the compositor
  discarded nothing. once more with 24-bit first pictures of about 110 KB at
  60 ms.
- **seen**: V2 then V3 40 ms apart, V2 stays unseen on the hub and V3 is
  seen; 40 double switches, an acknowledgement only for a claimed cut-over
  and never "unrequested visit"; `ctrl-d` and a reader opened during the
  wait, nothing acknowledged.
- **a failed attach**: a gone session, then a link that never draws, each
  asked from the session and from the list. the old session is on screen in
  every frame, the keys end where they were, its reader is still where its
  end returns.
- **typing**: bytes typed before the request reach W; during the wait
  neither, after `ctrl-]`, the list's `ctrl-]` back and a click on the
  session included; after the claim V.
- **the exit race**: a request made before the stage's leave runs is cut
  over; one made after it respawns.
- **a lost answer**: a tmux wrapper that runs the claim, or failed, and
  then reports an error; the stage settles each by its one read.
- **modes**: the pane's formats after a cut-over equal a fresh pane's after
  the same attach, on one host and across two.
- every earlier test, the tab keys and the bar among them.
- only he can: his look in ghostty and apple terminal, one real switch to
  another machine, the phone.

## not known

- a host's tmux older than 3.8 with `-T RGB,sync`: whether its first bracket
  closes the whole first screen. needs his word to touch a host.
- the phone's terminal with bracketed redraws. `skid enter` in apple
  terminal and ghostty.
- ghostty itself: whether it keeps up with a colour-heavy session, so tmux
  never discards.
- a resize during the wait. the old session ending within milliseconds of
  the new one's claim.

## resolved when

a switch between two sessions shows no blank frame in a sampled run, on
loopback and to another machine; a session drawn but never brought on screen
stays unseen on the phone; a failed attach leaves the old session on screen.
