# reliable session status

when someone opens the session list, they should be able to tell which agent is working and which one needs an answer. inspecting the same session should explain where that reading came from. this plan covers native sessions, where skid observes a provider running in a terminal, and managed sessions, where skid runs the worker.

## what failed

| session | observed on skid v0.41.4, december 10 | repair |
|---|---|---|
| native codex | all 16 panes showed unknown. the installed tmux binary was new, but the running servers holding the panes were too old to read codex's signal. | check the running server and finish the tmux upgrade once its panes drain. [incident](issues/native-codex-idle.md) |
| native claude | four of six panes showed unknown. claude itself reported one idle, two busy and one waiting for input. skid timed out waiting for the question already on screen. | ask claude for the state of the live session. [incident](issues/native-claude-status.md) |
| managed sessions | all five sampled desktop workers reported idle on inspection. the list dropped their replies and even labeled a codex session “native agy”. | publish the worker's identity and status together. [incident](issues/managed-list-status.md) |

## what the reading means

the gateway on the machine running the session owns three facts. **activity** says whether the agent is working or idle. **interaction** says whether a person needs to answer or a menu is open. **notice** records a visible error or interruption. each fact can survive a gap in another. a known question must show “needs input” and wake a waiter even when activity is unknown.

each reading belongs to one live target. for a native session, check the pane lifetime and foreground process, including its start identity, before and after the read. for a managed session, check the account, conversation and current writer lifetime. discard a result if its owner changed while the read was in flight. the same name, a reused process id or an adjacent pane cannot supply the answer. sending text or approving a request still requires its own fresh target check.

## implementation order

### 1. verify native codex on the running tmux server

at install, gateway startup and server replacement, check the **public and private servers**. address each running server directly. use the existing guarded pane read for the server that owns the actual codex pane. the tmux binary on disk identifies what will run next. the server identity, version and pane field identify what is running now.

| result on the owning server | show in `skid info --explain` |
|---|---|
| verified predecessor without the status field | “running tmux lacks codex status”, with its server version |
| supported field reads `unknown,none` | “waiting for a codex report” |
| valid report | working, idle, request or error according to the existing codex mapping |
| failed read, changed foreground or invalid report | unknown for the affected fact, with the reason |

a server with no pane can be checked on its first pane. a missing activity report still permits a separately recognized question or notice on the screen. subscribe before the first sample and recheck after reconnect, including when the pane is detached. [pane reader](../internal/tmux/observation.go) · [codex mapping and timing contract](codex-readiness.md)

### 2. read native claude's own session list

