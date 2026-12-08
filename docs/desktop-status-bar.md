# desktop status bar

the [window notices contract](desktop-window-notices.md) governs the current desktop. it preserves the close-reconciliation, consent and input ownership guarantees described here.

## historical design record

previous implementation spec · desktop tui

## what the user sees

reserve the penultimate row of every skid-owned window for status. reserve the last row for key hints. quiet means blank. browser, split rail, reader, dialogs and standalone checkout use the same two physical rows. the transcript, cursor and mouse targets stay put when a message arrives.

| priority | what earns the row | example |
|---|---|---|
| 1 | a question the focused operation can answer | `close atlas on macbook? [y/n]` |
| 2 | that operation is waiting for an answer from the host | `closing atlas…` |
| 3 | the most recent foreground result in this window | `atlas closed` or `error · close unconfirmed for atlas` |
| 4 | a current condition from an existing source | `error · macbook unavailable  +2` |

a result survives repaint, reader teardown, movement, scrolling and typing. clear it at the next deliberate command, such as opening a tool or submitting an edit. domain deadlines such as undo still belong to the operation.

when issues exceed the row, show the first plus the remaining count. advertise `f2 issues` only while skid owns input. f2 opens the current issues in the body. escape restores the same view, selection and scroll. issues precede informational conditions such as `checking inventory…`. deduplicate by issue kind, source and stable subject id. sort the focused subject first, then machine, source and subject. recovery removes its issue on the next observation. store no message history. scope excludes phone, cli, os notifications and wire protocols.

## module contract

one pure selector/formatter in `internal/sessionui/status.go`. use private go variants with a package-private marker. the interface below is in-process.

```text
foreground = quiet | question(text, answer keys) | working(text)
result     = success(text) | failure(text)
condition  = issue(kind, source, subject id, text) | info(source, text)
present(foreground, optional result, ordered conditions, width) → row, question fits, additional issue count
```

- **operation** owns its exact target, allowed keys, dispatch and receipt. the same phase supplies the question and its bindings. input consults the same fit decision as rendering.
- **window** owns one foreground result slot. embedded views share it. standalone checkout constructs its own. correlate by existing request or operation instance across navigation and same-target retries. stale completions settle their original operation. only the current one may publish a result.
- **close operation** lives at window scope. for every partial or unknown receipt, retain the unresolved target references keyed by attempt, machine, session and writer. publish those as current issues even if the originating view closed, the result was cleared, or a newer attempt owns the result slot. remove each only on authoritative reconciliation of that exact target after the receipt. an incomplete inventory or a duplicate receipt cannot clear or reopen it. known failures with no outstanding uncertainty follow ordinary result dismissal.
- **inventory and active view** supply other conditions from observations they already own. **presenter** ranks and draws. reuse existing `line`, `role`, sanitization, display-cell widths and key descriptions. keep polling, storage and dispatch outside it.

### close and input

`idle → ask one → checking → sending → result`. `x` captures session, host and writer identity locally. `n` or escape cancels. `y` checks the target and submits a leaf once. if checking finds descendants, list them in the body and ask `close all 3 sessions? [enter/n]`. only enter submits the exact displayed plan. revalidate at dispatch. a disconnect alone cannot earn a success. distinguish `atlas closed`, `error · 2 of 3 sessions closed` and `error · close unconfirmed for atlas`.

selection change, leaving the view or losing focus cancels an unanswered question. a submitted leaf can finish. discard a newly expanded question if its original view has gone. resizing suspends affirmation when target, question or keys cannot be identified. show a resize instruction and retain cancellation. a branch needs room for its count and at least one named target. its full list scrolls. ignore bracketed paste. ordinary terminals cannot distinguish unmarked pasted text from typing. the distinct branch key protects against a held `y` without delaying every keystroke.

all skid-owned binary questions use the bar, including interrupt, deletion, worktree removal and quota grants. provider approvals and editable forms keep their controls, evidence and submission semantics in the body. their operation results use the bar. say `interrupt sent` when that is all the receipt establishes.

