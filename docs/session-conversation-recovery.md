# reopen the last identified conversation

on december 8, skid rebuilt four macbook terminals and reopened zero chats. account for each slot after loss without replaying input. on december 9, the owner chose stock codex and accepted that a unique title can name the wrong chat. [incident](issues/conversation-recovery-acceptance.md)

## behaviour the owner chose

| what was open | after restart |
| --- | --- |
| native codex | on stock codex, reopen the still-valid saved id or a unique rendered-title match in the original account. an uncertain slot asks |
| native claude | reopen the thread identified by the account's foreground process registry |
| detached managed chat | adopt the surviving worker or reopen its exact thread with the original settings |
| shell | restore directory and layout. a witnessed deliberate quit from a native chat back to its shell returns it to this category |

include chats started by hand. detach preserves intent. an accepted close excludes it. an unseen switch before loss can reopen the earlier chat. a stale title can select a different chat after a rename. title inference is authorized only to choose what to reopen, never to establish close, input or writer custody. if a title is missing, unsupported, incomplete or ambiguous, only that session asks. no prompt, command or interrupted turn is replayed. native agents outside codex and claude retain their existing contracts.

for automatic managed antigravity recovery, the owner accepts the same account boundary as native codex and claude. reopen the exact saved chat in the original canonical profile folder and project, even if the login inside that profile folder changed. this applies only after proving the original worker exited. it authorizes no new chat, prompt, approval, funding change or retirement.

## 1. selection designer · identify what is open

**acceptance.** one host observation per physical pane or detached worker. produce an account-scoped direct selection, a title-derived reopen candidate, or a specific unavailable reason.

- share raw-owner resolution with `internal/sessions/naming.go`. verify pane generation, foreground pid/start, provider and enrolled account. hand-started chats need reproducible launch settings and grants. read the original inner title, not the session display label. restrict codex title inference to recognized rendering, including its known shortening. match every saved chat in the enrolled account, not the current directory or first catalog page. never break ties by recency.
- use stock codex from its ordinary provider launcher. match its rendered title against the complete saved catalog in the background. keep the matched id and title provenance as reopen intent, distinct from settings, provider identity proof and control authority. on revalidation require the same candidate to remain uniquely matched. a conflicting title or catalog observation invalidates the earlier candidate. managed chats retain their worker protocol.
- subscribe before the first census. batch after reconnect and on the existing sweep. cover inactive panes and linked windows without any attached client. a title change wakes reconciliation. keep catalog work off input, naming and attach paths.
- fence asynchronous reads by pane/process birth, account and observation revision. record unknown on positive change before slow catalog work, then commit only for the still-current observation. a transient failure with no evidence of change can keep the prior observation. never promote a title match to direct selection evidence.
- use the existing claude pid-bound reader in `agentruntime/conversation.go` and the exact managed worker/account/alias protocol. a witnessed deliberate quit (provider-confirmed quit or successful normal exit returning to the same shell), or an explicit owner choice, records shell intent. a crash, missing pid or disconnected gateway cannot establish deliberate quit. an unclassified exit retains uncertainty.

## 2. lifecycle designer · preserve intent and perform recovery

**acceptance.** one host-owned logical session across runtime replacements. adopt the existing writer or launch one successor after the original is proved gone. verify the surface admitted by the provider contract. old live handles expire.

an attachable pane is ready to recover only after the committed workspace layout includes its exact server, session link and pane. discovering a new placement wakes the existing checkpoint loop. an incomplete or failed capture does not detach a live terminal or discard the saved conversation. the [workspace readiness model](models/WorkspaceReadiness.tla) checks exact placement and uncertain writes separately from conversation identity.

add one strict sqlite `recovery_session` row per logical session. store the stable uuid, unique current-instance reference when present, row and observation revisions, observation time, tagged intent. link the existing birth/settings record or retain verified equivalent manual settings. layout and logical family membership address stable session ids. linked windows share the same id. keep existing operation/admission/close receipts bound to their original instance generations. operations and receipts stay in the existing operation store.

