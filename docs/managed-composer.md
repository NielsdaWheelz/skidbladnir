# the managed composer

contract for the desktop chat's input area, designed against `f72c422b`. the composer states what enter will do, to which model at which effort, beside the caret. it amends [desktop frame](desktop-frame.md) rule 8, the composer clauses of [design language §17](design-language.md#managed-conversation) and the model paragraph of [managed terminal controls §2](managed-terminal-controls.md).

**owner decisions (2026-12-08).** enter/tab verbs and the model label leave the keys row for the composer. the composer's fill is raise; forge stays on the active tab and the new-session fold. effort draws as signal bars and up raises it. the composer uses the terminal's real cursor: steady gold bar. a compaction offer that appears on a begun draft is kept, not applied. the account label stays in the heading alone. each typed command gets its own verb, in lane 1. the picker's state encoding is left alone. the seven behaviour changes below are accepted. no permanent test is added, the contract's table included.

## target

```text
  ▸ editing ground.go · 0:42                              ctrl+c interrupt
  ? run go test ./internal/sessionui                       option+i review
  queued · then update design-language §17
▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔▔
▌ and make the rail run the full height of the draft▏
  enter steer · tab queue                          claude-fable-5-2 · high
                                                                  (status)
shift+enter newline · ctrl+g commands · ctrl+f find · ctrl+↑ messages (keys)
```

with the model picker open the draft stays in view and the foot grows to three rows:

```text
▏ and make the rail run the full height of the draft
  model   claude-opus-5-5   ‹ claude-fable-5-2 ›   claude-sonnet-5-5
  effort  ▂▄▆█  max                                             was high
  enter apply · ←→ model · ↑↓ effort · p provider… · esc close
```

| part, top to bottom | content |
|---|---|
| their rows | live step, requests, tasks and queued rows, in today's order. an approval row leads with bold ember `?`, bold ink label, on the ask fill when the ground has one. |
| lip | one row of `▔` on raise, in the composer ink mixed 40% into raise. drawn when the stage has 24 rows or more. |
| attachments, pasted-file offer | today's rows and content, on raise. |
| draft | rail and text on raise. the rail marks every row: `▌` while typing, quiet `▏` while parked. text starts in column 2. the measure is the stage width less two, always. no placeholder. |
| foot | the address row: verbs left, `model · effort` right. the picker's three rows replace it while the picker is open. |

## rules

1. **enter and tab do exactly what the foot names.** where it names neither, neither delivers.
2. **variable at the caret, constant on the floor.** the address row holds what changes with state. the keys row holds bindings that do not. neither repeats the other.
3. **state never moves geometry.** the address row is always present. the measure never depends on state. the composer's height changes only with draft rows, attachment rows, the picker and crossing 24 rows.
4. **gold is a line.** rail, lip and cursor. the chat has no gold-tinted surface.
5. **words carry everything.** ink repeats the verb. every frame reads correctly through `ansi.Strip`.
6. **absence is blank.** an unknown model or effort omits that part. no stand-in glyph.
7. **an asynchronous event never gives enter a lossy effect on a begun draft.**
8. **one painter per fact.** account in the heading. model and effort in the address row. highlighting in the picker changes nothing.

## concepts and owners

| concept | meaning | owner |
|---|---|---|
| send contract | what enter, tab and option+c do now. a pure function of the accepted page, local delivery state, the draft and its command | new `passages_contract.go` |
| draft command | the one classification of a typed command: none, aside, clear, usage, feedback, goal, compact. each value keeps today's predicate whole: `sideChatQuestion` with an environment id, `clearCommand`, `/usage-limits` with a conversation, `api.ComposerFeedbackReason` on codex, `api.IsGoalCommand`, `api.IsCompactCommand` | `passages_contract.go` |
| compaction answer | per conversation: the last offer answered, whether the full history is kept, whether a key said so | `return_compaction.go` |
| composer focus | `typing` when the frame gives the chat the keys, focus is the editor and nothing but the child question is modal. otherwise `parked`. the frame passes key ownership into `paint` | `passages_paint.go` |
| composer ink | parked: quiet. typing: gold when enter sends into an idle conversation, frost when the keys only join or queue behind a running turn, quiet when they do nothing. an empty draft takes the ink its first character would. colours rail and lip | `passages_paint.go` |
| floor | the frame's keys row while the chat editor has the keys | `passages_paint.go` (`keysLine`) |

