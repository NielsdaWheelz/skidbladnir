# selected close qualification

## model oracles

| model | enforcing boundary | negative control |
|---|---|---|
| `SessionClose` | root persists named consent and full preparation before any effect. terminal-only proof hides the terminal, retains the writer, and cannot advance the family. | missing preparation allows an unreviewed effect. treating terminal-only proof as complete starts the parent while the child's writer is held. |
| `SessionCustody` | host releases only the exact claim with terminal and provider proof. the worker accounts for pending input before stopping. | forgetting pending work allows the terminal or provider to exit while the input is still live. |
| `EndExecution` | worker journal orders accept and revoke for the same key. process owner signals its own unreaped child. | worker exit, reused pid and missing receipt each fail as proof. |
| `SessionView` | applying an exact receipt masks only the ended lifetime, including delayed inventory and context reads. | stale inventory resurrects the row or an old receipt hides the successor. |
| `NativeFirstInput` | the original input acceptance check waits out a temporary close fence and never claims a replacement. | acceptance while fenced or against the replacement violates the dispatch scope. |

run tlc on each module and its cfg. for negative runs, use `SessionCloseWeak.cfg` and `SessionCloseTerminalOnlyWeak.cfg`, set `Weak` to `forgetWork` for custody, `empty`, `exit` or `address` for execution, `CheckEnded` or `CheckReceiptTarget` to false for view, and `Weak` to `binding` or `fence` for first input. the finite models do not prove the operating system's process ownership, provider behavior, durability under a real restart or latency.

exact foreground remains required for ordinary input and for proof of provider exit. the native close waiver applies to stopping work in the exact terminal lifetime. it does not authorize recording provider exit when only terminal exit is known.

## maintenance window

1. use one agreed window. pause writes in the desktop, phone and automation clients. inventory the enrolled hosts, exact writers and in-flight operation keys. read pending receipts from their original hosts. leave external provider daemons running.
2. arrange explicit closure or independently verified per-session exit for each incompatible writer. an already closed terminal, an empty reply, and cached idle do not count. do not use install, archive or handoff to end unfinished work.
3. run the signed installer on each host with intake stopped. it repeats the writer check after stopping the old gateway. the store refuses unsettled old close custody before publication, saves a private database copy and converts old receipts once. it never resends them. keep both the normal recovery backup and the cutover copy until rehearsal and rollback decisions are settled.
4. keep clients paused until all hosts advertise `lifecycle/4` and the relevant workers advertise `managed-session/4`. update the desktop binary, phone and unattended clients. verify an obsolete client cannot mutate. resume after same-host and cross-host fixture closes pass. do not record an unknown historical effect as a success to get through the window.

if a host still has an old shared writer without scoped provider exit, keep the window gated on that host. the exact blocker belongs in its release evidence, not a parallel close path.

## qualification status

held before rollout. no fleet mutations or live installations were performed. the go suite, android build and lint, managed unit and socket journeys, and the cli's original-key lost-reply probe passed earlier. pre-release rehearsals then ran on disposable state.

| check | result | limit |
|---|---|---|
| managed aliases | ten closes per alias with a surviving sibling. linux passed all six for behavior. macos passed all five codex and claude aliases. | socket fixture, not client timing. macos stock antigravity did not reach ready. linux antigravity used disposable workspace trust without copying credentials. |
| active stock codex | linux personal closed while working and, separately, during a native approval. no approval was granted. the exact worker exited and the stock sibling stayed live in both runs. | one trial of each. both took about 2.06 s at the worker. |
| macos native aliases | all five codex and claude terminals closed, disappeared from authoritative current, and left the sibling live. four foreground processes were absent at the immediate check. the fifth was still present. every receipt correctly left conversation exit unconfirmed. | one trial per alias on a private terminal host with normal provider binaries and candidate login hook. antigravity was refused before open. linux native was not qualified. |
| galaxy s22 | native and dedicated stock codex closes, cancel sent nothing, one close put per ordinary close, same-key get after a dropped native reply. native sibling survived. codex's indexed writer was released after exit. | side-by-side apk, private enrollment and gateway, idle codex with disposable profile. production app untouched. |
| desktop relaunch | versioned executables passed dismiss, replacement, draft preservation and original-key recovery after a lost put reply. unanswered confirmation issued no close. sibling survived. | real compositor, pty and draft journal with a fault-injecting host, not the installer or a stock provider. |
| family restart | two authenticated gateways with independent stores and tmux servers. preview was inert. root process kill and restart finished child before parent, once per member, without a client. both siblings stayed live. | both gateways ran on macbook over loopback, with test-only terminal-service owner discovery. the fresh-install checkpoint defect also exists at baseline. [checkpoint issue](issues/fresh-lifecycle-workspace-checkpoint.md) |

on macos idle codex worker exits took 419–492 ms and claude 471–814 ms. on linux claude and antigravity stayed below 860 ms at the worker, but 12 of 30 codex replies exceeded 1 s and the slowest worker took 2.106 s. no waiver for those results or the unmeasured end-to-end timing was inferred. [latency](issues/session-close-warm-budget.md)

the native gateway rehearsal found the exact terminal gone while current still listed it. the host now clears that row only on durable terminal proof, without retiring its writer or advancing a family. the same red and green observation held across all five opaque-terminal cases. domain regressions passed with held claims, pending input, delayed proof and a blocked parent. the refined bounded model checked 4,942 reachable states and rejected early parent dispatch.

go and android now leave the exact embedded visit on terminal proof, keeping the unresolved close available by its original key. a stale pane with the same id cannot retire its successor. the full final go suite including retained close probes passed in `skid-session-close-final-go-v3-20261208/go.txt` sha256 `7b3a9de7a42f0772075e2b864da740e5a15aafad0b45202f90f2daf20cfe88f6`. the final android proof and copy regressions passed in `skid-session-close-android-copy-green-20261208`, manifest sha256 `ca5ad349aeabfedad2273748d6da070ed4bcb6a78caf5db39cc6f0c4b59da9c0`. these retested the final clients without a second handset install.

reopened macbook evidence lives in `~/.local/state/dev-server/evidence`. the native stock run is `skid-session-close-mac-native-stock-20261208/native.txt` sha256 `cbadef8d421bb23b4f21ab0842e63207eeb23038441c8ae3eff0d84ef068cec6`. the phone manifest is `skid-session-close-phone-stock-20261208/SHA256SUMS` sha256 `75e1fb94a8c8de29171501929b3cbd33d97902b659b4044074c7248c04452835`. the relaunch result is `skid-relaunch-disposable-live-20261208-v7/result.json` sha256 `4fb2f4282fd06ccbbb871f2790d1991a4aa52a16eaee5cf835b1da4cd10a2661`. the family run is `skid-session-close-family-live-20261208-c/family.txt` sha256 `892b767f8e2713c63b925ead64a7d9e7ae2df7baa38b02b75a7b0f2239ab5812`. check and fixture cleanup were verified separately. the linux work and approval receipts are `live-matrix/linux-{working,approval}/active.jsonl` under local `skid-session-close-20261208` evidence.

still open are stock pending approvals and exact reopen across profiles, complete native profile coverage on both oses, the physical two-host family run, and end-to-end warm timing. temporary probes remain. the broader desktop translation went from 292 to 137 lines, while the host slice grew from 2,429 to 2,552 and consolidated family authority. the fivefold reduction was missed. checked client receipts validate scope and effects, but the wire is not a sealed union in every language.