each parent edge and child backlink names a stable session address and the same edge revision. the owners resolve both ends before a close or move and freeze the current runtime targets in that operation. a pending member keeps its place in the family and blocks dependent changes. during conversion both owners must attest to the same original edge. the [family model](models/RecoveryStableGroup.tla) checks replacement while a close is in flight.

| intent | required payload |
| --- | --- |
| closed | close decision and separate exit receipt |
| shell | cwd and placement |
| native / managed | scoped profile, effective settings and placement, plus directly identified selection, codex title-derived reopen candidate, or unknown reason |

use existing `api.SavedAddress`, `LiveTarget`, generations and operation keys. validate the variants at storage and wire edges. a title-derived candidate can feed only the reopen decision. compose lifecycle with store, provider and tmux dependencies once in the gateway. pass slot, expected revision and operation key per execution. one pure decision selects adopt, launch, wait, choose or omit. boot and interactive reopen share the existing launch owner.

1. enumerate open slots even when tmux is empty. deduplicate by physical placement and provider/account/canonical thread. two slots claiming one writer require a proven owner or a choice. reconstruct layout once. extend the existing launch permit with an exact reserved pane destination so the agent enters that placement once. detached workers need none. resolve each stable endpoint to its current verified instance only for operations requiring a live target. pending rows keep their layout and relationships. hold dependent destructive operations until custody settles.
2. rebuild lost panes after positive server/host loss (boot id, server pid/start/epoch). honor a witnessed removal of that exact pane under the surviving server. a missing inventory row alone requires a choice. for a detached worker, use its own exit and provider custody evidence independently of tmux. gateway restart alone adopts or observes. on proven loss, revalidate account, saved native alias, grants, archive state and prior writer exit. reserve revision, successor operation and writer claim in one transaction. enforce the claim and close fence at effect admission. persist close intent before dispatch, including subtree close. proven refusal restores prior intent. unknown delivery observes the original key and keeps custody. recovery cannot widen grants, fork or unarchive.
3. confirm a successor by its new generation, process birth, account and existing admission. native stock codex accepts the explicit resume id but does not attest its actual input route. publish the observed terminal, not a verified chat or a chat-bound control. ordinary terminal controls still bind to the exact live pane. other providers keep their existing positive selection and writer requirements. competing or read-only codex must never be reported as a verified writable chat. keep unattested launches distinct from proven opens and never widen grants.

implementation lives in `internal/lifecycle/{schema,launch,close,close_plan,recovery}.go`, `internal/sessions/{native_launch,managed_process,agent_writer}.go`, `internal/gateway/lifecycle.go`. keep storage rules inside lifecycle and OS/provider calls behind its runtime interface.

## 3. interaction designer · show what happened

**acceptance.** desktop, phone and cli project the same host decision. good copy distinguishes “reopening…”, “choose a conversation” and “opened terminal · conversation unverified”.

hard-cut `GET /v2/current` to rows carrying stable session id, row revision, display facts and tagged state `open(live_target,recovery_readiness) | opening(operation) | choose(reason) | blocked(reason) | unverified(operation,reason)`. a surviving terminal stays attachable even when recovery readiness says “would need a choice”. show choose in place of a missing runtime. only an admitted live target accepts input. closed rows are omitted. publish disposition changes through the existing revision/page/watch contract, including reconnects and zero live targets. derive separate verified chat, shell and outstanding counts from the same revision.

extend `PUT /v2/launches/{op}` with `resolve_recovery(session_id,expected_revision,saved_address)`. the host validates the chosen address against the slot’s original scope and derives launch settings from the slot. reserve the resolution and update slot revision in the same transaction. missing settings/grants or unsettled custody are blocked with the specific remedy. choosing an id cannot authorize them. same key and args returns its receipt. changed args conflict. a stale choice has no effect. `GET` the same key observes it. reuse the existing scoped picker with title, date/preview and exact id. dismiss leaves the row pending. expose the id/revision via `skid list --json`. add `--recover-session ID --if-revision N` to exact saved-conversation start and pending-slot close. use a revision-checked pending-slot variant of `PUT /v2/closes/{op}` for discard only after excluding outstanding effects. wire cli and clients through `api/lifecycle_current.go`, `fleetclient/current.go`, `agentcli/run.go`, `sessionui/browser_saved_open.go`, android `LifecycleCurrent.kt`, `ProductModel.kt` and `DashboardScreen.kt`.

