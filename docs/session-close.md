# close the selected session

## product contract

browser `x` opens the close actions and `y` submits the selected scope once. inside a native or managed skid visit, `ctrl+]`, `x` opens the same actions. android's native close and unattended `skid close` submit an exact terminal close. `skid close group` and the corresponding explicit client action close only the verified live family and report skipped links. archived and unverified links never extend either action. detach leaves work running.

preserve saved history, persisted drafts, attachments and sealed results. unfinished work may be lost. external jobs may continue. on affected codex builds, warn in the existing confirmation and cli help that closing this session can also stop an unrelated program. the owner accepts that risk for explicit close. no force flag. never stop a shared daemon to close one conversation. native close acts on the selected terminal’s current foreground, which may differ from what was on screen at selection. archive, handoff, update and recovery retain their existing lossless rules.

when a newer desktop browser build is installed on the local machine, show the running and installed versions and offer to relaunch. the user can stay in a compatible browser. relaunch preserves drafts and active work. reconnect to the same session and check any submitted close on its original host, target and operation key. leave an unanswered confirmation unsent.

## implementation contract

reuse `put|get /v2/closes/{op}`, the authenticated caller, `OperationKey` and `LiveTarget`. pin the selected host, instance and native generation or managed account/thread/epoch. the host owns the writer claim and durable receipt. the worker owns admission. the provider or terminal owner executes. construct services with store and runtime; pass key, target and authority per call. keep decisions pure and i/o in adapters.

