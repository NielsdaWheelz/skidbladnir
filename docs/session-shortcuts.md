# desktop session shortcuts

## behavior

one prefix in every desktop skid visit, including skid running inside ordinary tmux. this supersedes the selected-close bindings and two-question review at `07f72bb1`. the [shared desktop frame](desktop-frame.md) owns the view. standalone chats have no family shelf or borrowed terminal.

| keys | result |
|---|---|
| `ctrl+] n` | open the usual new-session draft without leaving work. |
| `ctrl+] c` | open another session with the focused work's verified setup. the old session and its draft stay intact. |
| `ctrl+] d` | detach. the browser returns to its list, standalone entry to its caller, and a shell drawer to its reader. from a linked chat, leave the whole visit. work and drafts survive. |
| `ctrl+] x` | review the viewed session and every registered skid descendant. a drawer targets its shell. a saved reader without a verified live writer says “no live session to close”. |
| `ctrl+] b` | go back one managed reader link. at the root say “no previous reader” and stay. |
| `ctrl+] ctrl+]` | send one literal prefix to terminal work. in chat, cancel the prefix. |
| bare `x` | type in an editor. on a selected session-list row, review that row. existing local controls retain their meanings. |

see [launch shortcuts](session-launch-shortcuts.md) for setup, confirmation and receipt recovery.

delete skid’s `ctrl+b d/x` handlers and 300 ms timer. guest `ctrl+b` is immediate. default outer tmux retains its own prefix. scope excludes bare `tmux attach`, android keyboard/touch changes, remapping provider commands, arbitrary process trees and configurable bindings. [current issue](issues/session-shortcuts.md) · [pane navigation](desktop-pane-navigation.md)

## keyboard and review

extend the existing pane reducer. its pure transition returns a typed effect. bind tty, renderer and lifecycle client at construction. pass the origin, stroke, painted frame and operation key per call. wire entry points through the visit operation to terminal and host adapters.

```text
origin = native(visit, bound pane) | chat(reader, live writer or saved ref)
       | drawer(reader, bound shell)
visit = working(origin) | prefixed(origin) | navigating(origin, selection) | leaving
review = loading(origin, proposal key) | asking(origin, plan, question id)
       | submitted(root, effect key) | settled(receipt)
```

- capture the origin on the first prefix. highlight work immediately when navigation is available. accept the next unmodified suffix at any speed. tab/arrows disarm suffixes and use ordinary pane navigation. forms preserve drafts and local escape actions. a foreground close review owns its input.
- the prefix gives skid one command. consume an unknown suffix everywhere. a terminal consumes unsupported `b`. after a miss, stay in navigation if visible, otherwise return to work. doubled prefix is the literal escape. marked paste disarms the prefix and reaches its original work recipient intact when work owns input. pointer activity, blur, paste and origin change disarm the chord. pass terminal reports and paired releases to their owner. preserve extended-key framing. decode drawer input once.
- flush preceding guest data on `x`, park the visit and discard the rest of that read. the stage returns a typed close intent carrying the visit binding. retain the shell target across tty handoff. cancel or preview failure restores the exact working view if it survives, otherwise return to the list or caller with “session changed”. a replacement receives zero old input.
- paint “checking sessions under atlas…” immediately. then show “close atlas on macbook?” or “close atlas and its 3 descendants?” with scrollable names and hosts. disambiguate identical labels with instance ids. derive copy from the pinned member names, hosts and modes. always show “unfinished work may be lost” and the conditional “on affected codex builds another program may stop”. the conditional warning therefore also appears for plain shells. give narrow layouts the full stage. if the warning and controls cannot fit, ask for a resize without enabling consent. `y` confirms once, `n` or `esc` cancels. show partial receipts by member.
- consent is local. park and join the departing tty reader, discard its queued key events and carry incomplete framing, paste and held-key state into the handoff. never reclassify a paste tail as a key. while loading, the exclusive review input owner keeps framing early reads with grant zero. after writing the whole question successfully, drain local typeahead through the decoder, including nonblocking tty reads until `EAGAIN`, then arm the question id in input order. a fragmented event inherits the grant of its first byte. a paste stays paste through its end marker. only a fresh unmodified press acquired under that same focused question can confirm. revoke before blur or repaint and use a fresh grant even for the same plan. `n` and `esc` can cancel during loading. never accept an untagged bubble tea key at dispatch. this protects skid’s buffered input. the owner accepts that outer tmux or ssh can deliver an earlier `y` after the local grant. a legacy tty also cannot identify unmarked paste. if skid observes a plain `y` in discarded input, before the grant or queued under a superseded grant for this review, cancel with “early y received · release y and reopen close review”. a held legacy key has no observable release. do not use a quiet interval as proof.

## host contract

reuse the authenticated `put|get /v2/closes/{op}`, `LiveTarget`, `OperationKey` and `ClosePlan`. add `{"kind":"preview","target":LiveTarget,"mode":CloseMode,"runAs":CloseAuthority}` to the strict command union. reuse the existing wire encoding. reject mixed-arm fields. validate mode (`terminal | interrupt | managed`) against the binding. preview returns `needs_confirmation(plan)` for one or more members. each member supplies target, host incarnation, family revision, name, mode and ordered children. the root uses existing family traversal, indexed admissions and authenticated participant reads. persist the proposal and request fingerprint under the caller and store incarnation. cancellation retains one inert record for idempotency. no preview can fence, interrupt or stop anything. refuse unverified branches and pending births.