## send contract

sealed variants, following the convention in `status.go`. paint and key dispatch both switch on this value. no other code decides whether or how a draft goes.

```go
type sendContract interface{ sendContract() }
type contractChild struct{}                       // the child question form: its own gates and words, unchanged
type contractDetached struct{ scope draftScope }  // the page is not current
type contractInFlight struct{ scope draftScope }  // a delivery or editor settlement is outstanding
type contractEmpty struct {                       // nothing to send
	scope      draftScope
	next       effect                         // what enter becomes with the first character
	toggle     toggle
	slash      bool                           // a typed / opens commands
	history    bool                           // up recalls
	suggestion *api.ReviewPromptSuggestion    // tab takes it
}
type contractBlocked struct {                     // content exists and cannot go
	scope           draftScope
	reason, recover string                    // recover names one binding or is empty
}
type contractReady struct {                       // enter or tab is set
	scope      draftScope
	enter, tab effect
	toggle     toggle
}
type effect int     // none, send, sendFresh, steer, queueFresh, compactSend, queue,
                    // runGoal, runCompact, openAside, clearNext, openUsage, openFeedback, checkDelivery
type toggle int     // none, keepFullHistory, compactFirst, cancelFresh
type draftScope int // main, note
```

first match wins. typed commands are classified before any mode gate. the fitted address is the final admission gate for a fresh enter or tab. a send already admitted before an editor settlement rechecks the semantic contract and its exact context, not the dimensions of a later frame.

| # | condition | variant |
|---|---|---|
| 1 | child scope | child. enter calls `submitChild`, which the child form names. tab does nothing |
| 2 | `sending`, a provider switch, or a frozen editor transfer | inFlight |
| 3 | a delivery is recorded locally | ready, enter checkDelivery |
| 4 | in main scope an editor conflict, unknown revision, wait revision or claimed pending edit | conflicts and unknown outcomes are blocked, with the verified recovery when available. a known settlement or a send waiting for the editor is inFlight |
| 5 | the page is not current | detached |
| 6 | no text and no files | empty. `next` is rows 7–17 read with command none and no files; blocked reads as none |
| 7 | not a candidate page | blocked |
| 8 | an attachment's stash is unusable | blocked, recover `option+f reattach file` |
| 9 | command aside | ready, enter openAside. blocked by any of the side chat's four refusals |
| 10 | `composerProblem` | blocked |
| 11 | command clear, usage or feedback | ready with clearNext, openUsage or openFeedback. blocked by that command's own refusals |
| 12 | command goal or compact without its capability. fresh context armed without its capability, commands goal and compact exempt | blocked, recover `option+c` for fresh |
| 13 | per key: the mode is verified by `supportsDelivery` | a key that fails has no effect. neither: blocked with the host's reason, direct's before queue's. a pending approval alone gives an empty reason. fresh context uses queue admission even at idle |
| 14 | recalled selection or thread references unusable | blocked |
| 15 | attachments over the provider's limit. per key: the attachments fit the mode | blocked when over the limit or when neither key survives, recover `option+f attachments` |
| 16 | files while the editor has an unsettled delivery | blocked |
| 17 | otherwise | ready |

**enter, when it survives.** command goal: runGoal. command compact: runCompact. an offer not kept: compactSend, toggle keepFullHistory. an offer kept: send, toggle compactFirst. a running turn: queueFresh when fresh is armed, else steer. idle: sendFresh when armed, else send. an armed fresh context sets toggle cancelFresh. **tab** is queue when it survives and either a turn is running or enter is none.