single close never walks the family. an explicit group request seals the exact verified members and the omissions on the root host under the submitted key. it needs no second confirmation. after acceptance, the root drives the existing participant protocol, even if the client quits. each participating host proves what happened to its own sessions. any authorized client can read the same result. [family close protocol](session-lifecycle.md#operations-and-failure-rules)

| target | how to close it |
|---|---|
| codex | interrupt the selected turn if needed. on a shared app-server, verify the exact thread closed/unloaded; an unsubscribe reply is insufficient. on a dedicated server, use the existing owner to request native shutdown and observe its child exit. |
| claude | close the selected sdk session or native cli. observe its dedicated child exit or exact session release. leave the profile daemon running. |
| antigravity | use stock acp `session/close` where offered. otherwise end its exclusively owned execution. |
| native terminal | reuse tmux’s owned/imported generation guard. attempt to bind the provider for the receipt, but a missing or changed foreground proof does not veto close of the selected terminal. if only the terminal ended, show “terminal closed · conversation exit unconfirmed” and retain the writer claim. |

prefer the working session-scoped operation. when unavailable, end an exclusively owned process. for codex, request shutdown and wait for its exact dedicated process to exit without a timer-driven kill. a bounded request may return pending while the owner continues. keep the writer claim and use the original key until exit is proved. serialize signal and reap or use a kernel-bound handle. prefer a dedicated owner for new launches without shared thread close. keep plain shell handling intact.

```text
requested → refused(no_effect) | pending(key, target)
pending   → closed(proof) | unresolved(key, known_effects) | refused(no_effect)
unresolved → pending(proven_original_acceptance) | closed(proof) | refused(proven_no_effect) | unresolved(updated_facts)
```

use tagged go, kotlin and python variants. `closed` requires correlated thread release or dedicated exit, plus release of this instance’s writer authority. persist intent before contact. identical retries observe the original; changed payload conflicts. the worker journal under the generation lease serializes acceptance and revocation of an unseen key. old packets cannot revive it. recovery never resends an uncertain stop. a no-effect refusal restores both admission fences and requires zero irreversible effects. preserve input ids: cancel provably unsent work, mark uncertain outcomes, never replay them. commit receipt, ended row and claim release together. fence stale inventory/context replies and remove only the exact ended instance. [intent race](issues/managed-close-intent-recovery.md) · [display race](issues/desktop-close-row-order.md)

if a native provider accepted the first message and a close is refused before effect, finish checking the original input id on the same session lifetime. record its acceptance and retain its writer claim. a temporary closing fence must leave that check retryable. if the binding has changed, refuse the check and keep the successor untouched. [first-input race](issues/native-first-input-close-race.md)

## small prs, one activation

| designer / owner | files and acceptance |
|---|---|
| host contract | `internal/{api,gateway}/lifecycle_close.go`, `internal/lifecycle/{close*,family,admission,current,native_first_input}.go`. define valid/invalid wire examples. preserve per-target interrupt, terminal, writer and cleanup evidence. |
| provider execution | `internal/sessions/{lifecycle_close,retirement,managed_process,agent_writer}.go`, `managedworker`, tmux close, python `worker.py`, `_codex_owner.py`, `claude_sdk.py`, `_acp.py` and provider close methods. replace repeated readiness probes with one conditional command. the missing lossless-retirement grant cannot veto explicit close. |
| client interaction | `sessionui`, `terminalclient`, cli/fleetclient close handlers, android `TerminalControl.kt`, `LifecycleActions.kt`, `ActionMenu.kt`, controller and screens. name session, host and consequence before consent. remove the go and android family coordinators, generic close veto and desktop `CloseReport` translation. reserve only the close chord in addition to existing [native controls](native-terminal-controls.md). preserve paste, other keys, cancellation and accessible touch controls. |

## acceptance and cutover

- freeze replaced symbols before editing. count moved code, replacements and new helpers in all languages. target ≤20% of baseline lines and decisions; report whole-pr net and any miss. the measured desktop translation slice at `8af510ab` goes from 255 lines / 106 decisions to a budget of 51 / 21.
- red public/live journey → green → refactor → same green journey → delete temporary tests. retain existing tests, models and results. exercise every configured alias in both modes, linux and macos, both shortcuts, phone and cli. confirm actual exit where the provider proves it. for an opaque native target, confirm exact terminal exit, the unconfirmed conversation notice and retained writer claim. check retained history and reopen where applicable. verify that skid addresses only the selected session and check that a sibling survives the trial. record any collateral loss from codex shutdown under the [upstream defect](issues/managed-codex-session-close.md). include active work, pending approval, native first-input race, key repeat, lost reply and successor replacement.
- ten consecutive warm local trials per supported path. gesture to meaningful feedback ≤400 ms. confirmation to actual close, durable receipt and visible result (cli receipt) ≤1 s except while an owned codex process is still shutting down. record codex completion without imposing a process deadline or reporting success early. for an opaque native target, require proved terminal exit and an explicit unconfirmed conversation result within that second. record each sample and capture error. time remote/cold completion separately. no fleet scan or catalog subprocess on the close path. the [desktop shortcuts](session-shortcuts.md) retain a tighter warm shell gate. confirmation through proved closure and visible removal must take less than 400 ms.
- trace each successful warm close of an already selected leaf that finishes within the foreground wait, from confirmation through row removal or cli receipt. count exactly one close-related host request, the keyed `put` to its owner. its receipt suffices. exclude independent background traffic. separately drop the reply or return pending and verify recovery reads the original key.
- leave the close actions without submitting and verify every member stays live. submit an explicit verified family across two hosts, disconnect the client after durable acceptance, and restart the root during execution. verify child-before-parent receipts, one effect per included member, and no effect on an omitted or stale child.
- keep a desktop browser open across a local install. dismiss the relaunch offer, then relaunch with a draft and a submitted close whose reply was lost. verify the draft, any unrelated running session and the original close receipt survive, with one close effect. repeat at an unanswered confirmation and verify zero submissions.
- pause after the native provider saves its first message and before skid records acceptance. interleave a close that refuses before effect, then resume the check. verify one message, an accepted receipt for its original id and one live writer claim. repeat with a replaced binding and verify the successor receives neither input nor claim.
- refine `SessionClose`, `SessionCustody` and `SessionView` for exact effects, work disposition, exclusive writer, truthful receipt and monotone display. exercise two generations, delayed packets, accept/revoke and crash between effect and proof. the one-key design model checked 130 states; releasing on worker exit, signaling a reused address and revoking on absence each failed. validate native ownership and latency independently on live runtimes.
- hard cut in a fleet maintenance window. freeze mutations, inventory live writers and in-flight operations, settle or explicitly account for them, back up and convert stored facts once. preserve ambiguous history as unknown. an old shared session without a thread-close route requires verified per-session exit before migration to a dedicated owner. gate activation on unresolved custody. fence old packets, reject obsolete clients before effect, update hosts and clients together, and delete predecessor paths.
