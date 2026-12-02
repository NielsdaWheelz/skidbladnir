# the session's pane goes blank on every switch

problem: opening another session kills the session's pane and starts a new
one (`respawn-pane -k`, `compositor/client.go:155`). the pane shows nothing
from the kill until the new session's first output.

impact: every switch flashes. [tabs](tabs.md) and its `` ` `` key make switching
more frequent. to another machine the blank lasts most of the wait.

this record is about a switch from one visit to another: sessions shown in
the session's pane. a managed session opens as a reader the browser draws,
with no pane and no attach (main, #479 to #488); a switch to or from one is
the browser's own repaint and is outside this record, as is the visit a
reader run alone by `skid enter` starts on its own terminal
(`sessionui/reader_terminal.go`). both must keep working: `terminalclient.Run`
stays one call that owns the terminal for one session and returns.

## evidence

macbook, 2026-11-30, loopback, a private gateway and private tmux servers;
the session's pane 131x48. scripts and logs are in
`~/Documents/code/tabs-scratch/spike/attach-latency` and `…/float-spike`,
outside this repository.

| switch | n | median | worst | pane blank, median / worst |
| --- | ---: | ---: | ---: | ---: |
| `enter` in the list, between two programs that redraw every row | 24 | 67.5 ms | 289 ms | 39.8 / 233.7 ms |
| `skid stage` respawned directly | 24 | 54.1 ms | 79.5 ms | 50.5 / 79.2 ms |
| a bare `tmux attach` respawned | 24 | 16.5 ms | 20.7 ms | 15.5 / 18.6 ms |
| a second pane, already attached, swapped in | 20 | 3.9 ms | 9.1 ms | never blank |

- where the 70 ms goes: the key reaching the browser 11 ms; one tmux command
  and the process start 21 ms; the gateway's four tmux calls in a row 28 ms
  (resolve, lifetime, wait for the client, count clients); the rest about
  4.5 ms, 2.4 of it starting `tmux attach`.
- to another machine the connection is four round trips and nothing is reused
  (tcp, tls, the upgrade, size then hello). estimate, not run: about 150 ms at
  20 ms and 310 ms at 60 ms, with 120 to 280 ms of it blank.
- started out of sight and swapped in once drawn, a stand-in program with a
  150 ms start showed no blank frame in 5 of 5; the respawn showed 182 to
  194 ms. 2 of the 5 swaps showed one torn frame under a millisecond, on a
  tmux standing in for the terminal.

## what a fix must hold

- **seen.** a session counts as seen once its first output is written
  (`terminalclient/terminal.go:114-143`). one drawn out of sight must not
  count until it is on screen, or a switch he abandons tells the phone he saw
  it. ([notification-visit-pane](notification-visit-pane.md) is a neighbour:
  the wrong pane acknowledged, where this would be an unseen one.)
- **typing during the wait** must not reach the session he is leaving. it is
  dropped until the new one is on screen, as during a handoff today
  (`sessionui/rail.go:113-114`).
- **one visit.** the death hook, the "unrequested visit" check and the right
  sidebar each assume one visit (`compositor.conf:97-110`,
  `sessionui/rail.go:186-190`). a visit that is starting must be told apart
  from the one on screen: which the list marks, whose death ends what, what
  a second switch during the wait does, and when an attach that never draws
  is given up. the browser hangs more on the one visit now: the reader a
  visit returns to (`visit.returnTo`), the right sidebar's poll and its pull
  request handoff, and [tabs](tabs.md)' two remembered sessions, which change
  when a visit is adopted. each must follow the visit on screen, not the one
  starting.
- a failed attach leaves him in the session he was in. today it has already
  destroyed it, except from a reader, which main brings back.

## two ways

1. a second pane, started hidden and swapped in. measured. it meets every
   point above in the compositor and the browser.
2. one long-lived program in the session's pane that connects to the next
   session while the old picture stays, and cuts over on the new one's first
   frame. one pane, one visit, the compositor unchanged, and it shortens the
   blank to other machines too. not run: the old session's terminal modes
   left behind, and the old attach's exit sequence, which leaves the
   alternate screen (`terminalclient/terminal.go:99-104`).

making the gateway's four tmux calls one or two, and sending the browser's
tmux command through a held control client, might save 25 to 35 ms locally
(a guess) and nothing of the round trips. it shortens the blank and does not
remove it.

[floating-session](floating-session.md) keeps the session's pane `%1` for
the server's life. the first way moves pane ids and would need the id kept
in a server option; the second fits as it is.

## resolved when

a switch between two sessions shows no blank frame in a sampled run, on
loopback and to another machine; a session drawn but never brought on screen
stays unseen on the phone; a failed attach leaves the old session on screen.
