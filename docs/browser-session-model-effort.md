# model and effort in the desktop session browser

**target.** restore the 20-cell model/effort column removed in `v0.38.0`. cover each host’s admitted live claude and agy rows and managed codex rows. native codex keeps an empty cell. show what the native interface currently displays or the connected managed provider confirms as selected. a sample describes the session at observation time. brief changes between inventories can go unseen. baseline `v0.40.1`. implementation base `4c840a5e` uses the lifecycle current feed. [regression](issues/browser-session-model-effort.md)

**owner decisions.** desktop only. show verified parts independently. omit the lane on narrow screens, including the selected caption. exclude nested ssh/mosh wrappers. native codex stays blank. the signed stock renderer admits indistinguishable frames, and the owner kept stock configuration. native agy may add a visible settings segment to its enrolled footer. launch controls, chat footer, saved rows, terminal admission, android layout and deployment are outside scope.

## content

| one accepted observation | cell |
|---|---|
| both | `gpt-6.2-sol · high` |
| model only | `Opus 4.8` |
| effort only | `effort high` |
| neither, shell, non-session child, stale/checking host, or connection wrapper | empty |

the desktop designer owns these examples. preserve actual spelling, including an explicit `auto` or qualifiers in the model name. exclude separate speed, quota and context fields. keep effort whole while shortening model by display cells; if no model grapheme plus separator fits, use the effort-only form, then ellipsize if necessary. in `sessionui/layout.go::fitColumns` admit the lane after profile, before place: 20 cells plus the existing two-cell gutter must leave the existing name minimum. honor tab/spine deductions. keep one-line rows, order, focus and pointer targets; the extra column can displace place at intermediate widths. suppress model/effort in the desktop caption’s typed status composition, including agy’s existing “last reported” detail; preserve other detail consumers. never parse a formatted caption.

## capability and api

**value.** `Selection = Optional<ModelLabel> × Optional<EffortLabel>`. the product has exactly four states. its json discriminator is member presence: `{}`, `{"model":"Opus 4.8"}`, `{"effort":"high"}`, `{"model":"Opus 4.8","effort":"max"}`. opaque nonblank utf-8 labels, 256/32 bytes respectively. reject terminal controls, bidi controls and line separators before publication. a missing or invalid part clears only itself. new samples replace both parts atomically. exact, case-sensitive keys from typed same-release producers; use the existing transport decoder. no shared enum of provider choices.

**path.** native frame or managed status → `agentcontrol` → ephemeral `sessions.Session` → gateway current reconciliation → `api.Agent.selection` in the current snapshot → `fleetclient` → desktop row. native attaches to the observed active pane in `display.agent`. managed attaches to the exact current binding in `CurrentRow.agent`, outside the persistent display. a published agent carries the object including `{}`. shells have no agent. require the envelope in same-release qualification. the existing `/v2/current/watch` revision and page cursor fence carry changes. android ignores the added fields. it can receive an extra current wakeup on a settings-only revision. retain historical agy detail for consumers of the existing structured status.

**publication.** the existing lifecycle sweep replaces the runtime sample by exact binding. managed probes and the extra agy screen capture run after native reconciliation under a separate shared 200 ms budget. the current service advances one outward revision for durable view advances and runtime sample changes. the originating page freezes both. an outstanding read behind an announced durable revision retries. existing cursors retain their original view. host settings samples are memory-only. the browser reads from the existing feed and its own row, with no per-row settings request. this keeps bound responses and avoids adding load to browser input. source changes can wait for the next bounded sweep.

## six source contracts

the native and managed designers own these sources and the examples that distinguish valid from misleading content.

| interface | source, owner and admission |
|---|---|
| native codex | keep the selection empty in stock sessions. the signed `0.174.0` built-in truecolor theme paints byte-identical ordinary composer frames for `model-with-reasoning` at high and `model-name` at medium when the configured model name contains the effort suffix. both use the same model accent. the owner declined experimental typed enrolment. preserve its existing activity parser. |
| native claude | dev-server `assets/claude/statusline.sh` receives `model.display_name` and `effort.level` separately. place the bounded settings segment first, before cwd/branch, context and quota. this preserves the settings when long paths clip the right edge. require the closing bracket and following structural separator. extract from the ordinary composer’s recognized footer in `claude_composer.go`. a wider native footer can clip earlier. |
| native agy | dev-server `assets/routers/agy-observer::render` receives `model.{display_name,id,effort}`. choose display name when present, otherwise the same input’s id. emit the same settings segment on a dedicated first line of the enrolled renderer output, after the recognized stock footer when stacked; preserve original command output, exit semantics, stock stacking and quota observer. prove exact placement and idle/working repaint on signed agy. host: keep `agynative.Read` for existing activity/account evidence, use one foreground-fenced screen capture for the settings. an old callback file or its timestamp never supplies a current cell. cost: one extra native line and one capture per eligible agy row. |
| managed codex | `_worker_codex.py` owns the connected thread’s applied `model` and `reasoningEffort`; `thread/settings/updated` spells the latter `effort`. honor replacement/clear semantics. invalidate uncertain changes and reroutes. after settlement use one owning-client `thread/read` with same-thread live-loaded evidence from the same reply (qualify the pinned server’s loaded-only field before use), or remain unknown until the next bound settings confirmation. discard a reply crossed by another change. opening the thread applies requested effort once; ordinary turns leave the current provider selection alone. a persisted thread read or per-turn override cannot qualify. |
| managed claude | `_worker_claude.py`: use the same sdk client’s read-only `get_settings.applied.{model,effort}`. extract the pure read; `_load_settings` can change permissions. honor a relative remaining budget in the status request, cap this read at 100 ms and leave 50 ms to return. if time is insufficient, another read is outstanding, a mutation is unresolved, or the binding changes during the await, publish unknown. allow one outstanding read through completion/cancellation; discard late results. cost: one bounded sdk read handles project settings reloading between requests. |
| managed agy | `_worker_antigravity.py`: derive each part from the unique select option’s `currentValue` in categories `model` and `thought_level`. use the exact session’s open response and non-replay `config_option_update` replacements. missing/duplicate category clears that part. disconnect clears both. migrate post-open consumers of the launch-only copies to this projection. preserve pre-open validation. |

