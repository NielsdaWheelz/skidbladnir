# approvals and reader focus

draft 2, 2026-12-09. the acceptance contract for one hard cutover. implementation is on `approvals/integrated`; the acceptance criteria below are unchanged.

- issue records: [reach](issues/approval-keyboard-reach.md), [families](issues/unanswerable-approval-families.md), [live claude](issues/approvals-live-qualification.md).
- models: [`ApprovalProtocol.tla`](models/ApprovalProtocol.tla), [`ReaderFocus.tla`](models/ReaderFocus.tla).

## 1. goal

every approval a provider raises is answerable, with every native choice:

- from every client;
- from the keyboard on any terminal;
- without touching the draft.

the managed reader gets one focus model, and the screen explains it.

## 2. decisions

owner, 2026-12-09:

| # | decision |
|---|---|
| O1 | every provider approval is answerable through skid. an unanswerable family is a bug |
| O2 | a request never takes focus by itself |
| O3 | replace the whole reader focus model, not only approvals |
| O4 | ↑ keeps its meaning in the draft: caret, then prompt history |
| O5 | `shift+tab` leaves the draft upward: to the pending item nearest the draft, else the transcript's last row. ↑↓ then move in screen order. `ctrl+↑` and double-esc go |
| O6 | pending items, nearest the draft first: requests, recoveries, queued messages, tasks |
| O7 | remove the shelf (collected quotes go to the stash) and esc's jump back to the previous reader |
| O8 | `e` on a queued row recalls it into the draft |
| O9 | no arming delay |
| O10 | keep skid's codex category-wide auto-approval (`_codex_standing.py`, owner's 2026-12-04 choice) |
| O11 | offer claude's persistent rules exactly as claude does, naming where each is saved |
| O12 | claude plan approval (`ExitPlanMode`) gets claude's native choices |
| O13 | antigravity is included; fake-provider proof now, live proof when quota allows |
| O14 | android is verified on the emulator only |
| O15 | every test written for this work is deleted after green and refactor |
| O16 | docs sweep deferred |
| O17 | a newly focused card highlights its first choice; enter takes it |
| O18 | the doherty threshold binds responses to the owner's input, not how fast a request appears |
| O19 | jarvis changes in the same release; no compatibility json |

agent decisions. each is vetoable, and each names the alternative it rejects:

| # | decision | rejected, and why |
|---|---|---|
| A1 | focus never advances by itself after a decision | auto-advance: without arming, `1 1` answers two requests (`ReaderFocusAdvanceWeak`) |
| A2 | a request is a worker-minted uuid `handle` naming one native request in one writer binding. its content never changes; a changed native request gets a new handle | a digest of the operation and its options: it adds state and proves nothing the handle doesn't |
| A3 | the worker owns all approval copy and sends it as `display`. `Operation` is typed in go and python for the cli and jarvis. kotlin renders `display` and keeps `operation` as raw json | typed `Operation` in kotlin: about 150 lines for nothing the phone draws |
| A4 | one cli verb, `skid answer`, lists, answers and observes. it mints the action id when `--id` is absent and prints the observe command before sending | `approve`/`deny` verbs: more surface, same contract |
| A5 | the answer is a json body | `If-Match`/`Idempotency-Key` headers: the gateway relays to a unix socket, and one typed struct beats two carriers |
| A6 | message questions keep their store and lifecycle, and are retyped only | merging them with native questions: a different concept (non-blocking, answered by a message, survives epochs) |
| A7 | every provider binding gets a new writer epoch, and rebinding closes the old binding's answers | a per-serve epoch: codex ids collide across connections (`NidOnlyWeak`), and answers strand (`StrandedWeak`) |
| A8 | every action the worker sees is journaled, refusals included. observing an action the worker never saw voids it | unjournaled refusals: a client can't tell refused from lost, re-answers, and the late original wins (`ResendWeak`) |
| A9 | the worker journals `writing` before the native write. a crash or rebind turns `writing` into `unknown` | journal after write: a crash reports `closed` for an answer the provider applied (`WriteFirstWeak`) |
| A10 | keys resolve against the last painted pending order, and decision keys act only on a painted card | resolving against current state: a request arriving between paint and key takes the keystroke (`LiveWeak`) |
| A11 | declare codex `requiredHumanApproval`, so `humanCommand` requests reach skid. `experimentalApi` is already on | leaving it off: those commands fail silently |
| A12 | phone notifications show no answer buttons. the owner answers in the card | buttons: a scoped grant deserves the whole card |
| A13 | standing grants (O10) are created only by their card option on root command and file requests. the harness answers at raise. the scope recheck runs inside the write hook, before `writing` is journaled. a failed recheck journals nothing, and the request is raised as a card | today's recheck after recording, which re-asks on the same request: two actions for one request, breaking `OneWinner` |
| A14 | skid's own tools keep their authority. worktree handoff and pull-request unlink come only from the root turn. a child's request is refused at raise, with a ledger row naming why. project-init edits offer only allow once and deny | answerable from children: a child would gain the root's authority |
| A15 | the actor is stamped by the gateway: the device for tui and phone, the peer session or `cli on <machine>` for the cli, `harness` for standing grants. there is no self-answer guard | a self-answer guard: it is not a security boundary, since the agent can unset `TMUX`, and it is scope beyond O1–O19 |
| A16 | attachments on native question fields stay, keyed by handle | dropping them: a silent feature loss |