run `claude agents --json` using the enrolled profile and executable. one bounded read per active profile serves all its panes. share an in-flight read and keep slow profiles outside the inventory lock. accept one live interactive entry with the foreground pid and an explicit session id matching the independently selected id. recheck the process birth and selection before publishing. a missing id, ambiguous entry or failed command leaves provider activity unknown. an independently visible request can still wake a waiter. [provider's scripting contract](https://code.claude.com/docs/en/agent-view#list-sessions-as-json) · [existing process and session check](../internal/agentruntime/conversation.go)

| claude reports | skid shows |
|---|---|
| `busy` or `idle` | working or idle. a recognized on-screen request, menu or notice still appears beside it. |
| `waiting` with `input needed` | needs input. a matching visible question can give the more specific label. |
| `waiting` with `permission prompt` or `sandbox request` | needs permission. the badge grants no approval. |
| `waiting` with `worker request` | needs input. use a more specific label only if the screen establishes it. |
| `waiting` with `dialog open`, a missing reason or a new reason | the screen decides whether this is a request or a menu. otherwise the interaction stays unknown. |

waiting alone leaves activity unknown. a provider-confirmed request survives a changed footer. if the provider and the screen identify different requests on the same target, show generic “needs input” and explain the disagreement. both prove a person is needed. neither proves which request is current.

remove screen rules used solely to infer activity. keep the rules for dialogs, notices, model selection and the editable prompt. update guarded sends in the same change. take a fresh provider reading and check the actual editor again at delivery. initial input requires idle, an empty ordinary prompt, no interaction and no notice. ordinary sends retain their existing idle-or-working rule and editor guards. [guarded send](../internal/agentcontrol/terminal.go)

refresh on the existing session-file change check and on the regular two-second inventory sweep. the file change is a hint to reread the public command. the sweep also covers missed changes and gateway restarts. [existing change check](../internal/sessions/recovery_selection.go) · [gateway schedule](../internal/gateway/lifecycle_visit.go)

### 3. publish the managed worker's whole reading

use the gateway's existing worker status call. apply the same identity checks and status conversion for the list and direct inspection. publish the verified provider, activity, interaction, attention and any already-proven pending decision. model and effort are optional. their absence clears those labels while preserving a valid status. a timeout yields “worker status unavailable”. a new writer must supply its own reading. [worker read](../internal/agentcontrol/enrich.go) · [worker status conversion](../internal/agentcontrol/managed.go)

### 4. carry that reading through to the user

- **publication.** put identity and status in the same current snapshot, keyed to the exact live target. make it readable before waking subscribers. discard late results from superseded reads. if a refresh fails, keep the session row and clear the unsupported live facts. a newly served page must never make an old observation look fresh. direct inspection may take a newer sample using the same rules. [current snapshots](../internal/sessions/current.go)
- **desktop and phone.** carry the verified managed agent and raw status even when the row has no saved display. include the label and sign produced by the existing gateway presenter in that same snapshot. the phone renders them directly. go clients also need the verified agent identity for notifications. add claude's new evidence source to validation, presentation and the notifier. [go decoder](../internal/fleetclient/current.go) · [android decoder](../android/app/src/main/java/dev/niels/skidbladnir/LifecycleCurrent.kt) · [status contract](../internal/api/status.go)
- **wait.** start watching for changes and immediately inspect the pinned target. a slow or disconnected watch must allow that first read and the existing five-second retry. on a change, inspect again. match using the full reading. only then convert the result for the caller. plain json and screen/2 carry the same status facts. [terminal wait](../internal/fleetclient/wait.go)
- **ready alerts.** for an eligible session, observed work or a human request followed by clean idle in the same foreground earns one ready alert. clean idle requires activity `idle`, interaction explicitly `none`, and no notice. first seeing idle stays quiet. repeated idle keeps the same alert. a missing sample cannot finish a turn. a whole turn between two samples carries no alert guarantee. [notification rule](../internal/notifier/transitions.go)

## how to prove the repair

first reproduce the three failures. save red and green evidence for each, then remove the temporary journey tests after the refactor passes. use a small table for claude's waiting reasons, conflicting requests, a failed lookup with a visible question, and a missing session id. run the following journeys on macbook using dev-server's `scripts/rehearse-worktree`. repeat the applicable checks on disposable sessions on the installed fleet.

1. **codex.** preserve an occupied old server and verify the specific degraded explanation. on a supported server, reopen a completed conversation quietly, observe work, detach and let the turn finish with its completion line offscreen. require idle, one ready alert, and no duplicate on reread. measure the existing ten-run, 400 ms connected badge and ready limits from the codex report. record background delivery separately.
2. **claude.** check the idle named footer, busy shell panel, unfamiliar question footer, permission dialog and ordinary menu. compare the provider entry with list, inspect, desktop and phone. a held question must wake a `needs-input` wait in text, plain json and screen/2. an ordinary menu must time out. answer the question and verify it clears. send a disposable first prompt successfully. confirm an existing draft, dialog or changed editor blocks the guarded send. record provider-change-to-display time and calls per profile.
3. **managed codex and claude.** hold each worker at idle, working and a pending request. compare direct inspection, list and both clients. check an absent selection, a timed-out read and a writer replaced during a read. the replacement never inherits the prior writer's badge or decision.
4. **recovery.** disconnect and reconnect a viewer, restart the rehearsal gateway, and change the foreground while a read is outstanding. require a fresh reading for the new owner, no false ready alert, and no input sent by any status check. idle with unknown interaction must stay quiet. a question already visible must match even with the watch disconnected.

## state transitions and invariants

[a bounded tla+ model](models/SessionStatus.tla) starts a read for a specific owner, replaces the owner, accepts or discards a reply, publishes and wakes, and checks a wait. replacement clears the observation and notification phase. a reply for the current owner can publish and wake in one step. ready moves from quiet to armed on observed work or a request and from armed to ready on clean idle. a gap cannot do either. a menu cannot match a request wait.

the owner check and monotonically ordered publication preserve exact identity by induction. the only transition that can set ready requires both an armed phase (reached from observed work under that owner) and clean idle. unchanged idle keeps the episode. the concrete native and managed publishers each complete one pass before starting the next. direct inspections do not replace background readings. the model also allows overlapping replies to challenge the ordering contract. generation binding, real provider evidence and wall-clock timing require the journeys.

## rollout

introduce the claude source in `screen/2` and the updated list in `current/4`. plain `--json` and `--json=screen/2` use the same shape. remove older runtime paths and wire projections at cutover. stage the gateway, hub notifier, cli, running desktop clients and phone together. check that incompatible current-page readers get “update required” before decoding any row.

list the running tmux server identities, versions and occupied panes on each host. report a retained old server as degraded. schedule the existing quiet window to pause new starts and let work drain. retire only an empty server whose identity still matches. if a new pane appears, preserve it and defer retirement. verify the successor server on each socket with an actual codex report. [guarded tmux upgrade](native-terminal-controls.md#release-gates)

record results per host. an offline host or a retained old server stays outstanding. close each incident after its installed journey passes. keep named rehearsal evidence outside scratch, reopen and hash it, and report fixture teardown and checkout cleanup separately.
