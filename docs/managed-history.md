# the managed history

design for the desktop chat's transcript, based on `cf61d3a8`. the history is a ledger: every record a provider sends becomes a typed row, and the reader folds rows where the worker used to drop them. it amends the projection paragraph of [terminal passages](terminal-passages.md#source-and-jump), the transcript clauses of [design language §17](design-language.md#managed-conversation) and the message-focus keys of [managed terminal controls](managed-terminal-controls.md). the [composer design](managed-composer.md) owns every row from the live step down. the [qualification record](managed-history-qualification.md) tracks what has been implemented and what has been proved.

**owner decisions (2026-12-08).** the history shows everything codex, claude and agy expose. each item's details start collapsed. the owner's words and the agent's are told apart at a glance. the passages rule that excludes hidden reasoning, system prompts and undisplayed fields no longer limits display; it still limits transfer and export. the agy worker records its rows in skid's [app history](../managed/src/skid_managed/_app_history.py), as codex and claude do. the passages rule against fetching omitted data from files or raw logs stands; an exception approved earlier that day for agy's `steps` table is struck. prompts stay on raise; an approval earlier that day to move them to forge is withdrawn, since the composer design keeps forge to the active tab and the new-session fold. a time the worker observed may stand where a provider gives none, and a time nobody observed is drawn as unknown. the native tui stays as a backup while the managed one is perfected.

## target

a live turn:

```text
  › good. now thread the same clock through the breaker and push.    you · 14:07

  ▾ codex · working 1m 37s                      think 1 · edit 1 · ask 1 · run 2
      think  the breaker reads time.Now in trip and again in allow            6s
    ▾ edit   internal/retry/breaker.go                                     +2 −1
          45      - c.openedAt = time.Now()
               46 + c.openedAt = c.clock()
    ▸ ask    explorer · check the half-open timer on the fake clock  working 41s
    ▾ run    go test ./internal/... -count=1                         running 12s
        === RUN   TestBreakerHalfOpen
    ? run    git push -u origin fix/retry-budget-clock                 needs you
                                 (live step, requests, queued, draft: composer)
```

reading a settled turn at depth 3, cursor on the failed command:

```text
  › ok. the budget drifts after the laptop sleeps: tokens refill…    you · 14:02

  ▾ codex · 4m 12s · 11 steps                                             +23 −6
    ▾ think  the refill multiplies the whole gap. clamp before the multiply   9s
        Budget.refill computes elapsed × rate and only then applies max.
      plan   inject a clock, clamp the refill, then prove it              0 of 3
    ▸ read   internal/retry/budget.go                                   20 lines
▌   ▾ run    go test ./internal/retry -run TestBudgetRefillAfte…   exit 1 · 0.4s
        go test ./internal/retry -run TestBudgetRefillAfterSuspend -count=1
        --- FAIL: TestBudgetRefillAfterSuspend (0.00s)
            budget_clock_test.go:17: refill ignored the cap until after the
            multiply; elapsed=1h0m0s rate=2.000000 max=20
        FAIL    ledger/internal/retry   0.006s
    ▸ web    go time.Now monotonic clock suspend linux                 4 results
    ▸ ask    explorer · audit every caller of Budget.Take             done · 48s
      allow  write outside the sandbox: internal/retry/    you · session · 14:03
    ▸ edit   2 files · budget.go, budget_clock_test.go                    +23 −6
      sys    hook PostToolUse · gofmt                                 ok · 120ms
    ▸ run    go test ./internal/retry -count=1                         ok · 0.4s

    What was wrong

    Budget.refill multiplied the whole elapsed interval by the rate.

    gpt-6.2-sol · high · 48,211 in · 2,190 out · 31% context · 14:02–14:06
```

the outline, depth 1:

```text
   6 › where does the retry budget get its clock?                    you · 13:58
       ▸ codex · 14s · 2 steps        ▬                               no changes
   7 › ok. the budget drifts after the laptop sleeps: tokens…        you · 14:02
▌      ▸ codex · 4m 12s · 11 steps    ▬▬▬▬▬▬▬▬▬▬▬▬▬▬▬▬▬▬▬▬▬▬▬▬▬           +23 −6
   8 › good. now thread the same clock through the breaker and…      you · 14:07
       ▸ codex · working 1m 37s       ▬▬▬▬▬▬▬▬▬▬                     ? needs you
```

colour frames from the real painter and from a mock on the same fixture conversation are in `~/.local/state/dev-server/evidence/skid-history-ledger-design-20261208/`. the mock's figures are invented.

| column | content |
|---|---|
| 0 | the cursor's lip: gold `▌` while the history has the keys, else blank |
| sign | `▸` closed, `▾` open, `?` a request waiting on the owner, blank when a row has nothing to open |
| verb | six cells, from the list below |
| object | one line. cut with `…` when it does not fit; the open row then leads with it whole |
| figure | right-aligned, two cells from the edge |

a body sits four cells in from its heading. rows of one turn have no blank rows between them. prose keeps its 100-cell measure; headings, bodies and figures use the same measure, so a figure never sits a screen away from its verb.

## rules

1. **total.** every record a provider sends becomes a row, joins a named row, or appears on the exclusion list with a reason. a kind the worker does not know becomes `other` and carries its record. nothing is dropped in silence.
2. **hiding is folding.** the worker withholds nothing to tidy the view. the reader removes nothing. a closed fold states what it holds.
3. **one grammar.** a row is sign, verb, object, figure. the verbs are one closed list, used alike by rows, tallies and filters. no client reads a provider's item name to draw a row.
4. **every row closes.** a row that began ends done, failed, declined, stopped or unknown.
5. **showing is not sending.** export and transfer each carry an allowlist of verbs. a row this design adds to the display joins neither.
6. **geometry holds.** one left edge per depth. opening or closing a row keeps the cursor's row where it was. the transcript never moves the composer.
7. **colour is scarce.** ember marks a failure or a request. frost marks work running now. moss marks additions. gold marks the owner's hand, as a line. the rest is ink, quiet and faint.
8. **unknown is drawn as unknown.** no invented time, exit or count. an absent figure is blank.
9. **words carry everything.** every frame reads correctly through `ansi.Strip`.

## concepts and owners

| concept | meaning | owner |
|---|---|---|
| row | one typed record of the conversation: a prompt, a reply or a step | `managed/src/skid_managed/_review_steps.py`, extended. the three adapters emit through it |
| exclusion list | provider record kinds that produce no row, each with its reason | the same module, one table |
| durable rows | what a reopened conversation reads | `_app_history.py`: `messages`, and `details` for raw. agy begins writing it |
| travel | which verbs export and transfer carry | `_portable_handoff.py`, which already allows by kind, and the code behind `skid history`, unread |
| fold, depth, cursor | what the reader has open and where it stands | `internal/sessionui/passage_entries.go`, `passage_region.go` |
| inspector | the opened form of one row | `internal/sessionui`, replacing the detail takeover in `paintRows` |
| live zone | live step, requests, queued rows, draft, foot, keys | [composer design](managed-composer.md) |

## the row

`api.ReviewStep` grows these members. `ProgressKind`, `Warning`, `IsNativeEdit` and `progressRoot` go, and provider events stop arriving as `pane-output`.

| member | meaning |
|---|---|
| id | the provider's identity for the record. where it has none, the worker derives one from turn, kind and ordinal, the same live and on reopen |
| verb | one of the list below |
| object | one line of plain text: what the verb acted on |
| state | running, done, failed, declined, stopped, unknown |
| figure | the outcome as typed values: an exit, added and removed lines, a count with its unit, a position in a plan |
| actor | who acted: the owner and device, another named author, the agent or its child, the harness |
| at, took | times, each marked provider or observed. absent when nobody saw it |
| parts | named byte extents of the item's projected text: input, output, diff. citations bind to them as today |
| raw | key of the provider's own record in the detail store, fetched on inspect |