`submit(mode)` becomes a switch on the contract, then request assembly as today. it keeps no refusal the table lists. `sendAfterEdit` is unchanged. `returnCompaction` and `supportsDelivery` read the draft command instead of classifying again; `supportsDelivery` keeps its signature for its other callers. the side chat's refusals move to one function that the contract and the commands-menu entry both call, and `submitSideChat` loses `mode`. option+c in `passages_shortcuts.go` switches on `toggle`.

**words.** the content designer owns the final table. the schema is fixed: `[scope ·] key verb [· key verb]…`, keys bold, words quiet.

| value | default words |
|---|---|
| send, sendFresh, steer, queueFresh, compactSend | `enter send`, `enter send fresh`, `enter steer`, `enter queue fresh turn`, `enter compact and send` |
| runGoal, runCompact, openAside, clearNext, openUsage, openFeedback | `enter run goal command`, `enter compact`, `enter ask aside`, `enter clear for next message`, `enter show usage limits`, `enter send feedback` |
| checkDelivery | `enter check delivery` |
| queue | `tab queue` |
| toggles | `option+c keep full history`, `option+c compact first`, `option+c cancel fresh` |
| empty | `tab use suggestion · esc dismiss`. else `next send compacts first` or `next message starts fresh` with its toggle. else `/ commands` when `slash`, `↑ history` when `history` |
| inFlight | `sending…`, or `next message` for a claimed pending edit |
| blocked | the reason, then the recover binding |
| detached | blank |
| scope | `note ·` leads the row. main has no prefix. child reads `question` |

claude can hold a steer for its next turn. the designer states that in the steer row's words; `if possible` goes.

**compaction answer.** offers come from claude, only while idle. `keepFullHistory` becomes `map[api.ReviewThreadRef]compactionAnswer{item string; keep, chosen bool}`.

- **kept.** a shared keyed answer applies only to its exact item. without one, either the shared answer or the view's own exact-item latch can keep history. when the shared item has advanced beyond the view's offer, keep history.
- **appearance.** after the accepted page and the editor's draft have both been adopted, note if the new offer differs from this view's previous offer. a reconnect and a return both count. the view latches whether a main or note draft holds text or files, including files in a pending transfer. leave a keyed answer for this item alone. an automatic answer for the same item can only move from compact to keep.
- **option+c** records `{item, keep: !kept, chosen: true}`. an explicit keep also sets the local latch. an exact keyed compact overrides that latch without clearing it. if the shared authorization is replaced, the view can still keep a draft that needed protection.

the appearance test reads the page's `ResumeCompaction`, never `returnCompaction`, whose result varies with the draft.

## selection on the page

- **already sent.** the worker's page carries `effort` beside `model` (`_review_controls`, from `qualification_settings`). schedules read the same value. no python changes.
- **wire.** add `Effort string \`json:"effort"\`` to `managedworker.View` beside `Model`, map it beside `Model` in `gateway/review_pages.go`, and add `Effort string \`json:"effort,omitempty"\`` to `api.ReviewPage`. a host that predates this omits it. android and jarvis ignore it. the current-effort list and its picker are a joined cut. an older worker's missing list is unavailable, not an instruction to reconstruct its order.
- **paint.** `fitSelection(sessionselection.New(page.Model, page.Effort), room)` from `layout.go`, unchanged: effort stays whole, the model shortens, then `effort high`, then nothing. spelling is the provider's. four states by member presence, as in the [session list](browser-session-model-effort.md). child scope paints no selection: the recipient is the child.
- **freshness.** as the model's today.

## cursor

- `layoutComposer`'s paint pass tracks the caret's row only. it gains the column and returns the caret cell after scrolling: the three sites that paint a caret today record `(row − top, column)` instead.
- while focus is typing, `paint` returns that cell in `stagePaint.caret` as `tea.Cursor{Position, Color: gold, Shape: tea.CursorBar, Blink: false}`. the frame's conduit at `view.go:419` exists and has no producer.
- delete every painted caret in the composer: the inverse cell, the inverse trailing blank, the placeholder's first letter and the suggestion's leading cell. suggestion text starts at the caret cell. selection keeps inverse.
- parked shows no cursor. the compositor declares `ccolour:cstyle` for ghostty. leaving skid restores the terminal's own cursor.