**native frame grammar.** for claude and agy, use an explicit bounded segment `[model Opus 4.8 │ effort max]`; model-only and effort-only omit the other clause. both absent emits no labels. an enrolled agy renderer with custom output keeps a blank first row in that case so a custom lookalike cannot acquire the settings slot. reject labels containing frame delimiters. delimiters in free-text cwd/branch must not create fields. require complete opening/closing marks at the provider-specific footer anchor and a unique parse. reject clipped, duplicate, transcript and overlay lookalikes. on an agy original-renderer error emit no segment and propagate its exit status. qualify no-original, stacked stock, and custom-renderer layouts; ambiguity clears the reading. the pane must repaint or erase a previously displayed segment when the provider withdraws it. a missing selection must never change activity or input eligibility. putting agy's segment before arbitrary custom output makes its anchor unambiguous and moves existing custom lines down one row when there is a leading settings or structural row. install readers before the new renderers; existing activity anchors keep their original behavior. remove orphan footer grammars; ship one settings reader per interface. never render or persist a whole provider status line as a model label.

**managed status.** factor the small state/draft/interaction/attention/pending projection out of `worker.py::_review_controls`; share that behavior without building work/menus for inventory. inventory `status` requests carry a relative budget and replies include protocol, backend, public thread, epoch and selection. the lifecycle registry supplies the expected thread/account/epoch. `ResolveLifecycleManaged` resolves the exact PID, start and socket from the current lease. `managedworker.CallWriter` checks the peer before and after the actual reply connection. compare the reply with the admitted binding. preserve independent activity/decision behavior on selection failure. use a 6144-byte bound for inventory status only. the old admitted reply is ≤4096 bytes. the additional fixed keys, punctuation, newline and two 36-byte uuids fit in 320 bytes; both label strings expand by at most 6 × (256 + 32) = 1728 bytes on json escaping. use compact encoding and prove the largest previously admitted pending reply survives with both maximum labels. no second worker call.

## implementation and acceptance

| small candidate pr | exclusive ownership and exit condition |
|---|---|
| 1 · contract and red | inventory designer owns `internal/api`, ephemeral carrier, DTO and fleet decoder. define slots and freeze independent signed-provider truth and wide/narrow examples. on macbook, write temporary real gateway→browser pty probes first. reproduce the missing cell on the shipped build with a known setting; qualify the native codex collision before implementation. |
| 2 · native | native designer owns screen grammars and companion dev-server renderers. publish one reading per observed pane generation and pid/start. retain original renderer output and activity. remove superseded/unreferenced settings paths. |
| 3 · managed | managed designer owns python adapters, worker status and socket contract. prove selection withdrawal, exact writer, mid-turn reads and bounded failure. |
| 4 · compose, paint, refactor | integration owner alone edits shared enrichment dispatch, then desktop designer owns `layout.go`, caption, and `docs/architecture.md` table contract. run all probes green, simplify, rerun them. cut hosts/workers/desktop together; inventory old workers and schedule explicit drain/reopen before rollout. never restart user work automatically. |

**live gate.** use dev-server’s `scripts/rehearse-worktree` on macbook. six signed disposable sessions, real authenticated gateway, real desktop grid. require five positive interfaces and the intentional blank native codex row. compare the positive sources against independent provider truth at idle, working, after an accepted change and after reopen. unsupported changes need two verified selections on separate sessions. require positive model and effort wherever supplied, a real absent-field case, and a change that clears a previously known part. exercise a second host, same-name siblings, writer/pane reuse, stale peer and ssh wrapper. controlled cases cover malformed sources, lost callback, sdk timeout, reordered reply, old worker, unicode, maximum wire size and admission width ±1. all-blank results cannot pass. existing android decoding and other status consumers keep their behavior.

