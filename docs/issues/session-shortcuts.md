# detach and close use different prefixes

at `8af510ab`, open a native shell with `skid enter`. `ctrl+]` then `d` detaches. open a managed chat the same way and its detach chord is `ctrl+b` then `d`. in the native visit the guest receives `ctrl+b x`. in managed chat the same chord requests close, although an unqualified writer can refuse before the question appears. [native decoder](../../internal/terminalclient/detach.go) · [managed reader](../../internal/sessionui/passages_view.go) · [managed close refusal](managed-codex-session-close.md)

the separate `session-close` candidate handles native `ctrl+b x` by holding a guest `ctrl+b` for up to 300 ms. its detach gestures still differ. when skid runs inside ordinary tmux, the outer client gets its configured prefix first. with default bindings its `x` addresses the outer pane.

the agreed desktop design uses `ctrl+] d` to leave, `ctrl+] x` to review one named tree and `ctrl+] b` for reader history. cut the managed aliases and native timer together. direct tmux attachments and android keyboard changes are outside this cut. [implementation plan](../session-shortcuts.md)

resolved when the same two chords work in native and managed visits, including a shell drawer and skid under default outer tmux. detach preserves the work. the close question identifies the viewed session, even if the browser highlights another row. cancellation restores the visit. a confirmed family close ends the named skid descendants, children first, and leaves a sibling running. a changed family requires fresh consent. marked paste and input buffered before the question cannot confirm it.

on 2026-12-08, opus 5.5 passed spec `4529824ada27352f5b048872fa965718b4fba1bd4bc61cd8c5d19b9eb2f6fac6` for implementation. the owner accepted the local tty boundary for one-key consent, including the possibility of delayed input from outer tmux or ssh. tlc checked 921 distinct states, seven negative controls and one recovery witness on desktop. review and model receipts are in `~/.local/state/dev-server/evidence/session-shortcuts-design-20261208/`. product implementation and live verification remain open.

## implementation qualification

the joined product pin is `a160a740` on selected-close `582084cb`. the shortcut diff contains no android changes. macbook green used the same product tree plus temporary fixtures, which have been removed from both worktrees.

| check | result |
|---|---|
| signed desktop seats | 40 warm shell samples across four routes. maximum including proved closure and visible return was 119.36 ms. 40 signed idle managed samples across the same four routes. maximum feedback was 49.674 ms and maximum proved writer release plus visible return was 133.892 ms. the independent writer kept its draft after every sample. |
| managed and signed native | duplicate family names were disambiguated by exact instance, cancel restored the reader, drawer and loan, back preserved the draft, and linked detach left the visit. signed native detach preserved its unsent draft directly and under default tmux. native confirmation proved exact terminal exit and reported conversation exit unconfirmed. |
| enrolled family | two authenticated gateway enrollments with distinct private stores and tmux servers on one mac. grandchild closed first; coordinator reopened across a forced partition; the original key returned exact member receipts and the unrelated sibling survived. this is not off-machine latency evidence. |
| consent and receipts | mac red/green covered early legacy y, stale and fragmented grants, view revocation, split paste, incomplete geometry, drawer identity, v2 writer epoch, a failed follow-up, and a late draft write competing with immediate and delayed close proof. the original effect continued after departure. |
| formal checks | VisitShortcut passed 1,776 states, with nine expected negative failures and a lost-reply witness. EndExecution passed 124 states, with both expected counterexamples and eventual evidence handling. these are bounded models, not timing proofs. |

the owner accepted the measured size exception only once provider and safety gates passed. the baseline has 383 nonblank go lines and 156 decisions. two replacement dispatch functions alone have 118 lines and 40 decisions against ceilings of 76 and 31. the final changed go-file census against `582084cb` is net +982 lines and +300 decisions, including new behavior. full shell close and visible feedback still have a 400 ms bound. owned codex can drain naturally on the original operation key without a forced deadline. three earlier isolated worker-only idle trials took 15–25 ms to reply. the separate stock tool-teardown tail took more than two seconds, so the idle numbers are not an upper bound.

opus 5.5 passed the typed binding and pending delta at `785d53d6`; the final draft/status change received a separate adversarial source review. the mac final matrix and family checks exited zero. fixture teardown and checkout removal passed separately.

evidence is under `~/.local/state/dev-server/evidence/skid-session-shortcuts-implementation-20261208/`. reopened sha256 is `55cfae6c849e95ede27cc12b4256ad934e973fd17552abbb3ec0a71d0e4487a7` for `local-final-matrix-shortcut-real-seat.json` and `d94d4875dc2583a6ba8aea893e9e97b1693de8e06cc30648af477005d72e0183` for the matching family log. after removal of the temporary fixtures, all ordinary go packages and eight python tests passed on the macbook. reopened ordinary receipt sha256 is `aebaaa4b3979e8040d8ddff0b29a8a334cc9c92b5b6274f36454fe9ff2c1ba06`. checkout removal passed separately. the installed fleet has not changed. activate only as a joined host and desktop cut. physical off-machine timing remains separate.