## model picker

paint, direction and seed change. the picker's state, `refreshModel`, `observeModelResult`, `p`, `r` and esc do not.

- **place.** `bottomPanel` returns nil while the picker is open, keeping the picker's rank: above the waiting and answer panels, below the commands menu. `paintComposer` paints `foot(width)` in place of the address row. `modelPanel` goes.
- **model row.** a strip; gold bold chevrons mark the pick. when it does not fit, start at the pick, as `create_paint.go` does. after claude's model step the row is the applied model alone.
- **effort row.** one bar per offered level. level `i` of `n` takes glyph `⌈8i/n⌉` of `▁▂▃▄▅▆▇█`. bars up to the pick are gold, the rest quiet. the pick's label follows in bold. `was <effort>` sits right while the pick differs from the page. when effort cannot be chosen yet the row says so in quiet words.
- **keys.** up moves one level toward the last offered, down toward the first. both clamp; neither wraps.
- **no reported pick.** all bars stay quiet until the user picks. with no selected level, up starts at the highest offered and down at the lowest.
- **seed.** codex opens on the page's effort when the chosen model offers it. the provider publishes the current model's ordered levels separately, because the settings action omits the already-effective pair from its choices. claude keeps the offer's `Current`. enter applies only a pick that differs from the page.
- **order.** the bars trust the order the provider lists. nothing sorts.

## layout and floor

- stage minimum stays 6 rows by 12 columns. lip from 24 rows. draft rows are at most `max(1, rows/3 − lip − 1 − attachment rows)`. `movePrompt` uses the same constant measure.
- address fit, in order: drop phrases after enter's from the end; shorten the selection through `fitSelection` within `min(32, width/2)` cells; drop the selection; cut enter's phrase with `…`. a dropped tab binding does nothing. at six rows the temporary pasted-file invitation yields to the heading and draft when the picker is open. no contents are discarded.
- plain path: no fill; rail and lip take role pigments. `NO_COLOR`: glyphs and words.
- floor: `shift+enter newline · ctrl+g commands · ctrl+f find · ctrl+↑ messages`, then today's leave hint, rank-dropped from the end. note scope leads with `esc main draft`. other focuses keep today's `footerHint` words. the triage `ctrl+z` prefix and the figure title target stay. if the narrow floor cannot keep both its first complete key and `f2 issues`, keep the key. the issue binding still works. the right slot keeps one reading: `draft kept · n lines` while an answer panel covers the composer.
- the model label and its pointer target, and the use-suggestion target, move to the address row.

## work

one small pr per lane, in this order: 2 and 5 at any time; 1, then 3, then 4, then 6. files are exclusive to a lane except the two call sites named. each lane has an engineer and a content designer. the designer writes the lane's example table before code and signs the frames after.

| lane | engineer's files | designer defines | proves |
|---|---|---|---|
| 1 · contract, commands, answer | `passages_contract.go` (new), `passages_editor.go`, `passages_side_chat.go`, `fresh_context.go`, `return_compaction.go`, `passages_shortcuts.go` (`alt+c` and the side-chat entry), `passage_region.go` (accept site), `session.go` (one field). one call in `footerHint` so the build holds | every variant and scope → exact words; refusal reasons | J1–J3 |
| 2 · selection wire | `internal/managedworker/socket.go`, `internal/gateway/review_pages.go`, `internal/api/review_source.go` | labels per provider: longest ids, each absent part | J4 |
| 3 · paint and cursor | `passages_paint.go`, `ground.go`, `prompt_suggestions.go`, `passages_history_cycle.go` (measure), `view.go` (the `paint` call) | frames at 12, 40, 60, 95, 160 columns and 6, 23, 24, 60 rows on full, plain and `NO_COLOR`; lip strength on a physical panel | J5–J7 |
| 4 · picker | `passages_model.go`, `passages_panel.go`. one call in `paintComposer` | strip and bar examples for 1–6 levels; status words per state | J8 |
| 5 · request row | `passages_activity.go` | request row examples | J9 |
| 6 · integration | the three amended docs, `terminal-passages.md` §3, [footer readings](issues/conversation-footer-readings.md), typed command verbs, evidence, probe removal | — | all, joined |