## 4. cutover designer · remove the old path and prove the result

**acceptance.** one authority after activation and one outcome per previously open session. stage a fresh census of live panes and detached workers under installer/lifecycle gates. preserve processes, families, grants and unsettled receipts. import unidentified open intent as a pending slot. archived history alone proves no open intent. verify coverage before atomic generation publication. retain original bytes for offline inspection. advance the lifecycle format and advertised current capability. reject incompatible clients/writers before mutation. remove `workspace.json.agents`, provider startup and skip-count branches in `sessions/{recovery,recovery_store,runtime_restart,retirement}.go`. convert planned restart, uninstall and backup consumers. retain the layout codec and writer fences. no dual write or runtime legacy reader.

**delivery.** one small pr per numbered boundary. subdivide large slices behind the unpublished generation. pin the replaced symbol list and count nonblank handwritten production lines and decision alternatives before implementation, including all moved/new adapter and client logic. target ≤20% of each baseline. the owner accepts a documented miss when the behaviour and latency gates pass. publish both actuals, the cause and remaining duplication. exclude unrelated modules. prefer negative-loc prs.

**red → green → refactor.** capture stock failures first. use public entry points, real providers and isolated transcripts. repeat every journey on the final refactor.

1. use stock codex on macbook and linux. reopen unique titles, including a hand-started inactive pane and a known shortened title. duplicates across directories, unnamed or unknown-format titles, partial catalog reads and new collisions ask for the one slot. a stale painted name can choose the wrong conversation and never admits a chat control. verify exact terminal birth without claiming a writable chat. exercise the competing read-only case. repeat native claude same-title switch and deliberate quit checks unchanged.
2. lose only the gateway. then lose the private terminal runtime and detached workers, twice. one mixed workspace contains native, managed, plain shell, explicitly closed and ambiguous sessions. verify account/id, one writer, cwd/layout, no replay, same stable ids and independent progress. include competing resumes, close racing dispatch, lost reply and interrupted migration. test all enrolled managed adapters.
3. a fresh cli, desktop and phone after tracking resumes show the same unresolved slot. dismiss, re-enter, choose exact id, race a stale choice and verify the receipt. measure gesture to meaningful **presented** feedback ≤400 ms for every changed path, ten consecutive samples per path. warm local open/attach/close include openable receipt, first input-capable frame or confirmed close respectively. report cold verified readiness separately. stall a catalog/peer during the measurement.
4. use dev-server’s `scripts/rehearse-worktree` on macbook for detached rehearsals. never exercise destructive loss on personal sessions. save named evidence outside scratch, reopen and hash it. delete temporary journey tests only after final green. report checks and fixture cleanup separately.

the owner waived the physical linux and macos reboot checks for this milestone. repeat private gateway, terminal and worker loss separately. those checks do not prove behavior across a host reboot.

**formal checks.** [title recovery](models/TitleRecovery.tla) exhausted 676 states with close ordering, exit proof, exclusivity and conditional progress. [session choice](models/SessionChoice.tla) exhausted 380 states and kept healthy siblings independent. [painted title](models/PaintedTitle.tla) checked 309 distinct states for unique, current sampling and independence of control authority. the weak model finds a violation when a hint supplies control. requiring a hint to equal actual focus also fails. these are bounded checks, not provider or wall-clock proofs. [lifecycle models](session-lifecycle.md#formal-obligations)

the [writer-transfer model](models/WriterTransfer.tla) checked six invariants across 252 distinct states. twelve weakened controls failed. an old writer can exit, the loss can be observed, and another instance can take the same thread before a scope-only deletion retires the wrong owner. compare the retiring incarnation and transfer its claim atomically. a provider-wide free check can also race with a fresh external writer in the interval before launch. actual provider admission must cover that effect.

rerun these models with their checked-in tlc configs. use `-deadlock` for `TitleRecovery` and `WriterTransfer`, where an intentionally finished slot may stutter. this leaves the invariants and the title model's conditional progress check enabled.