## 3. target behaviour

### reader places and keys

there are three places, top to bottom: **transcript**, **pending**, **draft**.

- at most one overlay is open at a time, and it owns exactly what it draws.
- esc closes the overlay and returns to the place that opened it.
- in a place, esc returns to the draft with its caret.

| place | keys |
|---|---|
| draft | today's editing: enter, tab, shift+enter. ↑↓ move the caret, then step through prompt history. ctrl+r history picker, ctrl+g palette, ctrl+f find, ctrl+c interrupt. **shift+tab** goes up |
| pending | ↑↓ move in screen order. in a focused card they move the highlight. ↑ from its first choice goes to the item above, and ↓ from its last choice to the item below, or to the draft. each row draws its own keys |
| transcript | today's message keys (↑↓ row, space fold, 1–4 depth, i inspect, e edit from here, f fork, …). ↓ past the last row goes to pending, else to the draft |

**pending order.** requests sit nearest the draft, oldest first (`1 of 3`). then recoveries, queued messages, tasks.

**the screen states every key it accepts.**
- rows carry their own keys.
- the draft's foot reads `shift+tab answer` while a request waits, and `shift+tab messages` otherwise.
- any action whose only key is an option chord gets a row key or a palette entry. the recovery rows replace `option+x/u/c/enter`. option chords that have another path stay as accelerators.

pending rows:

| row | keys |
|---|---|
| approval card (expanded when focused, first choice highlighted) | 1–9 pick · enter take the highlighted choice · tab note on the highlighted choice, where allowed · space details · esc draft |
| question card | field editing per field kind · attach where the field allows · enter send · skip, where allowed |
| recovery (lost delivery, unchecked result, provider switch, compaction offer, kept queued input) | enter for its primary action (check, restore, apply) · x dismiss or cancel |
| queued message | e recall into the draft (refused while the draft has text: `draft has text · send or stash it first`) · x remove |
| task | enter inspect · x stop |

**focus behaviour.**
- an arriving item never changes focus.
- after a decision the card keeps focus. it shows `sending…`, then `sent · <choice>`, until the provider closes it.
- when the focused item leaves, focus rests on nothing just above the draft. there, ↑ picks the nearest item, ↓ returns to the draft, and other keys show `nothing selected · ↑ to choose`.

### the card

the card has these rows, top to bottom:

- the operation line;
- the context line;
- up to 3 preview rows;
- numbered choices;
- the address row.

```text
  ? run git push --force-with-lease origin feat/approval-card
    main turn · in ~/src/skidbladnir
  › 1 allow once
    2 allow commands starting with `git push` · always, every project
    3 deny
    4 deny and stop the turn
  ↑↓ move · 1–4 pick · enter allow once · space details · esc draft
```

unfocused, the card is one line. only the nearest card shows the hint:

```text
? run git push --force-with-lease origin…   shift+tab answer
```

### cli

```text
skid answer SESSION_REF [--json]                              # list pending requests
skid answer REQUEST_REF --option ID [--note TEXT] [--id KEY]  # approval
skid answer REQUEST_REF --stdin [--skip] [--id KEY]           # question; stdin {"<field>": ["value", …]}
skid answer REQUEST_REF --observe --id KEY                    # receipt; voids an action the worker never saw
```

- `REQUEST_REF` is `request/<saved>/<handle>`.
- `skid wait --json` emits that exact string together with the request, and reports attention for any pending request in the waited session.
- the listing has one line per request: ref, machine, provider, requester, operation (cut first), options (never cut).

### phone

