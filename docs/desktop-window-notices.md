# one desktop window status

baseline `a586d754`. applies to skid-owned desktop views, including split shells and standalone checkout. supersedes [desktop status](desktop-status-bar.md) on placement, admission and inspection. retain its consent, close-reconciliation and key-ownership guarantees. excludes gateway, storage, phone, cli, os notifications and lent native tty. no release or deployment in the design step.

## what earns the row

| situation | visible behavior |
|---|---|
| routine refresh or visible success | quiet. opening a panel or removing a confirmed closed session supplies its own feedback. |
| first load | one `loading saved chats…` if an unobserved list would otherwise imply zero. stay quiet when usable results are visible. only complete coverage earns an exact zero. |
| pending command | if neither the effect nor a changed control acknowledges input by 150 ms, show `closing atlas…`. clear on settlement, even one frame later. |
| invisible effect | show `copied` after pasteboard acknowledgement, `copy requested` after terminal clipboard dispatch, `interrupt sent` after a confirmed request. hold for 1.5 s or until another deliberate command. movement, typing and repaint preserve it. |
| failure or uncertainty | state what failed, on which target, and what remains unknown. definite foreground failures last until the next command. ongoing uncertainty lasts until authoritative reconciliation. |
| catalog example | suppress `checking macbook / work2`. combine both personal warnings into `macbook / personal · saved-chat list incomplete`. f2 gives both reasons and offers `show saved chats` for unknown writer status. |

**vertical order** — live work and pending changes → spare space → settled shelf → optional usage → window status → selection caption → keys. reserve status when blank. the shelf's last row stays just above usage, or status when usage is absent. live work scrolls above it. a fold leaves only the heading. chat preview and usage pages hide usage. full history still scrolls from the top. [settled layout](settled-shelf.md)

the caption describes the selection. session state, `settled 3+`, actionable pending changes, transcript gap markers, approval evidence and undo controls stay with their subjects. route skid’s operation feedback through status. remove redundant checking text, generic banners and routine success copy.

**geometry.** zero-based at height h ≥ 2, draw hints at h−1, optional caption at h−2, full-width status at h−2−captionRows. full browser caption requires six rows. split caption text stays in the list columns. the shell ends above status. drop caption, then optional tab, to retain five usable shell rows. below seven physical rows or twenty usable shell columns, restore browser keys. use the same decision for tmux placement, paint and hit-testing. zero rows draw nothing. at one row occupied status wins over hints. incomplete consent allows cancellation only. f2 keeps footer geometry. if the body is too short, show “enlarge to inspect” and allow escape.

## capability contract

one presenter and foreground slot per window. embedded views borrow them. standalone checkout owns its own. bubble tea supplies time, layout and wakes. domain owners supply facts and dispatch through their existing clients. painting and key eligibility use one pure decision.

```text
slot       = idle | pending(id, start, copy, visibly acknowledged) | settled(id, outcome)
outcome    = quiet | receipt(copy, expires) | failure(incident id, copy)
question   = none | ask(question, allowed keys, evidence fit)
issue      = problem(identity, summary, detail) | lateFailure(operation, target, reason)
           | partialCatalog(scope, nonempty reasons)
condition  = issue | firstLoad(visible list)
present(question, slot, visible conditions, inspection selection, now, geometry)
        -> status line, inspector entries, allowed action keys, next wake if any
```

use sealed go variants and existing operation ids, scopes, reason codes and history commands. calculate deadlines once on transition. wake with the operation id and recompute. a question overlays the slot. the first terminal reply matching the pending id settles it, even for silent success. expiry clears the text and preserves settlement. unsolicited, late or duplicate completions cannot replace the current result.

- **priority.** question or resize instruction → overdue unacknowledged wait → foreground failure or receipt → late failure → other scoped issues → first load → quiet. `+n` counts additional issue groups. use existing focus/source order and stable identity to break ties. reserve room for `f2 issues` whenever skid owns input and a failure or issue is inspectable.
- **overlap (owner-approved).** command b takes the foreground while a keeps ownership of its outstanding request. consume the first matching terminal reply once. a superseded explicit effect (close, copy, interrupt, save) is quiet on success. a definite failure becomes a window-scoped `lateFailure`. an unknown outcome goes to its existing reconciliation owner. obsolete searches and background refreshes create no receipts. retain only the outstanding ids needed to match replies and definite failures awaiting dismissal. f2’s `d dismiss` acknowledges one displayed late failure. dismissal performs no host action. duplicate replies cannot revive it. this costs one entry per unacknowledged late failure until dismissal or window exit.
- **catalog.** scope by machine/profile/provider/account and shelf/query/group/closed filter. distinguish unobserved, complete, partial-with-reasons and failed. pagination keeps its existing meaning. publish one group per affected source and one issue per inventory outage. same-scope refresh retains last verified coverage and suspends recovery until new evidence arrives. replace on failure, retire on authorization or scope loss, and reject stale replies. a sibling profile cannot certify writer checks. use verified rows and lower-bound counts. only visible lists contribute conditions, including a folded shelf or visible rail.
- **inspect.** f2 uses its invoking surface and available body width (the rail beside a shell). inspection preserves the result and cancels unanswered questions. show the current foreground failure as a read-only, scrollable header. select the first issue below it, late failures first. combine identical incidents by id. arrows select groups, page keys scroll wrapped details. escape restores the invoking selection and scroll with the existing guarded behavior if a row vanished.
- **act.** revalidate input ownership, invoking scope, selected issue id, reason and action against the last painted frame. disarm on refresh, replacement or disappearance. when eligible again, show `↑↓ select`. an explicit arrow can select the sole entry. reopening f2 selects the first current entry. a held enter cannot re-arm or open a destination chat. only a closed-only writer-unknown group offers `show saved chats`. open scoped settled history or retain the current history shelf, query and group, and turn closed-only off. leave ordinary session enter and shell-owned keys alone.

