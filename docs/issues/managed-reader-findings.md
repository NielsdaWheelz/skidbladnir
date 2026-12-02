# managed reader: what was found wrong while fitting tabs to it

found by reading main at `c82a359c` on 2026-12-02 while [tabs](tabs.md) was
fitted to the managed reader, and by the tabs rig at `c438f907` where a line
says run. none of it is tabs' own, and none of it is fixed on the tabs branch.
each item says what proves it gone. one record for eight items is a choice:
they belong to one piece of work and one owner.

1. **a way back survives going back.** going back from reader b to reader a
   restores a and leaves b's way back in place (`sessionui/reader.go`, the
   `passageBack` case: `next.previous` is set, `p.previous` is not cleared).
   opened again from the table, b shows `← a`, and `ctrl-]` there goes to a,
   not to the table. read, not run. impact: `ctrl-]` from a reader opened from
   the table does not reach the table. whether it is meant is a guess: no.
   gone when a reader opened from the table after such a return shows no way
   back.
2. **a notice on the reader's last row never clears by itself.** nothing
   resets `notice` when a reader leaves the screen or returns, and more
   writers now use the line (`rail.go` on a failed attach, `reader.go` on a
   refused link, the tab keys' refusals). while it stands the reader draws
   neither `agent needs an answer · option+i` nor its pending draft's line.
   run at `c438f907`: `tab 7 is empty; nothing was opened.` was still there
   after `ctrl-]` and a reopen. gone when a notice ends with the next key or
   with leaving the reader.
3. **each reader opened leaves a lock file.**
   `passage-viewer/<handle>/<uuid>.json.lock` stays in the state folder after
   quit (`passages_editor.go` locks it; `privatefile.Lock` creates it and
   nothing removes it). run at `c438f907`. impact: the folder grows by one
   file per session ever read. gone when quit leaves none.
4. **a reader never marks its session seen.** only the terminal client
   acknowledges `ready`; no reader code does. impact: a managed session read
   in the browser still shows `ready` on the phone and in the list. read.
   gone when reading a managed session's latest reply clears `ready` as a
   visit's first output does, or the contract says it should not.
5. **the session pane's size rule refuses a managed row.** `attachGuard`
   applies `stageFits` to every row (`keys.go`), and the reader's own links
   use the same check in the browser (`reader.go`); a reader uses no pane and
   draws from 8 rows by 12 columns. main exempts managed rows only in a
   reader run alone. read. gone when a managed row opens wherever its reader
   can draw.
6. **page polls can add up on a quick reopen.** one read is in flight per
   reader and ticks for a reader off screen are dropped, but a reader
   reopened within its second starts a read while the old tick is pending,
   and that tick can keep a second chain alive (`reader.go` `resumeReader`,
   `passages_view.go` the tick). read; the size of the effect is a guess. at
   `c438f907`, before the guard, six reopens in a second took page reads in
   5 s from 4 or 5 to 19 to 24 (run). gone when ten reopens in a second leave
   one read a second.
7. **the local draft's lock has 25 ms to be taken.** `readLocal` gives
   `privatefile.Lock` 25 ms, and making the folder and opening the file come
   out of it. under load the reader then refuses every edit with
   `local draft is unavailable`. run at `c438f907`: 2 of 7 whole runs of the
   tabs rig. gone when a loaded machine never shows that line for a draft
   nobody else holds.
8. **a reader left before its first page arrives never shows it.** `accept`
   (`passages_view.go`, the latest read) keeps the page in `p.latest` but
   draws it only while the reader is on screen, and every later read asks
   `Since` that page's revision and is told `Unchanged`. so the reader shows
   no page when it comes back, from the table or by any key, until the
   conversation changes. run on `c82a359c` and on the tabs branch,
   2026-12-02: `enter` and `ctrl-]` in one write on a reader never opened,
   then `enter` again, showed no page; on the branch two tab keys a tenth of
   a second apart, the reader's machine 150 ms away, did the same. impact: a
   reader looks empty until its agent writes. gone when a reader opened after
   such a leave shows its page.

sentences in the contract that the reader's own work left false or silent
(not rewritten on the tabs branch):

- architecture, the module table's browser row: "one Bubble Tea model holding
  peers … and the live visit" names neither the kept readers nor the reader
  on screen nor the reader run alone.
- architecture, invariant 12: "A visit starts on `enter`, a session name
  click or a creation" omits `enter` on a link in the reader's shelf or its
  session tree.
- architecture, session family: "History owns the saved reading position and
  focus for each return" is silent on item 1.
- architecture: "a click gives keys to a live pane, the right sidebar
  excepted" reads as if no sidebar click moved the keys; the children count
  gives them to the list.
- the codebase map's desktop row names none of `reader.go`,
  `reader_terminal.go`, `passages_family.go`, `family.go`, `uncommitted.go`.
- `docs/issues/session-family-sidebar.md` and `right-sidebar.md` still say
  their work is on a branch; both merged (#486, #478).