the phone shows the same card in the existing review screen. a notification shows only a title and a body: `run git push --force-with-lease…`, then `codex · skid on macbook · main turn`.

## 4. concepts and schema

the canonical definition is go (`internal/api`), with golden json under `internal/api/testdata/requests/`.
- python (`managed/src/skid_managed/_requests.py`) and jarvis mirror it field for field.
- kotlin mirrors everything except `Operation` (A3).
- every union is a `kind` string plus exactly one payload, and decoders refuse anything else.

```text
Request   = { handle: uuid, requester: Requester, display: Display,
              kind: "approval" | "question", approval?: Approval, question?: Question }
Requester = { work: string (empty = main turn), label: string }
Display   = { summary, context, preview: [string] (≤ 3), details }   // worker copy, rendered verbatim

Approval  = { operation: Operation, options: [Option] }   // options non-empty, ids unique
Option    = { id, kind: OptionKind, label, note: bool }
OptionKind = allow_once | allow_always | reject_once | reject_always
           | stop                                         // deny and end the turn
           | other                                        // a provider shape skid can't classify; label is the provider's

Operation = kind + payload:
  command     { text, cwd, reason? }
  stdin       { target, text }
  network     { host, protocol, port, command? }
  permissions { paths: [{ path, access: read|write }], network: bool, scope: turn|session }
  files       { changes: [{ path, change: create|edit|delete, added, removed, diff }] }
  tool        { name, input: json }                       // claude tools other than Bash and edits
  mcp_tool    { server, tool, input: json }
  plan        { markdown }
  url         { server, url }
  unknown     { method, text }                            // the provider's own choices, quoted

Question  = { title, fields: [Field], skippable: bool }   // one native request = one Question
Field     = { id, prompt, kind: choice|text|number|boolean, choices?: [string], multi?: bool,
              other?: bool, secret?: bool, attachments?: bool, required: bool, note: bool }

Answer    = { handle, action: uuid, option?: string, note?: string,
              values?: {field: [string]}, attachments?: [ReviewAttachment], skip?: bool }
            // approval: option (+ note). question: values (+ attachments) or skip. anything else is refused
Receipt   = { action, handle, state: recorded|writing|responded|closed|unknown|refused|void,
              reason?: settled|withdrawn|ended|invalid, winner?: { action, actor, option }, actor: Actor }
Actor     = { kind: device|cli|harness, name: string }
```

- **receipt states.**
  - `unknown`: the native write may have reached the provider before a crash or rebind.
  - `void`: an observed action the worker never saw. it can never win.
  - `closed`: the provider heard nothing.
- **the page.** it carries `requests: [Request]`. attachment manifests are keyed by `handle`.
- **deleted.**
  - types: `ReviewInteraction`, `ReviewInteractionAnswer`, `ReviewInteractionReceipt`.
  - the managed status field `interaction` (`worker.py:1850`, `agentcontrol/managed.go:39-46`).
  - fields and flags: `answerUnavailableReason`, `allowsNote`, `allowsText`, `instructions`, and `choices` as labels.
- **unchanged.**
  - `api.Interaction` in `status.go`, used for native-terminal detection.
  - message questions keep their own types, minus the fields they borrowed.

## 5. architecture and ownership

```text
provider adapters ──ask/withdraw──▶ Requests (worker) ──journal──▶ disk
   (claude, codex, acp)                 ▲ request-answer / request-observe
                                        │ unix socket
                      gateway (relay, stamps the actor) ◀── tui · android · cli · jarvis
```

**`Requests`.** worker, new `_requests.py`.
- it replaces `_session_interaction.py` and the answer half of `_worker_review.py`.
- it owns handles, the journal, settlement and epochs.
- it is built once per worker, with its journal, and adapters receive it at construction.
- contract: `ask(Request) -> Decision | Values`, `withdraw(handle)`, `end_binding()`, plus two socket ops, answer and observe.
- functional core: `step(state, event) -> (state, effects)` over raise, submit, observe, write, ack, withdraw and rebind, as in `ApprovalProtocol.tla`.
- imperative shell: socket, journal fsync, and the native write with its write hook.
- the answer op returns after the native write, or after a refusal.

**provider adapters.** each owns three things:
- native → `Request` translation, including `display`;
- the label words (§8);
- `Decision` → native encoding.

adapters carry no answer gates. policy that must refuse does so at raise (A13, A14), never after recording.

**gateway.** it relays the two ops and stamps the actor (A15). `wait` reads `requests`. the managed status reads `requests` in place of `interaction`, and so do notifier transitions. message questions are unchanged in place.