**performance and cleanup.** ten monotonic outer-pty samples per affected gesture (open, navigate, refresh, resize), covering cold, warm and slow-peer cases. input→meaningful frame and accepted inventory→paint each <400 ms including measurement uncertainty. measure the browser with a populated inventory available. a refresh immediately after a provider mutation may wait for a new host sample, so measure that interval independently. record provider change→next inventory separately against the existing two-second host sweep and the five-second acceptance bound; a spinner alone does not prove populated rows. report missed polls and before/after capture, sdk and worker call counts. compare added/deleted lines and branches per owner; aim for fivefold reduction of duplicated paths, with identity and source checks intact. hash/reopen evidence outside scratch. after green/refactor delete only the temporary tests; run required checks on the remaining tree. record inner fixture teardown and rehearsal cleanup separately. close the issue only after acceptance.

**formal check.** the host binds a reading to the listed row. the desktop knows its last accepted row and its own request generation. a later foreground change alone cannot invalidate a remote browser’s cache until the host reports again. [model](models/BrowserSelection.tla) · [config](models/BrowserSelection.cfg)

| transition | implementation boundary |
|---|---|
| list / rebind | capture listed pane/writer identity and lane generation; the real actor can change independently |
| observe | host checks kernel peer or fenced pane; attach only parts witnessed for the listed actor |
| land / fence | `inventory.go::acceptInventory` and `checkInventory` accept or withdraw the whole row. a late reply cannot reinstate it |
| resize | project the accepted row at the new width; no read |

tlc 2.19 exhausted **3,424 states** (two holder generations, four lane increments, four field shapes, two widths). in the model, published parts belong to their cached row, superseded requests cannot become fresh, and visible parts match the accepted sample. weakening `CheckBinding` admits list → rebind → observe → land, attaching the new writer’s facts to the old row. weakening `CheckRound` admits list → observe → fence → land, reviving a withdrawn row. rerun the supplied config and each one-constant mutation. provider provenance, actual renderer/worker behavior and latency remain live qualification gates. [agy status-line protocol](https://antigravity.google/docs/cli/statusline/) · [claude status-line protocol](https://code.claude.com/docs/en/statusline)

[current publication model](models/CurrentSelection.tla) · [config](models/CurrentSelection.cfg)

tlc exhausted 31,544 states for current publication. disabling the actor check attaches a sample from a new process to an old row. disabling the revision check stamps an old durable read with a newer publication. both mutations violate invariants.

[managed probe model](models/ManagedSelection.tla) · [config](models/ManagedSelection.cfg)

tlc exhausted 36 managed probe states. weakening the deadline check admits a late read, and weakening the mutation check admits results after a settings change. a timed-out sdk task occupies its outstanding slot until completion.

## operating costs

| boundary | before the cut | after the cut |
|---|---|---|
| native codex and claude | one screen read for activity | one, reused for settings where admitted |
| native agy | one historical callback read for status and account | same callback read plus one fenced screen read per eligible sweep |
| managed current rows | no settings operation on the current feed | one small status call per admitted writer per sweep |
| managed claude | no sdk settings query from the current feed | at most one bounded read per eligible status call, held through late completion |
| managed codex | no settings repair read from the current feed | at most one live thread read after uncertainty, with subsequent callback updates or another explicit invalidation |
| managed agy | live config updates available to controls | same updates project selection with no additional provider call |
| desktop | current snapshot and revision watch | same routes. a settings change can advance the revision |

the current browser renders only the latest accepted snapshot for a fresh host. a provider change can arrive just after a sweep and therefore takes longer than a browser repaint. a missed or timed-out observation clears its cell, even if the previous sample had a value.

## candidate qualification

source `72f48def` and the companion dev-server renderer `e026252` passed the macbook rehearsals. signed native claude and agy, and signed managed codex, claude and agy all painted independent settings in the actual desktop. a second physical host proved same-name row isolation. a real ssh wrapper and a withdrawn peer kept empty cells. native codex stayed blank under the agreed scope. missing native agy model cleared while effort stayed selected. a stale writer failed the actual peer-PID guard on a reused socket, and a late browser reply failed its withdrawn generation.

ten samples per gesture peaked at 127.05 ms to open, 259.63 ms to navigate, 47.15 ms to refresh an available snapshot, and 243.05 ms to resize. accepted snapshot response to paint peaked at 47.92 ms. a provider command followed by immediate refresh took up to 1.83 s from provider input to paint. that interval spans the host observation cadence.

working native agy remains a [live verification gap](issues/browser-session-model-effort.md). managed codex and claude retained selection through their native process restarts. safe closure of their entire managed writers remains governed by their existing retirement rules. exact managed agy cold reopen hit the [branch ownership refusal](issues/managed-antigravity-close.md). these checks leave the candidate in the branch, with no deployment.

the feature removes the retired inventory observer and unused foreground confirmation. the skidbladnir go and python delta is 755 added and 251 deleted lines. dev-server provisioning and renderers add 66 and delete 18. the retained code is larger because it adds source-specific evidence and publishes ephemeral settings through the current feed. the requested fivefold reduction was not reached.