| verb | record | object | figure | open at rest |
|---|---|---|---|---|
| think | a reasoning summary or thought | its first sentence | time | no |
| plan | a plan or todo update | the step now current | `2 of 3` | no |
| read, search | a file read or search | path or query | lines, matches | no |
| run | a command | the command line | exit, time | while running, last 3 lines. when failed, last 5 lines counted as lines |
| edit, write | a file change | path, or a count and names | added, removed | while its turn is live |
| web, fetch | a web search or fetch | query or address | results, status | no |
| call | an mcp or dynamic tool | `server.tool` and its leading argument | results, time | when failed |
| ask | work given to a child agent | child and task | state, time | no. enter opens the child's own ledger |
| see | an image viewed or made | its name | size | no |
| allow, deny, answer | a settled request | what was asked | who, scope, time | no |
| sys | the harness: compaction, hook, retry, reroute, usage, mode, goal, warning, provider error | the event in words | its own | when failed |
| other | a kind the worker does not know | the provider's name for it | none | no. raw holds the record |

a prompt and a reply are rows without a verb. a pending request is its own step row with sign `?` and figure `needs you`; settling it adds the decision row. a delta that a completed record replaces joins that record's row. the exclusion list starts empty and each entry is argued when the corpus first meets the kind. codex's realtime audio and sdp deltas are the expected first entries.

## voices

| voice | mark | text | right |
|---|---|---|---|
| the owner | gold bold `›` on raise | bold ink | `you · phone · 14:07`. the device when recorded |
| another author: jarvis, a parent agent, the scheduler, a resume | quiet `›` on raise | ink | its name and the time |
| the agent's reply | a header row: sign, bold name, time, then the tally | ink prose beneath | changed lines |
| the agent's work | the step table | quiet, bodies faint, thought italic | the figure |
| the harness | `sys` rows | faint | the figure |

the header is the turn's fold. its tally counts rows by the same verbs, `think 3 · read 4 · run 2`, so the past-tense table in `passage_entries.go` goes. the model appears in a header only when it differs from the previous reply's. one faint line under a reply at depths 3 and 4 gives model, effort, tokens, context share and the turn's start and end. authorship is expected from the app history's `authored` and `prompt_sources` tables, whose contents are unread.

## depths

| depth | shows | at rest for |
|---|---|---|
| 1 · outline | one row per prompt, one per reply | — |
| 2 · talk | prompts and replies. work sits behind each header | settled turns |
| 3 · work | one row per step | the live turn |
| 4 · all | bodies open to their previews | — |

at every depth a failed row, a running row and a pending request stay visible. `1`–`4` set every turn. space on a header sets one.

## keys in message focus

`ctrl+↑` enters, as today. the cursor is a row. plain arrows no longer move by character; shift starts a text selection inside the cursor's row, as passages require.

| key | effect |
|---|---|
| `↑` `↓` | previous and next row |
| `space` | fold or unfold the row |
| `enter` | open the row in full. on `ask`, the child's ledger |
| `i` | the inspector |
| `1`–`4` | depth |
| `]f` `[f`, `]u` `[u` | next and previous failure; next and previous prompt |
| `y`, `q` | copy the row; quote it into the draft |
| `esc` | back to the draft |

the designer checks each binding against the passage gestures before code.

## inspector

one surface for `i` on any row and for `option+i` on a pending request. it sits beside the transcript from 140 columns. below that it takes the stage and esc returns to the same row.

| section | content |
|---|---|
| input | the whole command or the arguments, as words and `name value` lines |
| output | every line, paged |
| facts | state, exit, time, directory, sandbox, child, the provider's kind and id |
| raw | the provider's record as sent. this is rule 1 made visible |