**clients.** they compare handles only, key their journals by action, and never resend an action they can't account for: they observe it. the tui's state is one value:

```go
type readerFocus struct {
	place   place     // transcript | pending | draft
	item    pendingID // identity, chosen only by keys, from the painted order
	choice  int       // highlighted choice in the focused card; 0 on entry
	note    *string   // open note on the highlighted choice
	details bool
	overlay overlay   // nil or the sole owner of its region
	origin  place     // where esc from the overlay lands
}
```

- `readerFocus` replaces about 25 routing fields.
- key, paste, pointer and paint dispatch read it in one order.
- focus changes in a pure `nextFocus(state, key, painted) -> state`.

**construction is acyclic.**
- worker: launchers → adapters → `Requests` → journal and native transport.
- gateway: it builds its socket client.
- clients: they build `fleetclient`.
- execution-specific values (option, note, action id) travel with each call.

## 6. state machines and invariants

**request** (worker): absent → pending → answered → responded, or withdrawn by provider cancel, turn end or rebind.

**action** (journal, per action id): absent → recorded → writing → responded. from there:
- recorded → closed;
- writing → unknown;
- absent → refused;
- absent → void.

**`ApprovalProtocol.tla`.** checked over 30,012 states, with 2 bindings, 2 native ids and 3 actions:
- `ExactRequest`: an action that won a request won the one its client named.
- `OneWinner`: one action per request.
- `OneResponse`: the provider hears at most one response.
- `NoLateResponse`: no response reaches a withdrawn request.
- `NoGhostWin`: an action its client gave up on never wins.
- `Honest`: `closed` means the provider heard nothing.
- `Settles`: every winning action ends `responded`, `closed` or `unknown`.

its weak configs fail as named:

| config | change | breaks |
|---|---|---|
| `NidOnlyWeak` | the native id serves as the handle | `ExactRequest` |
| `StrandedWeak` | rebind doesn't close | `Settles` |
| `ResendWeak` | observe doesn't void | `NoGhostWin` |
| `WriteFirstWeak` | no `writing` before the write | `Honest` |

**`ReaderFocus.tla`.** checked over 31,580 states, with 2 requests and 1 other item. requests join nearest the draft, the harsher order.
- `NoRebind`: every decision reaches the item the user's keys chose.
- `Painted`: that item was on screen when chosen.
- `UserMoves`: away from the draft only by the user's keys.

its weak configs fail as named:

| config | change | breaks |
|---|---|---|
| `IndexWeak` | positional cursor | `NoRebind` |
| `StealWeak` | focus on arrival | `UserMoves` |
| `AdvanceWeak` | auto-advance | `UserMoves`, and the next key `NoRebind` |
| `LiveWeak` | resolution against current state | `Painted` |

**what the models prove.**
- the handle must carry the binding;
- rebinding must close;
- observing must void;
- the journal must precede the write;
- focus moves by identity, against the painted order, only on keys.

**what they don't cover.** these are enforced by code and tests instead:
- actor stamping;
- harness answers, which are ordinary actions to the model;
- provider replay of pending requests, which get new handles;
- choice movement within a card;
- draft content, which only the draft's own keys change.

## 7. provider coverage

**rules.**
- the offered set is exactly what the native request offers. for codex that is `availableDecisions`, else codex's documented default for the family, mapped by shape.
- a shape skid can't classify becomes `other`, carrying the provider's label and raw value.
- "now" is skid at `2b141af9`.
- versions: codex 0.174.0 per `_codex_catalog.py:34`; claude sdk 0.2.130; antigravity 1.5.26.