## delivery by owner

each designer authors copy and accepts the visible frames for their surface. one owner edits each file. other owners request the change through them. land the window contract first, then small dependent prs. ship together.

| owner · files under `internal/` | implementation and content criterion |
|---|---|
| window interaction · `sessionui/{status,status_sources,session,keys}.go` | own rank, lifetime, inspector and bindings. replace scroll-only inspection. receipt expiry reveals the current warning. |
| catalog and list · `sessionui/browser_saved{,_catalog,_actions}.go`, `browser_rows.go`, `navigation.go` | replace waiting/partial pseudo-rows and their input cases with grouped conditions. preserve shelf, filter, continuation and pending-change controls. two reasons on personal earn one group and one possible action. |
| layout · `sessionui/{layout,view,rail,pane_paint,passages_paint,checkout_diff}.go`, `compositor/{client,launch}.go`, `compositor.conf` | compose status once per frame. remove the rail’s direct notice override. share the measured footer across paint, fit, pointer targets and shell placement. |
| operation content · remaining `sessionui` producers | classify every `inform`, `finish`, `SetClipboard`, form/sidebar banner, caption check and reader recovery by the admission table. retire redundant success and checking copy. preserve undo, draft recovery and truthful clipboard receipts. |

at red, freeze the replaced functions and decisions in admission, rendering and catalog rows. count nonblank noncomment production lines and decision arms (if, loop, case). include new helpers and changed callers. target final ≤20% of each replaced count and negative net production lines. publish both ratios and remaining irreducible checks.

## acceptance and cutover

1. **red.** on macbook, use dev-server’s `scripts/rehearse-worktree`, a disposable skid and private tmux. reproduce the three reported lines through the normal browser. capture the real selection, notice positions and footer order. write failing temporary end-to-end assertions before changing production.
2. **green.** exercise full/group/search/history, split, reader, dialogs and standalone/embedded checkout. capture folded and expanded settled at spare, exact and overflowing heights, with usage on/off. verify first load, silent minute refresh, partial zero, two reasons on one profile, two profiles, outage during consent, visible close, uncertain close and invisible copy. inspect a clipped failure. resize from one row. recover a sole entry. clear writer-unknown under held enter. deliver an old timer after a second copy and duplicate/foreign success after failure. delay close a’s refusal behind copy b with a partial catalog present. check that the late failure wins after copy expires, inspect both, dismiss a once, then replay a’s reply and verify it stays dismissed. check effects, text, selection and actual tmux rectangles at 109/110/161/162 columns, 5–9 rows and 19/20 usable shell columns. verify literal shell keys, minimum size, explicit reattach and monochrome.
3. **latency.** ten samples per distinct input path. time from immediately before injection to first matching visible frame, including measurement uncertainty, **under 400 ms** each. use monotonic timing and synchronized terminal captures. time host completion separately. prove silence by capturing through settlement, refresh and expiry and by checking the actual effect.
4. **refactor.** rerun those journeys, existing browser/reader/checkout/close/visit regressions and both models. delete displaced renderers, row keys and timers. update superseded contracts. release the cutover together. reopen and hash named red, green and final evidence outside scratch, then delete the temporary journeys. retain existing tests and models. the inner run tears down fixtures. report evidence and cleanup separately.

## formal checks

[window notice model](models/WindowNotice.tla) · [tlc configuration](models/WindowNotice.cfg) · [existing close and consent model](research/desktop-status-model.md). the new finite model varies the catalog binding, read, focus, painted selection, command, reply and expiry independently. check scoped warnings, refresh coverage, receipt priority, eventual expiry under fair timer delivery, current replies and authorized recovery. disable each config guard separately to reproduce its counterexample. run `java -jar tla2tools.jar -workers 1 WindowNotice.tla` beside its cfg. tlc 2.19 reached 7,576 distinct states (two bindings, three reads, two commands). eleven invariants and seven temporal properties passed. eight weak runs exposed lost invoking scope, stranded sole action, stale enter, stale read, stale expiry, duplicate success after failure, dropped late failure and a catalog warning hiding a failed command. the new model abstracts away foreground waits. the live checks cover wait priority, actual timing, terminal painting, simultaneous reasons, repeated refresh during selection and provider truth.

adversarial review by claude opus 5.5 passed for implementation after the late-failure priority repair.

## implementation record

native macbook rehearsals used private tmux sessions and controlled host replies. both models and their weakened variants were rerun. the review regressions reproduced before the fixes and passed afterward. ten late-failure dismissals took at most 18.94 ms. sixty physical resizes across six transition modes took at most 270.50 ms. the temporary journeys were removed after the evidence was reopened and hashed.

open requirements and evidence limits are recorded in [path reduction](issues/desktop-notice-reduction.md), [terminal probe latency](issues/desktop-notice-terminal-probe-latency.md), and [catalog account binding](issues/saved-catalog-account-echo.md).