one affirmative press submits `confirm(plan_id, digest, runAs)` with a distinct effect key. the visit owner must still hold the same question at submission. once it accepts the operation, leaving the view does not cancel recovery. join the plan to its recorded proposal operation and verify its authenticated owner. also verify store incarnation, authority and digest. the digest covers the canonical stored plan. validate the selected root before painting. a stale reply for an abandoned question cannot reopen it. for a preview-created plan, insert its first `close_attempt` with a single conditional insert requiring zero previous attempts. zero inserted means conflict, including after abort. the existing unique index excludes aborted rows and cannot enforce this alone. perform operation-key replay lookup first and commit the attempt and operation together. identical retries observe the original receipt. use the existing root prepare/commit path for one member or many. each prepare rechecks the exact binding, revision and admissions while taking its fence. dispatch children first. the gateway drives the accepted key immediately and returns its settled receipt if ready, else a pending receipt. the host continues on disconnect and resumes after restart. a healthy warm shell leaf must return its closure receipt on this put. while an owned codex process is draining, show closing and observe the same effect key until the owner proves exit. a changed scope before commit requires a fresh preview and consent. observe a lost reply at the original host and key.

budget one preview before consent and one healthy leaf request after it. the extra round trip buys a single informed choice. desktop never probes scope with the mutating leaf command. unattended cli and phone touch keep their own entry contracts. use the new strict preview variant as the capability probe. an unsupported host rejects it before effect. show “close preview unavailable” and the returned reason.

## delivery

land small dependent prs. paths below are under `internal/` unless otherwise marked. each designer owns their files and acceptance artifact.

| owner and designer | production boundary | acceptance artifact |
|---|---|---|
| host protocol | `{api,gateway}/lifecycle_close.go`, `fleetclient/lifecycle.go`, `lifecycle/{family,close,close_plan}.go` | valid/invalid tagged commands, wrong-caller refusal, digest conflict, lost-reply receipt |
| terminal interaction | `terminalclient/{detach,navigation,terminal}.go`, `compositor/navigation.go`, `agentcli/pane.go` | exact bytes, releases, stage verdict and discarded suffixes |
| visit navigation | `sessionui/{pane_input,pane_navigation,reader,reader_terminal,passages_view,passages_terminal}.go` | focused origin and back/return frames. remove `passageDetach`, `detachFrom` and duplicate drawer decoding |
| close interaction and copy | `sessionui/{branch,lifecycle_close,close_status,status_sources,pane_opening,session,keys,view}.go`, `agentcli/{lifecycle,run}.go`, shortcut/help docs | one review presenter and input grant for browser, list and standalone. legible narrow layout, explicit scope, keyboard hints and recovery |
| qualification | `docs/models`, temporary live journeys and retained evidence | real input, visible frame, recipient bytes, exact host receipts and fixture teardown |

1. **red.** on macbook use dev-server’s `scripts/rehearse-worktree`. freeze production symbols and branch/line counts. reproduce through the browser and standalone, directly and inside default tmux. cover native agents, owned/imported shells, managed live/saved/linked readers, and the drawer.
2. **green.** drive literal, slow, pasted, split and repeated chords. preserve guest bytes and running drafts. switch selection or writer between strokes. put `prefix x y enter` in one read and queue a separate `y` during delayed paint. test cancel, blur and narrow resize. assert no stray input or stop. review a tree across two hosts, including same-name children and a grandchild. add or replace a child before confirm. lose the reply, restart the coordinator and check the original receipts. prove child-before-parent and survival of an unrelated sibling.
3. **latency.** ten consecutive warm seat-to-frame samples per route. maximum including uncertainty <400 ms for each meaningful response, and for warm leaf confirmation through proven closure and visible removal. an owned codex process can take longer to finish. paint closing within the feedback bound and record completion once its owner proves exit. give the process no forced deadline. the full warm shell bound still applies. record cold/remote completion separately.
4. **refactor and hard cut.** rerun identical journeys against the frozen symbols. target ≤20% of the baseline for both nonblank production lines and decision points in replaced paths, including extracted helpers. roughly 114 nonblank lines lie in the two old prefix paths alone. report whole-pr net and new preview/input costs. a miss needs actual counts and an explicit owner decision before activation. remove displaced bindings, stale help and temporary tests only after final green. retain existing tests, models and named evidence outside scratch. reopen and hash evidence, then report teardown separately. deploy the joined hosts and desktop in one cut.

## formal check

the [bounded model](models/VisitShortcut.tla) has two visit lifetimes, two question grants, three family revisions and two effect keys. it checks prefix origin, local input freshness, submission custody, scope, at-most-one effect, key binding and exact receipt. weaken each guard to see stale origin, prepaint input, paste or held keys as consent, submission after view loss, equal-count child replacement, double execution or a wrong key. the recovery witness reaches a close, drops its reply, rejects a second key and observes the first receipt. run `java -jar tla2tools.jar -config VisitShortcut.cfg VisitShortcut.tla` in `docs/models`. the strong config must pass. run `VisitShortcut{Origin,Read,Kind,Held,Admission,Scope,Once,Key,Observe}Weak.cfg` individually and `VisitShortcutRecoveryWitness.cfg`. each must fail its named invariant. the model abstracts participant prepare/commit into one host decision. the selected-close model handles child ordering and restart. real bytes, display, durable storage and timing need the live journeys.