| provider | family | native choices → kind | note | now |
|---|---|---|---|---|
| codex | command | accept → allow_once · acceptForSession → allow_always (this command, this session) · acceptWithExecpolicyAmendment → allow_always (commands starting with …, saved to codex rules) · decline → reject_once · cancel → stop. root only: skid's standing grant (A13) | none | session and amendment missing |
| codex | network | accept · acceptForSession · applyNetworkPolicyAmendment allow → allow_always (saved) · applyNetworkPolicyAmendment deny → reject_always (saved) · decline · cancel | none | dead card |
| codex | command-permissions, stdin | accept · cancel | none | dead card |
| codex | humanCommand | accept · decline · cancel (A11) | none | fails silently |
| codex | files | accept · acceptForSession · decline · cancel. root only: skid's standing grant (A13) | none | session missing |
| codex | permissions | turn · turn with strict review · session · deny | none | dead card |
| codex | requestUserInput | question: options, "none of the above" with note, text, skip, `isSecret` | per field | secret ignored |
| codex | mcp tool approval | allow · allow this session · always allow · cancel | none | ok |
| codex | mcp form | question: string, integer, number, boolean, single and multi choice | none | number and multi auto-cancelled |
| codex | mcp url | open the url, then accept · decline · cancel | none | auto-cancelled |
| codex | tool_suggestion | the shapes codex sends, as `other` until verified live | none | dead card |
| codex | skid workflow: worktree handoff, pull-request unlink | root only (A14). its two named decisions | none | ok at root, dead in children |
| claude | tool ask (Bash, edits, Read, WebFetch, `mcp__*`) | allow once · each suggestion claude sends, with its destination (session, localSettings, projectSettings, userSettings), only when the raw request doesn't suppress persistent rules (`claude_sdk.py:84-91`) · deny · deny and stop (`interrupt`) | deny: native message. allow: skid sends the note as guidance after the allow; a failed send is a ledger row | destinations rewritten to session; setMode and addDirectories dropped; a skid-synthesized whole-tool rule offered (goes); notes on Bash only |
| claude | project-init edits | allow once · deny (A14) | deny | ok |
| claude | AskUserQuestion | question with notes, skip, free text | per field | answers only |
| claude | resume dialog | question | none | ok |
| claude | ExitPlanMode | approve with each `setMode` suggestion the request carries · keep planning (deny with note). plan capture and save-plan stay; they happen at raise | deny | always denied |
| claude | app-iframe `mcp_call` | answered like any tool ask; the requester is the app | as tool ask | denied |
| antigravity | permission | allow_once · allow_always · reject_once · stop (`session/cancel`, then `cancelled`). the post-choice `_check_policy` gate goes | none | allow_always dropped |
| antigravity | `interaction_` question | question from its options | none | auto-cancelled |
| antigravity | form elicitation | declare the form capability; question | none | refused |

pitfall: claude drops whole-tool rules sent with `ruleContent: null`. the adapter keeps the fix in `_claude_permissions.py:11-19`.

## 8. content

each provider package gets a designer and a reviewer. the designer sets its words within this schema before any code is written. the reviewer checks them against these rules:

1. the verb names the effect (`run`, `edit`, `connect to`, `type into`, `call`, `open`), never the tool or protocol.
2. scope is matcher, duration and place, exactly:
   - ``allow commands starting with `git push` · always, every project``
   - `allow api.github.com · this session`
   - `always in this project, just you (.claude/settings.local.json)`
   - skid's own grants say so: `allow commands in this sandbox · this session (skid)`.
   - where skid can't derive the scope, quote the provider: `"Approve" (codex's words)`.
3. options follow the provider's order where it has one. otherwise: once, standing allows narrow to broad, deny, standing denies, stop.
   - digits never renumber while a card is shown.
   - the first choice is never a standing option, since enter takes it (O17).
4. truncation:
   - commands wrap and are never cut.
   - paths keep their tail.
   - urls show the whole host.
   - an elision says how much it hides.
   - details (space) show everything verbatim.
5. every state except open says what happened and the next key:
   - `sending deny…`
   - `sent · deny`
   - `already answered on android · allowed once`
   - `withdrawn · the turn ended`
   - `reply lost · it may have reached claude · r check`
   - `not sent · <reason>`
6. one word table serves tui, phone and cli.

## 9. hard cut: delete

- **tui:**
  - option+i review and `inspectPending` as an answer route;
  - the waiting picker, `ctrl+n` next request, the esc→alt+i hack;
  - `ctrl+↑`, double-esc;
  - the shelf (`passageShelf`, `shelfRoom`, `reconcileShelfRoom`, `ctrl+→`) and `jumpBack`;
  - the activity request rows;
  - `hasBlockingInteraction`'s slow poll.
- **worker:**
  - `interaction-answer-observe`, and the unreachable reserve-replay branch;
  - double fingerprints, `ANSWER_UNAVAILABLE`, `enabled`, `source_available`, `prepare_answer`;
  - every post-record gate, including antigravity's `_check_policy` after a choice;
  - codex dead prompts and the `acceptForSession` strip;
  - claude's synthesized whole-tool rule;
  - every `request.answer.*` grant, with `_worker_qualification.json`'s entries and their consumers.
- **wire and journals:**
  - the types in §4;
  - legacy journal keys in tui and android;
  - the gateway's legacy probe;
  - the fleetclient `Observe` answer branches;
  - android re-sending the answer to check its status;
  - label-as-answer cli json.
- **docs:**
  - `managed-terminal-controls.md` §3's request clause is rewritten to this spec;
  - so is `managed-composer.md`'s approval row.

## 10. work packages

**ownership rules.**
- each file has one owner. existing tests follow the code they test.
- branches: one cutover branch takes small PRs, and it may be red between P0 and the last consumer. main takes one merge, once §12 passes.
- the release ships the hub, every gateway, the desktop, the phone and jarvis together.

**dependency graph** (an arrow means "comes before"):

```text
P0 ──▶ P1 ──▶ P2, P3, P4
P0 ──▶ P5 ──▶ P6b, P7, P8
P0 ──▶ P6a ─▶ P6b
P9 last
```

| pkg | owns | content |
|---|---|---|
| P0 contract | `internal/api`: new `requests.go`; `review_source.go`, `review_editor.go`, `review_attachments.go` (re-key to handle); protocol bump; `testdata/requests/*.json`; `docs/models/ApprovalProtocol*`, `ReaderFocus*` | §4 go types, decoders, golden json |
| P1 requests core | `_requests.py`, `_session_interaction.py` (deleted), `_worker_review.py` (whole file), `worker.py`, `_worker_qualification.py`, `_worker_qualification.json`, `_review_items.py`; tests `test_orchestration_claim.py`, `test_owner_home_restore_tmp.py` | §5 core; A7–A9, A15 stamping intake |
| P2 claude | `_worker_claude.py`, `_claude_permissions.py`, `_claude_guidance.py`, `claude_sdk.py`, `_plan_workspace.py`, `_proposed_plan.py`, `_claude_resume_dialog.py` | §7 claude rows; O11, O12, A14 project-init |
| P3 codex | `_worker_codex.py`, `_codex_decisions.py`, `_codex_standing.py`, `codex_app_server.py`, `_codex_mcp_apps.py`, `_codex_worker_controls.py`; test `test_codex_launch_permission.py` | §7 codex rows; O10, A11, A13, A14 workflow. first, reconcile the codex pin: `_codex_worker_controls.py:1163` checks 0.171.0 while the catalog pins 0.174.0 |
| P4 acp | `_worker_antigravity.py`, `_acp.py`, a fake acp provider | §7 antigravity rows; O13 |
| P5 relay and cli | gateway: `review_editor`, `orchestration`, `orchestration_task`, `review_pages`, `review_attachments`, `review_message_questions` (`.go`). `internal/review/message_question*.go`. `internal/agentcontrol/{observation,managed}.go`. `internal/managedworker/*`. fleetclient: `review_interaction`, `orchestration`, `client`, `managed`, `review`, `review_attachments`, `wait` (`.go`). `internal/agentcli/*`. `internal/notifier/transitions.go` | §3 cli; A4, A5, A15; the message-question retype |
| P6a reader focus | `internal/sessionui` passages: `view`, `paint`, `shortcuts`, `reading`, `history_cycle`, `history`, `editor`, `scroll`, `status`, `paste`, `work*`, `activity`, `contract`, `stash`, `queue_edit`, `transcript`, `navigation`, `child` (`.go`). `pane_input.go` | §3 places and pending rows; O3–O8, A10; recoveries as rows; the poll cadence (§12.6). step one: a table mapping every existing action to its row key or palette entry |
| P6b reader card | new `passages_card.go`. passages: `controls`, `panel`, `message_question`, `question_files`, `ledger_detail`, `attachments` (`.go`). `browser_live.go`, `attachment_preview.go` | §3 card, O17, transport, journal, receipts |
| P7 android | `ReviewData.kt`, `ReviewDraft.kt`, `PassageReviewScreen.kt`, `PassageReview.kt`, `NotificationState.kt`, `ReviewAttachments.kt` | handle identity, card, receipts, A3, A12 |
| P8 jarvis | `jarvis/src/jarvis/agent_tools.py`, `agent_control.py`, `tests/managed_orchestration.py` | O19: the new json and `skid answer` |
| P9 docs | the docs in §9 and `docs/codebase-map.md`. delete the three issue records once proven; open `docs/issues/agy-approval-live.md` | |

**the seam between P6a and P6b** is narrow. P6a places and focuses rows. P6b's card is a value:
- `view(width, focused, choice) []string`
- `key(k) (effect, handled)`

## 11. verification: red, green, refactor, delete

all builds, tests and live runs happen on macbook, through a skid terminal (`skid start --delegate --machine macbook`). evidence goes under `~/.local/state/dev-server/evidence/approvals-cutover/`, hashed.

1. **red.** write these first, and watch each fail on `2b141af9`.
   - **P0:** golden round-trips in go, python, kotlin (display only) and jarvis.
   - **P1:** an in-process provider asks. assert:
     - one winner;
     - a refusal is observable;
     - observing an unseen action voids it, and its late arrival is refused;
     - a duplicate action names the winner;
     - rebind closes, and a crash during a write yields `unknown`;
     - withdraw refuses;
     - an old handle is refused with `ended`.
   - **P2–P4:** fake native transports drive the real worker: claude control json lines, codex json-rpc, acp. for each family:
     - every native choice is offered;
     - each choice writes exactly one correctly encoded response;
     - a child's handoff is refused at raise;
     - standing grants answer at raise and recheck in the write hook.
   - **P5:** real gateway plus worker plus fake provider. cover:
     - list, answer and observe;
     - a concurrent tui-and-cli race;
     - `wait` attention;
     - actor stamping.
   - **P6:** key-script tests on `passageView`, against an httptest gateway. cover:
     - shift+tab and ↑↓ order, card edges, focus on nothing;
     - an arrival leaves focus where it was;
     - a key before paint resolves against the old order;
     - the draft is byte-identical afterwards;
     - no auto-advance; recall; recovery rows;
     - an overlay's esc returns to its origin.
   - **P7:** an emulator journey: answer, receipt, draft intact.
   - **P8:** jarvis's own tests, on the new json.
2. **live** (macbook, ghostty).
   - claude-work:
     - Bash allow once;
     - a persistent rule written to `settings.local.json`, byte-checked, then restored;
     - deny with a note;
     - plan approve with mode.
   - codex-work:
     - command allow once and allow for session;
     - an execpolicy amendment written, checked, then removed;
     - files for the session;
     - network, if it can be provoked;
     - a standing grant created and used.
   - every other family is fake only, and the evidence lists them.
   - you run one check in terminal.app with default settings, about two minutes: shift+tab, then a digit, with the draft intact.
   - latency: a trace log stamps the times §12.6 names. it is deleted with the tests.
3. **green, then refactor** to the rules:
   - no `reflect.DeepEqual` or struct `==` on requests;
   - unions with exhaustive switches;
   - LOC reported per package, aiming net negative.
4. **delete every test** written for this work (O15). the tla+ models stay in `docs/models`.

## 12. acceptance

1. every §7 row offers every listed choice, and each choice yields one correct native response: by fake for all rows, live for the families §11 lists.
2. in ghostty and in terminal.app defaults, from a draft holding text: shift+tab, then a digit or enter, answers. the draft is byte-identical afterwards, and esc restores the caret.
3. an arrival never moves focus. no key acts on a card before that card was painted. after a decision, the next key does nothing to any other request.
4. a tui-and-cli race yields one winner, and the loser shows `already answered by …`.
5. lost replies and restarts:
   - a lost reply is resolved by observing, never by resending;
   - observing an unseen action voids it;
   - after a rebind or restart, old handles are refused with `ended`;
   - a write interrupted by a crash reads `unknown`;
   - nothing stays `recorded` or `writing`.
6. doherty (O18), measured on macbook over 50 samples:
   - key → frame ≤ 400 ms p95 (key received in the tui → frame written);
   - answer → `sent` or refusal ≤ 400 ms p95 (tui send → receipt painted);
   - poll cadence: 100 ms while the reader is visible and a turn works, a request is pending, or an answer is in flight, whatever the scroll position. 1 s otherwise;
   - arrival (worker raise → tui paint) is bounded by that cadence, not by doherty.
7. none of these remains in go, python, kotlin or jarvis:
   - `ReviewInteraction`
   - `answerUnavailableReason`, `answer_unavailable_reason`, `ANSWER_UNAVAILABLE`
   - `allowsNote`, `allows_note`
   - `interaction-answer`
   - `request.answer.`
   - `inspectPending`, `hasBlockingInteraction`
   - `passageShelf`, `shelfRoom`, `jumpBack`
   - `option+i review`
8. both tla+ models pass, and every weak config fails as §6 states.
9. the reviewer checks the copy against §8.
10. on the android emulator, an approval is answered, its receipt shows, and the draft stays intact.

## 13. non-goals

- a new transport (push or long-poll);
- arming;
- the `@` merge of the context pickers;
- a redesign of the transcript keys beyond entry and exit;
- browser-level keys (option+1–9);
- a redesign of message questions;
- phone ui beyond the card;
- notification actions;
- new skid-side grant kinds;
- a self-answer guard;
- the docs sweep.

## 14. trade-offs taken

- **↑ keeps history (O4).** the transcript and pending items cost `shift+tab` plus arrows.
- **no arming, first choice highlighted (O9, O17).** a reflexive `shift+tab enter` allows once the nearest painted request. the only guards left are painted-only resolution and no auto-advance.
- **standing grants kept (O10).** skid stays a second grant authority: about 350 lines, plus a scope recheck in the write hook.
- **tests deleted (O15).** regressions in focus and coverage will return silently. the tla+ models remain.
- **emulator only (O14).** device-only phone failures go untested.
- **arrivals outside a turn (O18).** they take up to 1 s to appear.
- **one coupled release (O19).** the hard cut couples the hub, gateways, desktop, phone and jarvis. huawei, if still offline, stays incompatible until updated. the cutover branch is red between P0 and the last consumer.
- **fake-only families.** network and permissions may be provable only with fakes.
- **plan approval.** it can't offer claude cli's clear-context choices, because afaict `can_use_tool` can't express them.
- **no self-answer guard (A15).** any agent that can run `skid answer` can answer any request, its siblings' included. the stamped actor makes this visible, not impossible.
- **kotlin keeps `operation` as raw json (A3).**
- **the 5× cut holds only locally.**
  - the dispatch core shrinks from about 290 lines to about 60.
  - the approval card path shrinks from about 1,300 lines to about 350.
  - the reader overall shrinks 2–3%, the worker core about 40%.

## 15. known unknowns, for implementers

- the codex pin disagrees with itself (P3 starts by reconciling it).
- `tool_suggestion`'s choices are unverifiable from the repo.
- which `setMode` suggestions `ExitPlanMode` carries in sdk 0.2.130.
- whether network and permissions requests can be provoked live.

## cutover notes

the o18 merge keeps the shared text editor for request text, numbers, notes and attachment paths. tab and shift+tab change fields in a native question, leaving the arrows to the text editor. option+o removes a staged path and option+i opens details, leaving ctrl+u and ctrl+d as edits. persisted message questions use ctrl+p and ctrl+n to change fields because their tab still queues the answer. ctrl+x dismisses a persisted question without competing with delete. private text stays masked and outside clipboard copies. compaction recovery stays on its pending row. one caret is terminal state, never a printed field glyph.

the pending card compares the drawn request and edit revision before enter acts. an enter that keeps a note, path or other value cannot also send the answer. the window's existing quiet interval absorbs held enter on a pending item without changing the raw terminal's input or the ordinary draft's enter. `RequestEntry.tla` checks this bounded card transition. its weak variants admit unpainted values or let a held repeat send after a keep. it does not prove terminal flush timing or provider write settlement.

- installed stock codex does not offer command-session approval for ordinary
  commands, and does not reliably expose whether a pending command will run
  within the sandbox. preserve the native set and do not grant standing
  command authority from an ambiguous callback. the live file standing
  grant writes a harness receipt. [ordinary command session choice](issues/codex-ordinary-session-grant.md),
  [standing command scope](issues/codex-standing-command-scope.md)
- if the provider offers only standing or opaque choices, the desktop shows
  the whole set with no enter default. a digit, a pointer hit, or explicit
  highlight on a painted choice can take it without synthesizing a provider
  decision. otherwise the first one-shot or stop choice leads.
- canonical commands and labels are complete within the bounded wire format.
  supplemental context may be shortened with an omission count. commands and
  option scope are available in scrollable details; controls are escaped
  visibly. the wire bound still excludes some otherwise valid native offers.
  [envelope](issues/approval-request-envelope.md)
- old answer routes are gone. a worker lacking `requests/1` must restart to
  answer. already accepted files and message questions retain their custody
  through private storage normalization; that does not accept old wire calls.
- the desktop opens an elicitation link only after a key on its painted card
  and on the viewing desktop. a remote terminal can copy the exact url.
- the cli takes a native question's named skip or decline via `--option ID`;
  `--stdin` carries typed field answers. there is no separate `--skip` switch.
- the full-detail copy check is still open for some non-command operations
  and long receipts. [display fidelity](issues/approval-display-fidelity.md)