**deleted in the same cut.** `deliveryHints`; `composerFrame` and its tag; the editor branch of `footerHint`; the model fitting in `keysLine` and `passageKeys.clickable`; the placeholder; painted carets; forge and both half-block lips in the composer; `modelPanel`; the boolean keep map; `submitSideChat`'s `mode`; the three separate `/goal` and `/compact` classifications.

**size.** report added and deleted lines and branches per lane. the fivefold aim applies to decision logic that exists twice today: `deliveryHints`, `submit`'s gates, the frame tag, the footer branch. the whole cut should be net negative in `internal/sessionui`. [size remains a target, not a completion gate](issues/managed-composer-size.md).

## acceptance

red, green, refactor per lane, with dev-server's `scripts/rehearse-worktree` on macbook: real gateway, signed claude and codex, a private pty. a probe reads the outer tmux grid with its styles and the pane's cursor position. write the failing journey first. the journeys are the only tests. none is a unit, table or mock test, and none outlives the cut.

1. **J1 contract.** for send, steer, queue fresh, queue only, a blocked attachment, in flight, detached, note, and each typed command on each provider that has it: read the address row, press the key, match the outcome to the verb. tab on an idle sendable draft makes zero requests. `/btw` opens its side chat while an approval is pending.
2. **J2 answer.** claude. hold a session idle past its compaction window. an empty draft reads `next send compacts first`; its first character reads `enter compact and send`. with text already in the draft the offer reads `enter send · option+c compact first`, and enter sends uncompacted. option+c holds across a page that drops and restores the same offer.
3. **J3 no rewrap.** type three wrapped rows, start a turn from a second client. every draft glyph keeps its cell. only rail, lip and verb change.
4. **J4 selection.** change effort on each signed provider. the address row equals provider truth and the session list after the next page. cover model only and neither.
5. **J5 cursor.** the pane's cursor equals the caret cell after typing, newline, a wrap at the last column, left, history recall, selection, a draft scrolled past its rows and a shown suggestion. it hides while parked. the terminal's style returns after detach. the owner waived the physical ghostty dictation check on 2026-12-08.
6. **J6 frames.** the designer's table at each size and path. compare stripped words. cross 23/24 rows and 109/110/161/162 columns.
7. **J7 floor.** at every width the keys row has no enter or tab verb and no model, and the address row has no floor binding.
8. **J8 picker.** the draft stays visible, over an answer panel too. it opens on the current effort on both providers. up raises and clamps, and the last bar is the provider's highest level. zero actions before enter and on an unchanged pick. claude's two steps, a lost receipt checked by `r`, esc returning the cursor to the same caret.
9. **J9 approval.** one arrives while typing. the row shows `?`. the draft keeps the keys, the cursor and its bytes.
10. **latency.** ten samples each for a typed character, enter, tab, opening the picker, up, left, and a page-driven verb change, in a 2,000-row chat at 200×60. every maximum under 400 ms including probe uncertainty. publish all.
11. **cut.** `scripts/check` on the joined revision. refactor, rerun. keep named evidence outside scratch, reopen and hash it, record fixture teardown separately, then delete the probes and every journey. the evidence and the model are what remain. an adversarial opus review of the joined revision covers focus, dispatch and the answer.

## live evidence