ordinary tmux occupies the rectangle above both reserved rows. preserve its minimum 20 columns and five usable rows. omit the optional tab first. below seven physical rows or 20 usable pane columns restore browser shortcuts immediately, show `enlarge to attach`, and leave the session running. deliver each key once to whoever owns input at dispatch. subsequent shell typing can operate the browser. the owner explicitly accepts this in exchange for skipping an escape. growing the window requires explicit reattach. when skid lends the entire tty to a native client, that client owns both file descriptors and every ordinary key. its close chord restores skid before the question. no overlay on lent output.

## work packages

land the window contract first, then cut over actions, reader/checkout and compositor as small dependent changes. one file owner integrates each change. release the set together. cross-owner changes go through the owning row. each designer authors and signs off the examples for their surface.

| code owner | designer | files under `internal/` | acceptance |
|---|---|---|---|
| window | status copy | `sessionui/{status,session,view,layout,keys}.go` | shared presenter, issue list, command clearing and interrupt key adapter. literal, monochrome-readable copy. |
| actions | confirmation copy | `sessionui/{branch,fold,create_worktrees,usage_details,reader,rail}.go` | target and keys visible. reuse `fleetclient.ClosePlan`, `CloseReport` and existing identity checks. |
| reader/checkout | reading and editing | `sessionui/passages_paint.go`, reader panels, `checkout_diff*.go`, `side*.go` | shared placement in reader, quote editor and base picker. preserve transcript and focus. |
| compositor | terminal layout | `compositor/{client.go,compositor.conf}`, `sessionui/reader_terminal.go` | predicted and actual pane rectangles agree. shell owns its ordinary keys. |

delete the browser notice stack, reader priority switch and full-screen close renderer, checkout formatter, sidebar receipt routing and obsolete timers. hard cut, no flag. the existing `noticeLines` and `paintFeedback` selectors total 146 nonblank, noncomment lines. target fivefold less duplicated selection logic. report old/new branches and net lines including helpers and producers.

## verification and delivery

1. **red.** on macbook, run a disposable real skid session and private tmux browser via dev-server’s `scripts/rehearse-worktree`. capture the failing frame, original actor and host effect count against the pre-cutover revision. reuse `TestBrowserErrorsAboveFooter`, `TestReaderErrorAboveFooter`, `TestCheckoutErrorStaysAboveFooter` and `TestVisitChords`.
2. **green.** exercise `x n`, `x y`, an outage between them, scope expansion with a held key, uncertain and partial receipts, stale completion after a new action, unresolved issues across result dismissal and exact-target reconciliation, persistent results after reader teardown, simultaneous issues and recovery. check rows and key ownership in browser, reader, checkout, attached shell and native handoff. cross 109/110 and 161/162 columns and 5/6/7/8 rows, and the 19/20 usable-column boundary. query the actual tmux pane rectangle. type literal `y` into the focused shell. shrink mid-input, use a browser shortcut immediately, then expand and verify there is no automatic reattach. verify the selected session survives cancellation and exactly one confirmed close removes it.
3. **latency.** start a monotonic clock immediately before injection. sample the outer tmux grid at ≤10 ms intervals. match the full question for `x`, quiet or the restored condition for `n`, and progress for `y` with a held reply. a fast genuine receipt may satisfy `y` immediately. hold only a disposable peer’s reply beyond 400 ms. take ten samples per transition per distinct input path, publish every maximum and time host completion separately. both grid and visible-frame checks must pass. use a synchronized mac terminal recording. bound elapsed time from just before injection to the end of the first matching capture or video frame, including clock uncertainty, at ≤400 ms. the capture interval is already in that bound.
4. **formal check.** the [runnable tla+ model](research/desktop-status-model.md) checks two attempts against the same subject, resize, focus handoff, navigation, branch consent and delayed receipts. 2,544 states passed seven invariants and three transition properties. weakening prompt priority or receipt identity produces a counterexample. terminal bytes, compositor scheduling, live inventory fidelity and wall time remain live-test obligations.
5. **refactor.** rerun the same assertions after removing old paths. keep the named traces, timings, hashes and teardown receipt outside scratch. reopen and hash them. delete the new temporary end-to-end harness only after the final green run. retain existing regression tests, updated to the new contract. remove fixtures and rehearsal worktree, record cleanup separately.