a pending request adds its choices as keys, each with its scope in plain words. no json and no uuid appear outside raw. `tab` moves between sections and `y` copies one.

## time

`took` comes from the provider where it gives one: codex for commands, tools and turns, claude from journal timestamps. otherwise the worker's clock supplies it while the row is live. a reopened row nobody timed has none. the outline's strip draws time to scale, coloured by verb: faint think, quiet read and search, moss edit, ink run, ember failed, gold for time a request waited on the owner. unknown time is a quiet dotted run.

## what each provider gains

| provider | today | gains |
|---|---|---|
| agy | reply text. nothing on reopen | think, plan, every tool verb, request detail, sys, durable rows |
| claude | the block kinds it names; edits and images from results | server tool results, structured results with exit and child cost, sys for retries, hooks and compaction, usage on reopen |
| codex | all 19 item kinds; harness events as pane prints | typed plan, usage, diff, error, warning, hook and goal rows; hook prompts; reroutes; directory and time |
| all | — | decision rows, raw on every row, `other` for the unknown |

evidence is in [history totality](issues/history-totality.md).

## seams with the composer design

- **zone.** this design ends at the last transcript row. it deletes the half-block lips around prompts; the composer design deletes its own.
- **request.** the composer's request row points. the ledger's step row carries `?` and `needs you`. `option+i` opens the inspector on that row. one request, one identity, three places.
- **live row.** it repeats the ledger's running row whenever that row is on screen. the composer design keeps it and this design accepts the repeat.
- **files.** composer lanes 3 and 5 and slice 2 here edit `passages_paint.go`, `ground.go` and `passages_activity.go`; the composer lands first. composer lane 2 and slice 1 here both edit the worker adapters and `review_source.go`; lane 2 is small and lands first.

## work

| slice | files | proves |
|---|---|---|
| 1 · total rows | `_review_steps.py`, the three `_worker_*.py`, `_claude_history.py`, `_app_history.py`, `internal/api/review_source.go`, `internal/managedworker` | a recorded stream per provider, holding every record kind its pinned version declares, projects with none absent. an unknown kind becomes `other`. export and handoff carry the records they carried before |
| 2 · grammar | `passage_entries.go`, `passage_region.go`, the transcript half of `passages_paint.go` | the designer's frames at 80, 120 and 180 columns on full, plain and `NO_COLOR`. toggling any row keeps the cursor's row. the five [paint findings](managed-history-qualification.md#verified-checks) are gone |
| 3 · depths and inspector | `internal/sessionui` | each depth on a turn with a failure, a request, a child and a compaction. raw equals the provider's record byte for byte |
| 4 · outline and time | `internal/sessionui`, the adapters' clocks | strip lengths match recorded times. unknown is drawn as unknown |
| 5 · android | the android reader | the same rows decode. an unknown verb draws as its own word |

slice 1 can ship alone: afaict today's reader prints any verb it is given. journeys run through dev-server's `scripts/rehearse-worktree` on macbook with signed providers, with named and hashed evidence outside scratch. the product test is the owner's: the backup tui is no longer opened to learn what a turn did.

**deleted in the same cuts.** provider events as `pane-output`. `ProgressKind`, `Warning`, `IsNativeEdit`, `progressRoot`. the past-tense tally table. the underline cursor. the half-block lips around prompts. the spacer row before each step. every provider-named branch in `internal/sessionui`.

## costs accepted

- depth 4 on a long turn is long. the outline and `]f` answer it.
- each provider's projection version rises once. a citation saved under the old version fails verification, as passages already require.
- raw records take disk in the detail store. its bound is unread and slice 1 sets one.
- plain arrows stop moving by character in message focus.
- agy turns run outside skid stay a labelled gap.
- the live row repeats the running row.

## non-goals

the composer and the live zone. the other full-stage takeovers in `paintRows`. delivery and receipts. native terminals. new provider capabilities. android layout beyond decoding rows.