the joined runtime and the previous signed journeys have named macbook evidence in `~/.local/state/dev-server/evidence/skid-managed-composer-resume-20261209/` and `~/.local/state/dev-server/evidence/skid-managed-composer-20261208/`. the new `evidence-index.json` carries all seven arrays of ten timing samples. the first repaired series had a maximum of 96.054 ms from native turn to frame, including capture, against the preceding 1,357.83 ms miss. a separate test held the transcript route for four seconds and checked that a delivery admitted during the hold ran on the same native writer. the composer samples only current controls while visible, about ten times per second. transcript reconciliation stays on its own cadence and only the transcript path acknowledges reading.

the blocked attachment run saved the original 3.5 mb png in the exact editor, reached a real queue-only approval and checked both keys independently. neither sent anything or changed the draft or caret. the seeded `/btw` run reached its exact native fork, sent one child input, answered from inherited history and left the same parent approval pending. stock signed codex 0.171.0 offered feedback, opened the consent screen and canceled with the original draft and caret intact. no feedback was sent. the same stock build executed an explicit `/compact` once and returned the native compaction receipt. see `attachment-3`, `aside-2`, `feedback-2` and `compact-stock-3`.

the earlier `commands-2` and `commands-claude-final` journeys verified `/clear` and `/usage-limits` on both providers. `typed-native-codex-3` and `typed-native-claude-3` witnessed the native goal receipts. `/side` and `/btw` share one parser and dispatch. `contract-extra-1` includes the signed note delivery. the follow-up `compact-claude` and `compact-final` journeys each verified a signed explicit compaction receipt.

post-review checks on `cad5554b` compared the real reader with `2e88c96a`. holding repeated controls reads past their deadline made the old build lose the ready verb in 58 captured frames. the new build lost it in none. releasing an older edit reply after a second client claimed the same draft used to erase the reader's claim and route the next key into the original draft. the repaired reader kept custody and saved that key in the follow-up. the original message still ran on the signed provider. see `timeout-red`, `timeout-green`, `editor-race-red` and `editor-race-green`.

the cut requires worker pages with matching control and editor observations. the two reads share the same exact writer check, and an edit receipt can update the current draft only in its own writer visit. pre-cut workers must be drained and reopened on the new package. nothing was rolled out by these rehearsals.

the final `b4166e89` rehearsal passed all seventy ordinary timing samples. the maximum was 125.983 ms from native turn to frame, and the held-transcript case took 44.952 ms. each of the eleven queue presses had its own exact native receipt. `check-cut`, `review-cut` and `latency-approved` name the final checks. the independent opus review found no further concrete regression in the last cut.

[size](issues/managed-composer-size.md) remains a non-blocking target. [recovery after a first side-chat input that definitely did not send](issues/side-chat-first-input-recovery.md) and [cli send preflight during a slow archive read](issues/managed-send-preflight-history.md) are separate follow-ups.

## formal check

[model](models/ComposerContract.tla) · [config](models/ComposerContract.cfg). tlc `2026.12.06` (tla2tools `v1.8.0`) exhausted **743,808 distinct states** at depth 21 with two offers and found no violation on macbook. `Consent` says enter compacts only under an offer current when this draft began, or chosen by key. `Choice` says an answer given by key holds for that offer until another appears. `Honest` and `Painted` tie dispatch to the contract of an unchanged frame. `Shape` assigns each effect its own admissible state. `OneFlight` prevents a second delivery while one is outstanding.

| config | change | breaks | states to failure |
|---|---|---|---|
| `ComposerContractNoLatch` | an appearing offer records nothing | `Consent` | type, then an offer appears |
| `ComposerContractSeen` | only the first sight of an offer records | `Consent` | 5: offer on an empty draft, withdrawn, type, same offer returns |
| `ComposerContractAppear` | every appearance records, ignoring a keyed answer | `Choice` | 5: offer, option+c, withdrawn, same offer returns |
| `ComposerContractLegacyTab` | tab dispatches as today | `Honest` | 4: type, paint, tab queues though the frame named no tab |
| `ComposerContractFreshDirect` | idle fresh context checks direct admission | `Shape` | arm fresh on a direct-only page and type |

from `docs/models` run `java -cp tla2tools.jar tlc2.TLC -config ComposerContract.cfg ComposerContract.tla`.

