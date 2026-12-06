# split screen: two sessions side by side

status: not designed, not built. the owner named it on 2026-11-30 as "a later
pr" after tabs. it was [tabs](tabs.md)' step 4 and is its own record now.

problem: one session is on screen at a time. to watch one agent while
steering another he switches back and forth.

impact: every look at the second session costs a switch and hides the first.

## what is ready for it

- a tab names a session, not a pane. the same tab can be shown in either
  half.
- "on screen" is said of the session's pane, so the rule extends to two.
- the tab bar lies over the session's columns, not over a pane.
- the browser's pane is the whole window and draws every cell that is not a
  session ([floating-session](floating-session.md)), so it can draw the
  column between two sessions and a bar over each.
- two floating panes side by side with one column between them are exact on
  tmux 3.8 (run 2026-11-30, `~/Documents/code/tabs-scratch/study/float-spike.md`
  on macbook).

## what it needs before a line is written

1. the key that opens a tab beside the session on screen, and the one that
   closes a half.
2. which half a digit, `` ` `` and `enter` act on, and how he moves between
   halves. `ctrl-]` already means the list.
3. the rule that keeps one session out of both halves, or lets it be in
   both.
4. where the right sidebar goes, and which half's session it describes.
5. the least width. two sessions of 80 columns, the list and two dividers
   are 190.

it also touches what was built for one pane: `%1` is the session's pane for
the server's life and `skid-place` places one rectangle; the compositor's
options name one visit; the long-lived stage ([switch-blank](switch-blank.md))
holds one shown connection.

## resolved when

it has a design he has approved and is built with its proof, or he strikes
it.
