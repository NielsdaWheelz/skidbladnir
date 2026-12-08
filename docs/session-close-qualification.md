# selected close qualification

## model oracles

| model | enforcing boundary | negative control |
|---|---|---|
| `SessionClose` | root persists named consent and full preparation before any effect. a new coordinator observes durable participant proof. | one prepared child can wrongly close under an unreviewed tree. |
| `SessionCustody` | host releases only the exact claim with terminal and provider proof. the worker accounts for pending input before stopping. | forgetting pending work allows the terminal or provider to exit while the input is still live. |
| `EndExecution` | worker journal orders accept and revoke for the same key. process owner signals its own unreaped child. | worker exit, reused pid and missing receipt each fail as proof. |
| `SessionView` | applying an exact receipt masks only the ended lifetime, including delayed inventory and context reads. | stale inventory resurrects the row or an old receipt hides the successor. |
| `NativeFirstInput` | the original input acceptance check waits out a temporary close fence and never claims a replacement. | acceptance while fenced or against the replacement violates the dispatch scope. |

run tlc on each module and its cfg. for negative runs, use `SessionCloseWeak.cfg`, set `Weak` to `forgetWork` for custody, `empty`, `exit` or `address` for execution, `CheckEnded` or `CheckReceiptTarget` to false for view, and `Weak` to `binding` or `fence` for first input. the finite models do not prove the operating system's process ownership, provider behavior, durability under a real restart or latency.

exact foreground remains required for ordinary input and for proof of provider exit. the native close waiver applies to stopping work in the exact terminal lifetime. it does not authorize recording provider exit when only terminal exit is known.

## maintenance window

1. use one agreed window. pause writes in the desktop, phone and automation clients. inventory the enrolled hosts, exact writers and in-flight operation keys. read pending receipts from their original hosts. leave external provider daemons running.
2. arrange explicit closure or independently verified per-session exit for each incompatible writer. an already closed terminal, an empty reply, and cached idle do not count. do not use install, archive or handoff to end unfinished work.
3. run the signed installer on each host with intake stopped. it repeats the writer check after stopping the old gateway. the store refuses unsettled old close custody before publication, saves a private database copy and converts old receipts once. it never resends them. keep both the normal recovery backup and the cutover copy until rehearsal and rollback decisions are settled.
4. keep clients paused until all hosts advertise `lifecycle/4` and the relevant workers advertise `managed-session/4`. update the desktop binary, phone and unattended clients. verify an obsolete client cannot mutate. resume after same-host and cross-host fixture closes pass. do not record an unknown historical effect as a success to get through the window.

if a host still has an old shared writer without scoped provider exit, keep the window gated on that host. the exact blocker belongs in its release evidence, not a parallel close path.

## qualification status

held for release. macbook passed the go suite, android build and lint, and the managed unit and socket journeys on the corrected candidate. the follow-up reran the managed suite after removing two redundant durable writes. the scoped cli probe counted one put and an exact-key get only after a dropped reply. the restart and receipt races passed with independent stores and deterministic provider fixtures. these are not a physical android run, installed-build relaunch, or a full cross-host fleet rehearsal.

stock managed codex closed the selected session with a live sibling. the worker took 423–480 ms in the final ten trials, missing the then-400 ms completion gate. the owner accepted a 1 s completion bound while keeping 400 ms for feedback. the end-to-end timing has not been measured. an opaque native foreground now permits terminal close, but still cannot certify conversation exit. other aliases, stock pending approvals, exact reopen, handset controls and maintenance activation still require live evidence. the temporary probes are retained until those gates pass. [latency](issues/session-close-warm-budget.md) · [native ownership](issues/native-session-close-ownership.md)

the replaced desktop translation shrank from 292 to 137 physical lines on the broader equivalent scope. the host slice grew from 2,429 to 2,552 and moved family orchestration off both clients. the selected-close implementation is net negative overall, but misses the fivefold reduction. the go and android client boundaries now validate close receipts and project only proved ended targets. a malformed success reply is checked once at its original key. a fresh cli family observer reads the reviewed plan before classifying its receipts. the wire is unchanged and is not a complete set of sealed variants in every language.