the model abstracts typing during a delivery, note and child scopes, attachments, typed commands and the picker. real bytes, cursor placement, provider truth and timing are live obligations.

[two-view model](models/ComposerCompactionViews.tla) · [config](models/ComposerCompactionViews.cfg). tlc exhausted **5,568 states** at depth 15 on macbook. [shared answer alone](models/ComposerCompactionViewsSharedOnly.cfg) violates `Consent`. [no local latch for a keyed keep](models/ComposerCompactionViewsLostKey.cfg) violates `KeyedKeep`. a second view can advance and then restore an item while the first still holds the original draft. the view retains one exact item, with no history of offers.

[live projection model](models/ComposerProjection.tla) · [config](models/ComposerProjection.cfg). tlc exhausted **4,319,318 states** at depth 21 on macbook. `ExactAuthority` pins a usable reply to the writer and the current reader fence. `NoRewind` orders control samples independently of the archive. `EditorOrder`, `EditorFloor` and `EditorCustody` protect the newest editor observation, including a claim made without a draft revision change. five weaker configurations provide counterexamples. the model checks bounded ordering rules, not execution time.

[settlement model](models/ComposerSettlement.tla) · [config](models/ComposerSettlement.cfg). tlc exhausted **46 states** at depth 9 on macbook. [retaining intent on conflict](models/ComposerSettlementRetainIntent.cfg) violates `FreshConsent` in five states. enter authorizes a send, the editor conflicts, and reapplying the draft releases an old send without enter. the conflict drops the intent, not the draft.

## changes accepted

the owner accepted each on 2026-12-08.

- idle tab no longer queues a directly sendable draft. the hint never offered it.
- tab does only what the row names: queue, or take a suggestion. today it also does enter's work on a recorded delivery, on `/clear`, `/usage-limits` and feedback drafts and in the child question, and prints a refusal on `/side`.
- enter during an editor conflict is inert. today it is unnamed and dispatches.
- enter on an empty draft, and enter during a send, print no refusal.
- each typed command reads as its own verb.
- an offer on an empty draft is announced before the first character.
- codex: enter on an unchanged pick applies nothing. today it re-applies.

## costs accepted

- the recipient is not at the caret. the heading names it in every mode.
- the address row can trail an out-of-band settings change, exactly as the model label does today.
- the page and the session list read effort through two worker paths. J4 checks they agree at rest.
- the answer is decided when the page is accepted. a key typed in the same frame as an appearing offer can begin a draft under a verb not yet painted. the verb is on screen from that frame on.
- a begun draft sends the full history under an offer the person never answered: a larger turn, nothing lost. this includes a draft begun under `enter compact and send` when a reconnect drops and restores the offer: the verb becomes `enter send`.
- two views of one conversation share a keyed answer. a view can keep automatically if another view has moved the shared answer on. this may retain extra history, but cannot compact a begun draft.
- a detached or unsettled editor does not let option+c change an armed fresh context. the key returns when the composer can name the change again.
- skid overrides the terminal's cursor shape and colour while the composer has the keys. other text fields keep a painted caret. see [painted carets](issues/painted-carets.md).
- the open picker takes two more rows from the transcript.
- a narrow address can drop tab. widen the pane to use it when enter takes the available room. the same fit decides what tab can do.
- a foreground composer reads pages on the existing 100 ms active cadence, including when the transcript is scrolled. this trades extra reads for faster verb feedback. background readers retain the existing cadence.
- after the cut nothing guards the contract's seventeen rows against regression but review and the model. the model covers the answer and the single projection, not the rows.
- a provider that lists efforts out of order inverts the bars. J8 is the gate; the fix would belong to that provider's adapter.

## non-goals

delivery protocol and receipts. any binding but enter, tab and option+c in the composer. the child question form. the picker's [state encoding](issues/model-picker-states.md). the transcript, the browser list and native terminals. android. context, token and access readings. the provider handoff flow. shared picker mechanics with the new-session form. cut-corner glyphs. production rollout.
