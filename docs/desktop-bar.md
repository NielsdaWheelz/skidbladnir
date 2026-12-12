# the bar

status: desktop contract, 2026-12-10. the integrated candidate is in qualification. nothing has released. historical code references are to `main` at `2b141af9`. keep §10 and §11 through final verification and test cleanup. the rest supersedes conflicting clauses in `desktop-status-bar.md`, `desktop-window-notices.md`, `session-shortcuts.md`, `session-launch-shortcuts.md`, `desktop-frame.md` and `design-language.md` §17.

## 1. problem

- `N`, `c` and `ctrl+] n/c` take the whole window. `visitLaunchView` (`visit_launch.go:324`, from `d2913e7a`) parks the stage and zooms the browser over it.
- close lends the raw tty to a full-screen review (`close_review.go:77`, from `10d1b13d`). no spec asked for either takeover.
- skid asks questions in three dialects:
  - list folds (`fold.go`)
  - status-row `[y/n]` (`status.go:30`)
  - chat pages and panels (`passages_paint.go:152-268`, `passages_panel.go`)
- the dialects disagree on everything: five caret glyphs, ten words for escape, titles on rows 0, 1 and 2. stash asks `[enter/n]` but shows `enter restore` (`passages_stash.go:682`).
- no layer owns interaction. every surface reimplements filtering, focus, painting and the grant. three ranking functions exist (`rankChoices`, `containsWords`, `parentCandidate`).

## 2. decisions

**owner decisions** (this conversation, 2026-12-09 and 12-10). change them only with the owner.

| id | decision |
|---|---|
| O1 | places take the stage. questions live in the bar. nothing covers the frame. |
| O2 | create drops the initial-message editor. attachments at birth, model fan-out and base branch go with it. |
| O3 | close drops the raw-tty review and its typeahead drain. the painted-frame check is the only grant. |
| O4 | the bar is the three bottom rows. one `ask` component with choice and text slots. enter performs the named verb from any slot, esc cancels, no y/n anywhere, `ctrl+` spelling. forge, raise and ember are the materials. success is quiet. interrupt asks nothing. close always asks. |
| O5 | direct native `skid enter` keeps only `ctrl+] d`. `ctrl+] x/n/c` are cut there. |
| O6 | the chat's surfaces are in scope, as the last cuts. |
| O7 | irreversible effects ask; reversible ones don't. no undo machinery, so stash delete asks. |
| O8 | one release, at the end. |
| O9 | three bar rows are reserved wherever a stage is shown. narrow sessions lose a row. |
| O10 | new-thread defaults move to a defaults place. editing one line asks in the bar. |
| O11 | worktree list and remove survive as a worktrees place. multi-repo new worktree survives. layout approval and attachments at birth leave the desktop. |
| O12 | `ctrl+] n` means `N`. |
| O13 | close evidence comes from host inventory. each host marks a terminal's foreground program precisely. |
| O14 | phone comes after. |
| O15 | close sends one keyed request: `single`, `leaf` or verified `group` (`3e17aeb2`, `docs/session-close.md`). the bar adds a scope pick only when the subject has live children. members and evidence come from inventory; there is no preview. (12-10) |
| O16 | agent history `R` stays a list view. only its folds die: actions and filters become which-key, deletes and discard become confirms, the saved preview becomes a page. (12-10) |
| O17 | close pins only provider binaries: a foreground is a possible conversation only when its executable is a provider. closing the pane closes anything else. host fix, cut 4. (12-10) |
| O18 | the bar's browser cuts (0–10) land before `desktop-polish.md`, then `approvals-and-reader-focus.md`; the chat cuts (11–13) land last, on their text core and reader focus. (12-10) |
| O19 | the foreground rename reaches android and jarvis. merge the jarvis companion during cut 16's release window and deploy both together. (12-10) |
| O20 | compile and unit tests may run in offline docker on the desktop; journeys and rehearsals run on `macbook`. each cut merges once its journeys, review and CI pass. (12-10) |

**agent defaults.** revisable; challenge them on the merits. decisions claimed by other docs are not constraints.

| id | default |
|---|---|
| D1 | the grant follows one window-global, monotone version of the painted bar (§4.5). an enter read before the paint is ignored rather than queued, and the caption says `enter ignored · not yet shown`. |
| D2 | there are two slot kinds. `pick` is a closed set. `text` is open, with optional suggestions. paths and groups are text with suggestions. |
| D3 | browser places are a third stage tenant, `page`. opening one retires the live visit, exactly as navigating away does. esc visits whatever was shown, if it still exists. |
| D4 | the terminal diff stays a tmux popup, sized to the stage rect (approved 12-09). a page tenant could replace it later; out of scope here. |
| D5 | esc on create discards. recall restores machine, profile, interface and directory. the draft is parked only while the worktrees place is open. |
| D6 | claude workspace trust becomes a `trust` slot. inspection runs as soon as profile, directory and dirs settle. the slot appears before enter. until inspection answers, enter is refused with `checking trust`. |
| D7 | the shell and agent launch receipts become one. a key that is still eligible and unobserved, or reserved, is driven by re-putting its sealed request under the same key. |
| D8 | the stage dims while the bar holds the keys (inactive-pane ink). that is the honest signal of where input goes. |
| D9 | input history, stash, output actions, conversation reference and pull requests are places. their effects ask in the bar. |
| D10 | unsolicited offers (the `f4 relaunch · f5 stay` issue) stay notices. a question opens only from a key the user pressed. |
| D11 | the CLI's prompts (`skid close` asks for `yes`) are out of scope. |
| D12 | every enter the browser reads arms the latch. while it is armed, enters are ignored. any other key disarms it, and so does 750 ms without an enter. tmux's `csi-u` keys carry no event types, so `IsRepeat` never fires in `%0` (`compositor.conf:4-5`). the latch assumes the keyboard's delay before its first autorepeat is under 750 ms (x11's default is 660 ms). `BarSlowRepeatWeak` shows what fails if it isn't. |
| D13 | "focus" means the outer client's focus (`State.Focused`, `@skid_focus`). bubble tea's pane focus events don't count: every `select-pane` fires them. |
| D14 | on a text slot, ↑ and ↓ cycle its suggestions into the text, ranked by the text as last typed. cycling past the last suggestion restores that text. enter always performs; it never accepts a suggestion. |
| D15 | an empty rename means the automatic title. |
| D16 | `p` on a session whose move is in flight asks `stop moving A under B?` while it prepares, and `finish moving A under B?` when it awaits reconcile. plain tone: both are reversible. |
| D17 | the lost-draft machinery dies in cut 2. a vanished subject ends the question with a receipt, `A is gone`. "details" in §4.8 is the saved preview. |
| D18 | a click on the stage while asking hands the keys to the guest, and the question cancels: the keys left the bar (§4.6). one custody rule. |
| D19 | the enter latch lives in the model, not the question. it gates every enter-family key (enter, shift+enter) at the list and in the bar, and outlives the question it retires. |
| D20 | while asking, the browser computes the three bar lines at the end of each Update and View paints them. ember lips are deferred to cut 4. the counter also covers the f2 inspector until cut 10. |
| D21 | a group close that leaves verified family links alone gets a receipt: an invisible effect (§8 rule 6). |
| D22 | the browser half of the conversation lifecycle menu moves in cut 10, with agent history's other folds. |
| D23 | the new-thread defaults write has no compare-and-set. cut 9 records it as an issue rather than changing the wire. |

## 3. concepts

- **place**: something you look at or work in. the stage holds one tenant at a time: `terminal`, `chat` or `page`.
- **question**: what skid needs before acting. one at a time, always in the bar.
- **bar**: the window's three bottom rows. the browser pane owns them in every layout.
- **slot**: one value in a question, either `pick` or `text`.
- **grant**: whether an enter may perform.
- **receipt**: one status line for an effect the user cannot see.
- **origin**: where the keys return when a question ends: `list`, `stage` or `chat`.
- **provider question**: an agent's approval or `?` panel. it belongs to the agent, not skid. it stays in the transcript and must stay answerable.

## 4. target behaviour

### 4.1 geometry

- rows counted from the bottom: keys at h−1, caption at h−2, status at h−3.
- this holds in the table (<110), rail (110–161) and wide (162+) layouts, with or without a stage, and in standalone managed `skid enter`.
- the stage ends at h−4 and its size is fixed for a given window size.
- the minimum window height is 4. below it skid paints only `enlarge`. `q` quits unless a browser write or a quota redemption is in flight. before o18 polish, `ctrl+c` also quits. from polish onward, only the bare list can arm a second `ctrl+c` to quit. skid drops other key presses, pastes and mouse events.
- direct native `skid enter` has no bar. the guest owns the tty.
- while idle, every layout shows the same three rows, including a table with a stage and standalone mode.
  - status: notices, by today's priority.
  - caption: the selected row's caption when the list is visible, otherwise the shown session's caption (`tableCaption`).
  - keys: hints.

### 4.2 anatomy

while asking:

```
▌new ‹✻ work› · native  on desktop  in ~/src/skidbladnir  group skid
     ‹✻ work›  ⬡ work  terminal  ✦ personal                                  1/4
 enter new  tab next  ←→ choose  esc cancel
```

```
▌close ‹atlas and 2 under it›
 atlas working · beta waiting on you · gamma running cargo on hetzner
 enter close  ←→ choose  esc cancel
```

- **status row**: `▌`, then the verb, the subject, and the slots in sentence order. a sentence with no slots ends in `?`.
- **caption row** shows the first of these that applies:
  1. the refusal, right after a refused enter.
  2. the focused slot's options. the strip starts under the slot and shifts left to fit. the current option is shown as `‹ ›`. a count `n/m` sits at the right edge while filtered.
  3. evidence.
  4. nothing.
- **keys row**: `enter VERB` first, then `tab next` (only with more than one slot), then `←→ choose` (only on a pick), then `esc cancel` last.

cut 2 supersedes three paint details in `cut2.md`.

- `barClip` clips hints from the right, so `esc cancel` is clipped first (below about 34 columns on the parent pick). esc still cancels.
- evidence paints as one ink span, including separators and labels.
- the parent pick paints `‹—›` while checking and before a choice is made.

### 4.3 material

- the lip in column 0 of the status row is a gold `▌` while the bar holds the keys.
- status and caption rows use the `forge` fill for `new`, `resume` and `restore`, and `raise` for everything else.
- the verb is gold bold. destructive verbs (close, delete, remove, discard) are ember bold. `stop moving` and `finish moving` are plain (D16).
- destructive close marks the affected drawn rows with ember lips. scope changes repaint those lips with the sentence.
- slot values are ink and prepositions quiet. the focused value is bold inside gold `‹ ›`. typed text is bold.
- one mark per job:
  - before desktop polish, `▏` is the caret. from o18 polish onward, a focused text field has one real steady terminal bar cursor, not a printed glyph. the golden checks the cursor cell and shape separately from the text and material rows.
  - `›` is the cursor in places.
  - `esc cancel` is the escape word in questions, `esc back` in places.

### 4.4 keys

| key | while asking |
|---|---|
| enter | performs the verb from any slot (§4.5). when refused, it focuses the refusing slot and the caption says why. |
| esc, ctrl+c | cancel. nothing is sent. |
| tab, shift+tab | move to the next or previous slot. hidden slots appear in sentence order. |
| ←, → | on a pick, the previous or next option. on text, move the caret. |
| printable | on a pick, filters (ranked by `choice.go`). on text, inserts. |
| backspace, ctrl+w, ctrl+u | delete a character, a word, or all. |
| f2, or a left click anywhere in `%0` | cancels the question, then acts as usual. |
| ↑, ↓ | on a text slot, cycle its suggestions (D14). |
| a click on the stage | the guest gets it and the keys follow, so the question cancels (D18). |

the cut 2 strip keeps the selected option in view. a left click on a suggestion ends the question silently and sends nothing. this supersedes the caption-click rule in the cut 2 design note (`cut2.md:143`).

every other key does nothing.

`a` (row actions) and `ctrl+]` are prefixes, not questions. after one, the keys row lists the continuations, for example `a then  r restart  k kill  esc`. the next key acts, and any key that isn't a continuation cancels.

[the bounded prefix model](models/BrowserPrefix.tla) exhausted 26 states with tlc `ee917f6`. the retarget weakening violates `NoPrefixRetarget`, and the replay weakening violates `NoUnknownReplay`. the literal witness deliberately violates `NeverLiteral` by delivering a doubled native `ctrl+]` as one literal prefix byte. this checks ownership and consumption, not terminal timing.

### 4.5 grant

this is `docs/models/Bar.tla`. enter performs only if all five hold:

1. the bar holds the keys, the outer client has focus (D13), and the rail is not moving.
2. the latch was disarmed before this press. every enter the browser reads arms the latch (D12). pastes never produce enter.
3. the last frame written whole to the tty when the enter was read carries the current version. `paneOutput.Write` records `statusFrame` after a whole write. the tty reader stamps each read with that value before decoding or queueing events. a split key keeps the stamp of its first byte. update also checks the latest written version, but cannot borrow a paint that followed the read. the version rules:
   - there is one window-global counter, and it is never reset.
   - while asking, each Update settles the three lines. View paints those lines. a change to the facts, fit or lines bumps the counter. close includes affected drawn rows and the warning in this check. bumping in View would be wrong: two Updates between Views would let a changed question be granted against a frame of its old text.
   - the frame marker (`paneFrameTitle` + `n<version>`) is emitted on every frame while asking.
4. the verb, subject with its counts, slot labels and values (including all typed text), and a confirmation's evidence at its designed degradation level (§8) must be wholly visible for enter to perform, or enter refuses with `widen to VERB`.
5. the owner's refusal is empty.

**when a check fails:**
- 1 fails: the press is ignored.
- 2 fails: the press is ignored silently. this is the held stream.
- 3 fails: the caption says `enter ignored · not yet shown` until the next key. this covers both an early enter and a stale one.
- 4 or 5 fails: the refusal shows.

the bar retires in the same update that dispatches the effect.

### 4.6 lifecycle

- a question opens only when the bar is empty.
- it ends on any of these:
  - enter performs
  - esc
  - the window loses focus
  - the keys leave the bar
  - the subject vanishes (status shows `atlas is gone`)
  - a place opens
  - f2
- after a perform:
  - the status row shows the pending line (`closing atlas…`) after 150 ms.
  - a visible effect needs no receipt. an invisible one gets a receipt for 1.5 s.
  - a failure stays until the next command.
- a rejected write reports in status. a reply does not reopen a question (§6.3).
- a parent read carries its `*question` and lands only while that question is open. it seeds the current parent only if the filter and selection are empty. if the read retires the question, it arms the enter latch. a write completes its own status operation after the question retires.
- an unconfirmed move says `moving X unconfirmed · press p to check`, superseding `cut2.md:196`. `p` asks the hub for an active grant and may open a fresh pick if the previous move has settled.
- after a perform, the browser keeps the keys. the owner moves them when the effect settles:
  - close: the list, at the successor.
  - create: the new session, whose opening drops early input (`pane_opening.go:295-303`).
- cancel returns keys only to a still-live origin. close also marks its still-live origin after a refusal, blur or subject loss (§6.3). esc ends any enter hold.
- a visit can retire mid-question: the window is too small (`compositor.conf:49`), the pane dies, the session closes itself, or a page opens.
- `m.parked` holds at most one question, and only create uses it, while the worktrees place is open (§6.5). a question asked inside that place uses `m.bar` as usual.
- raw pane selection changes where the terminal delivers bytes, not whether the bar still owns its question. while the stage is physically selected it cannot grant an enter. a real stage mouse press revokes the question even if the rail is selected again before the browser sees the compositor state. the same rule holds when outer focus is lost and quickly regained. the [bounded focus model](models/BarFocus.tla) separates those events from the painted-frame version.

### 4.7 keys across panes

this applies to `ctrl+] x`, `ctrl+] n` and `ctrl+] c` from a native stage.

1. the stage reports the suffix and holds its input. this already exists.
2. the browser binds the subject, calls `Keys(visit, false)` (no zoom), and replies `NavTakeClose` for an admitted close. both happen in one closure under `rail.moving`, as `moveKeys` does today (`pane_input.go:407-416`). then it opens the question.
3. close returns keys only on cancel or under §6.3’s return rule. create keeps its current launch handoff until cut 7.

two things must hold:

- **order**: replying before moving the keys leaks typed bytes to the guest (`BarReplyFirstWeak`).
- **discard**: `NavTakeClose` releases earlier held guest keys and discards the close suffix’s remaining input. a refusal uses `NavResume`, preserving earlier holds while discarding that suffix. stage close and launch drops use the stage-side drain, through the stage-side drain (`terminalclient/navigation.go:237-244` → `parkStroke(pending, false)` → `stage.park` → `ReviewInput.Park` → `drainTTY`). any other `NavResume` replays the tail to the guest. that stage-side drain survives the cut. only the browser half of the park protocol dies (§6.6). the `BarReplayTailWeak` config shows the leak.

the stage stays placed, keeps its size, and gets no SIGWINCH.

**standalone managed `skid enter`**: the origin is the chat. `ctrl+] n/c` performs into `directNext`, which loops into the new session (`visit_launch.go:404`, moved). close ends the process (`hideReader`, `tea.Quit`).

**a held enter cannot spill.** after a perform, the keys stay in the browser, which honours the latch (§4.6, D12). so a held confirming enter reaches neither the list nor the guest it came from (`NoSpill`, `BarReturnOnPerformWeak`).

### 4.8 places

- **browser places**: help `?`, issues `f2`, usage `U`, the saved preview, defaults `D`, and worktrees (`ctrl+t` from create's directory slot). agent history `R` stays a list view (O16).
- each one is a `page` tenant:
  - it retires the live visit, exactly as navigating away does.
  - it paints in the stage rect, which is the whole body below 110 columns.
  - esc visits whatever was shown before, if it still exists. otherwise the list.
- **the page frame**, shared with every chat place:
  - row 2 is the title (bold) and a count (`3 of 12`).
  - the body starts at row 4.
  - `›` marks the cursor.
  - scrolling clamps.
  - one keys line, written to the window's keys row.
- **terminal diff**: `display-popup` with `-x -y -w -h` taken from the stage rect.

## 5. surface map

copy is illustrative. each feature's designer finalises it (§8).

**browser**

| trigger | becomes | example |
|---|---|---|
| `N`, `ctrl+] n` | question `new` | `new ‹✻ work› · native  on desktop  in ~/src/x  group skid` |
| `n` | `new`, profile terminal, directory `~` | `new ‹terminal›  on desktop  in ~` |
| `c`, `ctrl+] c` | `new`, seeded from the exact row (its setup, not its lineage) | |
| enter on a saved row | `resume` or `restore` | `resume 'fix sync' · ‹native›  on desktop` |
| `x`, `ctrl+] x` | `close` | `close ‹atlas and 2 under it›` |
| `s` | interrupt, no question | receipt `interrupt sent` |
| `r` / `g` / `p` | one slot each | `rename atlas to ‹atlas›` · `move atlas to group ‹skid›` · `move atlas under ‹beta›` |
| cancelling a parent change | confirm | `stop moving atlas under beta?` |
| quota grant, worktree removal, deleting a conversation, deleting an archive, bulk delete, discarding a recovery slot | confirm, with specific evidence | `delete 'fix sync'?` · `14 turns · last 3d ago` |
| restore archived | no question | |
| `a`, `ctrl+]` | which-key | |
| `?` `f2` `U` `D` | places | |
| `R` | saved rows in the list. the preview alone is a place | |

**chat**

| surface | becomes |
|---|---|
| commands menu (`ctrl+g`, `/`) | `run ‹command›`, then a text slot when the command takes arguments |
| model picker | `use ‹model› at ‹effort›` |
| switch provider | `switch to ‹profile›` |
| edit from here | `rewind to here ‹chat only›` |
| lifecycle (`ctrl+l`) | a pick of the verb, plus a wake-time text slot. delete is its own confirm |
| attachments | add: `attach ‹file› ‹path›`. managing them is a place |
| find, export, feedback | `find ‹text›` · `export to ‹path›` · `send feedback ‹…›` |
| save a proposed plan | `save plan path ‹…›`, with the exact workspace and overwrite warning. the workspace owner rejects a superseded plan. |
| workspace reference | `add ‹path›` |
| diff base, quote | `compare with ‹ref›` · `quote 7 lines of x.go ‹note›` |
| action form with a skid `Operation` | in the bar. provider forms stay |
| waiting for you | `open ‹request›` |
| child form | create's slots, with the verb `ask` |
| listener stop, stash delete, cross-workspace restore | confirms, with the command, address or from/to as evidence |
| running an output action | `run in terminal?`. the full command is visible in the place above |
| a new shell from the terminal drawer | `new shell?` with the exact host and workspace. the ordinary launch journal seals the source. |
| places | details, plan, figure, ledger, tasks/tools/queue, input history, conversation reference, pull requests (watch and link ask), pull comments, stash, drawer, listeners, project actions, diff, linked file, attachment preview |

## 6. architecture

### 6.1 owners

| module | owns | files |
|---|---|---|
| compositor | the stage rect, the three rows, key custody between panes, diff popup geometry | `compositor/{client,launch}.go`, `compositor.conf` |
| bar | question state, slot editing, ranking, painting, grant, keys while asking, which-key | `sessionui/bar.go` (new), `sessionui/choice.go` (new; absorbs `field_selection.go`, `rankChoices`, `containsWords`, `groupSelection`, `parentCandidate`), `status.go`, `status_sources.go`, `keys.go` |
| askers | one operation's domain rules: subject, options, evidence, refusal, perform | close: `lifecycle_close.go`, `branch.go`. create: `create.go`, `create_form.go`. rename and group: `metadata.go`. parent: `parent.go`. chat: their `passages_*` owners |
| page frame | title, body, scroll, keys for every place | `sessionui/place.go` (new) |
| launch receipt | durable custody of one launch key, and recovery | `sessionui/launch_receipt.go` (replaces both `create_shell.go` and `create_background.go`), `fleetclient/lifecycle.go` |
| foreground | the precise foreground program of a terminal pane | `sessions/{manager,types,attachment,control}.go`, `tmux/inventory.go`, `api/api.go`, `gateway/{sessions,lifecycle_visit}.go`, `lifecycle/current.go`, `fleetclient/{response,current}.go`, the phone's `Sessions.kt`, `LifecycleCurrent.kt` and `ProductModel.kt`. the `ActiveProcessFailed` rename also reaches `agentcontrol/{enrich,observation}.go`, `gateway/{checkout_action,checkout_observation,worktree_handoff}.go` and `sessionui/lifecycle_close.go`. delete `fleetclient.Session.WithoutClosedTargets`. each row has one binding, so a close receipt drops the row. |

construction runs one way, with no cycles: launchers (`rail`, `enter`) → `model` → {bar, places} → askers → `fleetclient` → gateway. an asker is a constructor. it captures its client and bound subject when it builds the question, and receives the current `world` as an argument. askers depend on `model` only through `perform`, which is shell code in the same package.

**functional core**, pure over the question and the `world`: the bar reducer, ranking, painting, and each question's `check` and slot `options`.

**imperative shell**:
- `perform`, which may update the model's own bookkeeping (pending, `m.closing`) and returns the effect.
- async fetches: trust inspection, directory search, the parent read.
- compositor calls.

### 6.2 types

cut 2 has one optional `*slot` per question. its `check` projects the bound subject, options, evidence and refusal from the current model. its `perform` sends the checked effect. a pick retains the option's identity. a text slot retains the last typed filter while cycling suggestions.

a destructive question specifies its tone, and its facts include affected drawn rows. cut 2 has no slot list or focus index. multi-slot focus belongs with the first asker that needs it.

the remaining migrations are planned as follows.

- `m.bar *question` replaces several things:
  - `fold.kind` for questions
  - every `statusQuestion` producer
  - `closeInput` and `parkClose`
  - the roughly eight owner flags that `leaveStatusQuestion` resets
- `m.parked *question` holds at most create's draft.
- `world` generalises `createWorld` (`create_form.go:107`). `m.world()` builds it once per Update: peers, rows, the view's group, recall, retained authority. nothing writes to it.
- askers are constructors with one `Update` arm each, for their async reply:
  - `newClose(m, target)`
  - `newCreate(m, seed)`
  - `newRename(m, row)`
  - `newGroup(m, row)`
  - `newParent(m, row)`
  - one per confirm.
- the version bump falls out of the painted text (§4.5).

### 6.3 close

`x` on the list, or `ctrl+] x` in a native stage, chat, live drawer or managed direct visit, binds an exact target and store incarnation. the browser mints one operation key. a request or task row belongs to its session. a pane's own row names that pane, never its siblings. direct native enter keeps only `ctrl+] d`.

- the subject's family prediction is the closure of its inventory links, using both the parent's child list and the child's parent link. matching revisions at both answering ends verify a link. a link or observation that cannot be verified is unknown, not proof of membership or absence. pending slots retain their place. the question ends on an observed member addition or removal, or when the exact subject changes.
- a terminal family opens on `close ‹atlas only›`. left and right step between it and `‹atlas and 2 under it›`, with `about` when joins are uncertain. a managed family has no only option. a managed row without reported membership and without a known child refuses before asking. a single pane never picks.
- evidence names members when it fits, otherwise counts `working`, `needs input`, `running`, `unknown` and remote hosts. one-member evidence needs no label for the named subject. the caption is one ink run. a codex member, uncertain evidence or any family close requires `codex may stop unrelated programs` on the keys row. the sentence, evidence, warning and affected drawn rows all participate in the paint grant. if any required part cannot fit, enter refuses `widen to close`.
- the painted family is a prediction, not a count bound or a consent fence. `single` closes the exact terminal, `leaf` the exact managed leaf, and `group` the members the host can seal at the one keyed put. there is no preview. an already published inventory change stops the question; a change still in transit can produce a different sealed set. the receipt reports added and omitted predicted members when the sealed plan supplies their identities. otherwise verified success is quiet.
- the browser holds the keys through the first receipt. a visible success leaves the list at the first surviving successor, or predecessor. a refusal never reopens from a reply. `needs_confirmation` and an unverifiable leaf request a fresh inventory read, and block another attempt at the same root until the same lane accepts a read issued after the refusal.
- escape or ctrl+c returns to a still-live chord origin. on subject loss, blur or refused close, the next non-enter is spent returning the keys to a live origin. enter is dropped. `ctrl+] x` can reopen on that exact origin without routing through list actions. a native prefix holds its own state, including dropping enter. clicking a pane changes custody immediately.
- operation keys, `WithoutCancel`, `f3`, unresolved close issues, persisted receipts and native visit retirement survive. a relaunch observes the original key and its sealed plan and keeps the original prediction, never resends. the cli close contract is unchanged.

### 6.4 foreground

- `Foreground string` holds the program in the foreground of a terminal pane when that program is not the pane's interactive shell, and is empty when the shell is at its prompt. hard cut: no `ActiveCommand` remains, on the host, the desktop or the phone. raw-pane `Command` (tmux's `pane_current_command`) is a separate concept and stays.
- it lives on the unit a close member names. a member's target is one pane (`OwnedBinding` or `ImportedBinding`), while every pane of a session shares one display. owned panes carry both fields on `api.RawPane`. imported panes carry them on `api.Session`. `fleetclient.Session` projects both fields from the exact bound pane.
- terminal-profile panes are nested. the outer `pane_pid` is the `terminal-own` anchor, and the shell is `owner.ShellPID` (`rawForeground`, `sessions/manager.go`).
- the inventory sample (`ObserveCurrentNative`) reads the foreground group leader `fg` of each owned pane and of the active pane in each tmux session without owned panes. `process.ObserveForeground(root)` reads the kernel on darwin and linux. root is `owner.ShellPID` for an owned pane and the pane root for an imported one. the active pane reuses the sample its row's agent came from.
- owned and imported panes read `ForegroundUnknown` when no group leader can be sampled. a readable sample reads idle when `fg.PID == root` and its image base name is in the shell set. each settings snapshot reads the base names in `/etc/shells` once and adds the configured shell's resolved base name. a missing or unreadable file leaves only the configured shell, so other shells conservatively read busy. the comparison drops linux's ` (deleted)` suffix from the sampled image. on darwin, unlinking a running shell's image can make its foreground read unknown until relaunch.
- a direct open requires readable foreground and root samples in the same session and on the same tty, with no remote connection. a recognized native codex or claude foreground qualifies directly. otherwise the pane qualifies only if the root passes `process.InteractiveShellProcess` and no agent (agy or a managed worker) holds the foreground.
- an observed root on an unowned pane's tty can refresh an already-active imported row for the same `pid.start` birth. when that pane no longer qualifies for direct open, the observation is update-only. it publishes `open.kind = "direct"` with the same birth-root target and clears `agent` and `connection`. the row keeps its surface identity and only the published evidence changes. the gateway checks open eligibility as before.
- recognized provider binaries read `claude`, `codex` or `agy`. other programs read the executable's base name, which may differ by host (`python3 x.py` reads `python3.12` on linux).
- the display classifier adds no bracket. a foreground that changes mid-sample can show the previous program in that sample. a forked child before exec, or a subshell leading a pipeline (`{ a; b } | less`), reads as the shell's name. both are busy.
- known unknown: `sudo vim` on linux, whose setuid leader the host cannot read, and `cat f | less` once `cat` exits. a program exiting mid-sample can also read unknown.
- known false idle includes a root that execs any program whose name is listed in `/etc/shells` (`exec zsh x.sh`, or `screen` or `tmux` where the distribution lists them), and an interactive shell running builtins (`wait`, `read`, or a builtin loop). under `current/2`, a new client reading an old host sees no foreground field and reads idle until that host upgrades. all hosts upgrade together at the release. a stopped job (`vim` after ctrl-z) or background job (`make &`) leaves the shell holding the foreground group at its prompt.
- the host publishes foreground as unknown for an active imported binding absent from the sample, including when the sample or its reconcile fails. the rest of its display, including `Open`, stays as published. owned bindings keep their previous display when inventory fails. detached owned bindings receive no further samples. cut 4 reads `Detached` members as unknown.
- the gateway re-samples every 2 s (`lifecycle_visit.go:208`). tmux's `pane-program-status` fires only when a codex status report changes or retires. ordinary foreground changes wait up to one tick plus sample and watch latency. see [foreground event and linux verification](issues/desktop-bar-foreground-event.md).

### 6.5 create

| slot | kind | default | derives from |
|---|---|---|---|
| profile | pick, includes `terminal` | recall, else the first valid | machine |
| interface | pick `managed`/`native`; hidden for terminal | recall, else managed | profile |
| machine | pick | recall, else the default machine | — |
| directory | text; suggests recall, live cwds, search, `scratch`, `new worktree` | per-machine recall, else the most-used live cwd, else `~` | machine, profile (placement) |
| group | text; suggests observed groups | the commonest group in the directory, else the view's group | directory |
| parent | pick of live sessions; hidden | none | machine |
| name | text; hidden | empty | — |
| dirs | text list of absolute paths; hidden. labelled `repos` when the directory is `new worktree` | empty | profile, interface (managed codex and claude only) |
| trust | pick `yes`/`no`. it appears once inspection, run when profile, directory and dirs settle, says approval is needed (D6). evidence: the roots, and the account or launch scope | — | profile, directory, dirs |

- the directory is a union: `path | scratch | newWorktree`.
- dependencies flow one way: machine → profile → interface → placement; directory → group. a change re-derives its dependents unless they are `set`.
- availability and validation are the asker's `refusal`, in this order:
  1. availability
  2. machine handle
  3. placement
  4. dirs absolute, distinct, same account
  5. parent still live
  6. host capabilities unchanged
  7. store incarnation
  8. trust
- `ctrl+t` on the directory slot parks the draft and opens the worktrees place. enter there sets the directory and restores the draft. `x` there asks `remove worktree ‹x›?`.
- an untrusted plain claude layout shows its exact future working directory
  before approval. the approval id names the path. the host separately
  binds one executor to that id. after consent the signed native grant
  briefly provisions only an empty directory and removes it again. the
  allocator rechecks the reviewed source, members and exact native grant
  before any checkout or project command. a lost grant reply only observes
  the original decision.
- **launch receipt**. one flat `launch-receipts/<key.ID>.json` holds the key, host, enrollment, sealed request bytes, optional child placement and display echo (name, cwd, group, machine label). its existence means the desktop holds custody.
  - mint the admission id and bind both host incarnations before sealing a parented shell or agent command. sync the receipt directory's entry in its parent. each `privatefile.WriteFile` syncs the file, renames it, then syncs the directory. only then may the first put proceed.
  - on startup and every refresh tick, scan for receipts and recover every outstanding key. `N` opens a new draft. enter on a pending launch checks its original key. background receipts report by session and machine name. read capabilities for the pinned enrollment **before** getting the key. a row under an older incarnation is still readable.
  - scans use the directory lock to clean abandoned temporary files and to see each published receipt only after its writer has locked it. a receipt is driven only by the process holding its file lock, which a crash releases. a failed save returns the draft for editing and reports any cleanup failure. scans retry unreadable or malformed receipts. they report a path once, again if it turns out to be malformed, and forget the report when the file is claimed or gone.
  - adopt an opened target, or the existing target of a writer-in-use refusal. settle ended, refused and canceled rows. try to settle an applicable parent reservation against the destination's final disposition. definitive parent rejection leaves that disposition intact. an unconfirmed parent reply keeps custody. only the foreground submission has an attach grant.
  - if the key is unobserved after observing a store rotation, report `host was restored`. otherwise re-put an unobserved or reserved key. before every placed put, reserve the same admission on the parent. a canceled or retired reservation refuses the launch. a definitive reservation error checks the destination key before settling. if the parent left the roster or changed enrollment, recheck the destination. preserve a final decision and keep custody on an inconclusive error. an unobserved key on the first submission returns the editable draft to the parent field. a successful non-final read or definitive destination error otherwise ends custody with `outcome unknown`. send the sealed bytes exactly.
  - a put's `LifecycleConflict` or `InvalidRequest` requires one further capabilities read and get. settle a final row, reject an absent key, and keep a reserved row for a later check. a dispatching, unresolved or partial row, or a transport failure, keeps custody.
  - `ErrLaunchOwner` is the host's `OperationNotOwned` on either a put or a get. abandon with `outcome unknown` if the destination returns it, changes enrollment, or leaves the roster. parent errors confer no evidence about the owner of the destination key.
  - retire the file on adoption, refusal or abandonment. a failed removal reports once, keeps the file locked, and retries cleanup on the next scan without driving the launch again.
  - the host fingerprints its normalized re-encoding of the decoded command. client sealing prevents client-side drift. a host encoder change can still strand a reservation. [host fingerprint issue](issues/launch-fingerprint-reencoding.md)
  - the upgrade requires each desktop owner to settle old journal entries before switching binaries. [upgrade procedure](install.md#update)

### 6.6 compositor

- `FOOTER_ROWS` becomes 3. `@skid_caption` is deleted. `@skid_stage_rows` becomes `h − 3`.
- delete the browser half of the park protocol: `ParkStage`, `State.Zoomed`, the `NavParkClose` and `NavParkDraft` verdicts, and the `NavParked`, `NavParkUncertain` and `NavParkEarlyConfirm` acks.
  - cut 4 removes the close arms.
  - cut 7 removes the rest. `visit_launch.go:86,107` uses them until then.
- the stage-side drain behind `NavResume` stays (§4.7).
- `CheckoutDiff` places the popup on `State().Stage` (cut 1).

## 7. state machines

| machine | model | action |
|---|---|---|
| question, grant, key custody | `Bar.tla` (new) | checked; results below |
| chord route | `PaneRoute.tla` | amend: name the resume-with-discard verdict for close, fresh and clone strokes, and its invariant `SuffixTailDiscarded` |
| frame | `DesktopFrame.tla` | amend: drop the close covering and `CloseOwnsWindow`; tenants become terminal, chat and page; asking keeps the stage shown and its size |
| reader surface | `ReaderSurface.tla` | one logical input recipient, exact return, old hits and reads inert even when the same place reopens |
| reader question | `ReaderAsk.tla` | tenant Enter can open a bar without handing its held suffix to that question or a successor |
| create form | `NewSessionForm.tla` | amend: the slot set, the directory union, `set` stickiness, the trust slot |
| submission | `NewSessionSubmission.tla` | shrink to one launch per enter |
| launch receipt | `LaunchReceipt.tla` | `KeyBound`, `SealedRePut`, `Once`, `Custody`, `RetiredSettled`, `CanceledHonoured`, `LostParentPreservesFinal`; progress `Settles` and recovery witness below |
| notices | `WindowNotice.tla` | amend: a question outranks row notices; close emits no receipt |
| retired | `VisitShortcut*`, `VisitLaunch` | delete together with their code |
| close key return and the native click boundary | `CloseKeys*` | no held enter spills, and blur cannot transfer pending custody |
| host close | `SessionClose*` | unchanged |
| predicted and sealed close scope | `CloseScope*` | host membership owns effects, and a changed seal gets a receipt |

**`LaunchReceipt.tla`**, checked on 2026-12-10 with TLC 2026.12.06.053005 (`ee917f6`), four workers, and `MaxLoss = MaxCrash = 1`. progress assumes fair recovery attempts and eventual host resolution of an unresolved row. an absent row after a definite put rejection assumes the rejection also excludes delayed copies of those bytes. the witness violation reaches an adopted birth by re-put.

the model abstracts the parent edge. every placed put requires the same admission to be reserved or already linked on the parent. the client treats `BranchChanged` from a canceled, retired or historical reservation as terminal without reading the destination again. successful settlement and definitive parent rejection preserve a final destination decision. a gateway `LifecyclePending` preserves a placed `opened` row with a target because the destination host reconciles opened and ended births, while the client keeps custody for other rows. progress assumes retries eventually receive an answer that permits settlement when parent registration is required.

the model assumes the client can present a valid result. the client keeps the receipt if the returned placement differs from the seal, if the target fails `acceptsTarget` (including the exact native open witness for codex resume), or if adoption needs a host inventory row that has yet to appear.

from the repository root, set `tla_jar` to the absolute path to `tla2tools.jar` and run the strong config with four workers.

```sh
model_dir=$(mktemp -d)
cp docs/models/LaunchReceipt.tla docs/models/LaunchReceipt*.cfg "$model_dir/"
timeout 900 docker run --rm --network none --user "$(id -u):$(id -g)" \
  -v "$tla_jar:/t.jar:ro" -v "$model_dir:/m" -w /m eclipse-temurin:21-jre \
  java -XX:+UseParallelGC -cp /t.jar tlc2.TLC -workers 4 -deadlock \
  -metadir /tmp/tlcmeta -config LaunchReceipt.cfg LaunchReceipt.tla </dev/null
```

| config | result |
|---|---|
| `LaunchReceipt.cfg` | no error, 15,686 distinct states |
| `LaunchReceiptCapsAfterGet.cfg` | `RetiredSettled` violated |
| `LaunchReceiptDiscardFinal.cfg` | `LostParentPreservesFinal` violated |
| `LaunchReceiptForgetTombstone.cfg` | `CanceledHonoured` violated |
| `LaunchReceiptFreshKey.cfg` | `Once` violated |
| `LaunchReceiptKeepRefused.cfg` | `Settles` violated |
| `LaunchReceiptNoRePut.cfg` | `Settles` violated |
| `LaunchReceiptOnlyUnobserved.cfg` | `Settles` violated |
| `LaunchReceiptPutBeforeSync.cfg` | `Custody` violated |
| `LaunchReceiptReseal.cfg` | `KeyBound` violated |
| `LaunchReceiptResealBytes.cfg` | `SealedRePut` violated |
| `LaunchReceiptSettleUnobserved.cfg` | `RetiredSettled` violated |
| `LaunchReceiptTrustPrepared.cfg` | `RetiredSettled` violated |
| `LaunchReceiptWitness.cfg` | `NoRecoveredBirth` violated |

**`Bar.tla`**, checked on 2026-12-10 with TLC 2026.12.06 (docker `eclipse-temurin:21-jre`, `-deadlock` because the counters are bounded), `MaxQ = 2`, `MaxVer = 5`, `MaxEdits = 2`.

the model's state:
- **ghosts** `qid`, `edits` and `holding` record what the user sees and does.
- **code state** `ver`, `written`, the frame retained with a waiting enter, and `latch`. `ReadEnter` and `Enter` are separate: typing, a fact change or a paint can intervene.
- **environment assumption**: the delay before the first autorepeat is shorter than the quiet interval. it appears as the guard on `Quiet`, and `BarSlowRepeatWeak` drops it.

| config | result |
|---|---|
| `Bar.cfg` | no error, 30,840 distinct states |
| `BarDispatchGrantWeak` | `AffirmSeen` violated |
| `BarStaleGrantWeak` | `AffirmSeen` violated |
| `BarRenderGrantWeak` | `AffirmSeen` violated |
| `BarResetVersionWeak` | `AffirmSeen` violated |
| `BarIgnoredEnterWeak` | `FreshOnly` violated |
| `BarNoLatchWeak` | `FreshOnly` violated |
| `BarSlowRepeatWeak` | `FreshOnly` violated |
| `BarLateRetireWeak` | `AtMostOnce` violated |
| `BarReturnOnPerformWeak` | `NoSpill` violated |
| `BarReplyFirstWeak` | `NoLeak` violated |
| `BarReplayTailWeak` | `NoLeak` violated |
| `BarDeadOriginWeak` | `KeysLive` violated |
| `BarWitness` | `NoStagePerform` violated |
| `BarBesideWitness` | `NoBesidePerform` violated |

`KeysOwned` holds in the strong model.

**not modelled**: that the stage is never parked or resized. nothing in the design touches the stage while asking. the SIGWINCH journey checks it.

the strong run used one worker, with `docs/models` mounted at `/models` and the tlc jar at `/t.jar` in the container. the weak and witness runs used the same command with their own config. worker scheduling can change the reported counterexample length.

```sh
java -XX:+UseParallelGC -cp /t.jar tlc2.TLC -workers 1 -deadlock -metadir /tmp/tlcmeta -config /models/Bar.cfg /models/Bar.tla
```

**by construction**, checked in review rather than by a model:
- one question at a time: `m.bar` is a single pointer, and opening requires it to be nil.
- the subject is bound: askers capture the exact target and incarnation.
- the enter label equals the verb: one `verb` field feeds both.
- stale async replies are fenced by the exact request and the reader's custody incarnation. returning to a cached reader does not revive a discontinued ask.
- the 400 ms limit is measured (§10.2).

**`ReaderSurface.tla`** refines reader custody without multiplying it by the window or pending-rank models. the reader retains its home focus while an overlay owns input. a file returns to its diff, and other pages return to that same home. a switch, resize or changed picker choice fences the painted hit. reopening at identical coordinates cannot revive it. a read is tied to its exact reader and overlay, not the screen dimensions. only the focused editable field accepts paste.

tlc `ee917f6` checked 2,964,912 distinct strong states. the click, reply, paste and return weakenings violate `FreshClick`, `FreshRead`, `OnePasteOwner` and `ExactReturn`, respectively. the witness reaches a picker with both a valid click and a valid read. the finite model abstracts pressed row identity, not actual pointer bytes or timing. its named manifest is `skid-bar-reader-surface-model-ee917f6/evidence.sha256`, sha256 `3875a3e705e8d73e76a78a70d3c21d3aeffacb16453cbfc81ffd9df876025e87`.

**`ReaderAsk.tla`** checks the narrow reader refinement of `Bar`. opening by enter arms the existing latch. a change of reader closes its question without forwarding an already read key. the performed choice must match the evidence actually visible when the tty read the key. tlc `ee917f6` checked 3,330 strong states. the late-frame and hidden-evidence configs violate `PaintedEvidence`, the unarmed opener violates `NoHeldEffect`, and the retarget config violates `ExactReader`. the witness reaches a real effect in the model. the named manifest is `skid-bar-reader-ask-model-ee917f6/evidence.sha256`, sha256 `72f9e1157592d3b14fb6f63a4adc58835bb8f25b8177b2a59eb78664646b14be`.

**`ChildFileSeal.tla`** separates the prepared text from each file's independently durable prefix. the host publishes each seal only after its exact bytes are durable. birth needs all ordered parts. revocation precedes unlink. tlc `ee917f6` checked 20 strong states. checksum, early birth and unlink-first controls fail their named invariants. the witness reaches a sealed birth.

**`ChildFirstInput.tla`** follows the same painted manifest from the home reservation through one born writer to native dispatch. a different writer cannot inherit the action. an older worker cannot accept the request as text-only. an unobserved reply does not authorize another dispatch. retirement removes staging without revoking the native file owner. tlc `ee917f6` checked 58 strong states. the paint, retarget, older-worker and retry variants respectively violate `PaintedManifest`, `ExactWriter`, `NoDowngrade`, and `OneDispatch`. the witness reaches retirement. these models abstract content hashes, filesystem operations and native receipt observation. they do not prove native file access or the latency of the desktop.

**`ChildRestage.tla`** begins after a home turn exists but its destination spool is absent or incomplete. an explicit keyed birth refusal offers recovery. the bar must paint the offer before consent. then the client checks the original home, stores, absent claims and exact cache, the destination fences staging against new claims, and continuation rechecks the original turn. tlc `ee917f6` checked 192 strong states. observation-only, early-enter, stale-check, late-claim and changed-home controls violate their named invariants. the witness reaches continuation. this abstracts the exact identity comparisons, the spool's page seals and native input into the other models and live checks.

**`PlainTrust.tla`** separates painted consent, the claimed native grant,
temporary empty directory, observation, executor binding, layout and open.
tlc `5a47802` exhausted 221 strong states. early and ancestor grants violate
`NativeConsent`. stale shape or enrollment violates `HookScope`. a second
write or executor violates `Once`. the witness reaches an opened layout.
manifest `skid-bar15-plain-trust-model-5a47802/evidence.sha256`, sha256
`09de0c59d235f056dc908d6921ecbc55e7a27cd73e2e2ef5415a26be1efa3f38`.

[`ArchiveDeleteBinding.tla`](models/ArchiveDeleteBinding.tla) models a
painted native root, a confirmation and host dispatch while the app id
stays fixed across a rebind. the strong check exhausted 11 states. removing
the exact-root comparison dispatches to the replacement. the witness
still reaches a delete of the confirmed root.
reopened `skid-bar-archive-binding-model.bIs4wznk/evidence.sha256`, sha256
`2fec4d2b449506ece41c66a3c10a5cd40493714e97c973371f0a6268f05279b6`.

the earlier cumulative check of the bar, close owner, desktop text,
focus, request and status models passed 24 strong configs. all 108 weak and
witness configs violated their named condition. reopened index
`skid-bar-models-audit-534def9f-ee917f6/evidence.sha256`, sha256
`888457cfef2d80f5166a643aed01b1ad4cb0897c12bc862f5a246b5ff7154311`.

## 8. content

every feature gets a designer agent before its green step. the features are: close, create, rename/group/parent, the confirms, defaults, worktrees, each chat question group, and the place frame. the designer writes:

- the copy table: sentence, evidence, refusals, receipts, keys.
- golden frames at 80×24, 120×40 and 170×36. acceptance compares these against live captures.

good content:

1. verb first. the enter label repeats the verb exactly.
2. a sentence a person would say. literal, lowercase. it names the exact subject, plus the host when that isn't local.
3. at 80 columns the common case fits. enter requires the whole focused value to fit. paths elide in the middle.
4. evidence only when it would change the decision, and specific about who, what and where. absent when nothing applies. `unknown` when a host can't be reached. never a constant warning. each confirm defines its degradation levels, for example names, then counts. the grant requires one level to paint whole (§4.5).
5. a refusal says what would fix it: `mac-mini is offline · pick another machine`.
6. receipts only for invisible effects, three words at most plus the subject.
7. never: y/n, "are you sure", `!`, title case, "please".
8. one verb per act, everywhere: new, resume, restore, close, rename, move, finish, delete, remove, stop, discard, trust, run, use, switch, attach, find, export, open.

## 9. hard cut

- **deleted**:
  - `fold.go`, all of it: fold kinds, `foldLines`, `composeInline`, `composeFoot`, `capacity`, `foldRoom`, the lost fold.
  - `statusQuestion` with its `[y/n]`, `yes`, `bodyFits` and `consequence`.
  - `leaveStatusQuestion`.
  - `close_review.go`. status retains only a private progress formatter.
  - the y grant of `review_input.go`: `explicitPress`, `earlyY`, the question counters, `WorkYHandled`, `EarlyConfirmation`, `ErrEarlyConfirm`. `Park`, `drainTTY` and framing stay.
  - the browser half of the park protocol (§6.6).
  - `visit_launch.go`, except the native setup sample and launch-key helpers that `pane_opening.go` uses.
  - `create_prompt.go`, `create_defaults.go`, `create_worktrees.go`, `create_layout_commands.go`, `captureInitialWindow`.
  - `keyHintRows`.
  - `paintModalFooter` and the 15 inline `stage()` blocks.
  - in direct native: the close and draft arms (`terminalclient/navigation.go:149-160`, `agentcli/lifecycle.go:46-173`, `RunNativeLaunch`).
  - the `closed N sessions` receipt.
  - `ActiveCommand`.
- **consolidated**:
  - three rankers and three acceptance paths become `choice.go`.
  - two receipt journals become `launch_receipt.go`.
  - the account and availability reasons become create's asker.
  - the three copies of the managed-profile filter become one.
  - the child form takes create's slots.
- **dead now** (delete in the first PR that touches the file):
  - `showInteraction`, `hasWorkEdits`, `editorStatus`, `detailLabel`, `inspectInteraction`, `fieldBoundary`, `xOf`.
  - the double `statusCanConfirm` on `s`.
  - the `y` clause of the disarm guard (`keys.go:111`). the enter and shift+enter clauses stay: they guard vanished rows.
  - `foldRoom`'s confirm arm.
- **bugs that die with the cut**, each covered by a journey:
  - list-row `x` beside a live native stage paints the close question below `%1`, without changing the stage rectangle.
  - chat paste lands in the hidden composer under promptEdit, lifecycle or switch.
  - workspace trust `y` is ungated in three places, and parent-cancel enter in one (`lifecycle_parent.go:232`).

## 10. plan

### 10.1 cuts

each cut is one PR to `main`, small, and net negative in lines except cut 0. nothing releases until cut 16.

| # | cut | owner files | deletes | needs |
|---|---|---|---|---|
| 0 | `harness`: the journey harness and the fixture gateway, outside the repo (§10.2) | evidence dir | — | — |
| 1 | `bar-rows`: three rows always; diff popup on the stage rect | compositor, `layout.go`, `rail.go` | `@skid_caption`, footer branches | 0 |
| 2 | `bar`: component, `choice.go`, the global version, the latch; rename, group, parent, parent-cancel, interrupt (`close_status.go:114`), quota (`:144`) | bar, `metadata.go`, `parent.go`, `lifecycle_parent.go`, `close_status.go`, `usage_quota.go` | the metadata, parent and confirm folds; those `statusQuestion` producers | 1 |
| 3 | `foreground`: host field | host files of §6.1 | `ActiveCommand` | 0 |
| 4 | `close` in the bar: list, stage chord, chat and drawer chords, managed direct. direct native keeps `d`; its `x`, `n` and `c` go. the provider-binary pin (O17) | `branch.go`, `lifecycle_close.go`, `close_review.go`, `pane_input.go`, `terminalclient/*`, `agentcli/lifecycle.go`, `sessions/lifecycle_close.go`, compositor | raw review, the y grant, the close arms of the browser park, `closed N` | 2, 3 |
| 5 | `create-trim`: drop the prompt, attachments, fan-out, base, layout approval, window capture. adds `docs/issues/layout-approval-desktop.md` and `docs/issues/attachments-at-birth.md` | `create_*` | `create_prompt.go`, `create_layout_commands.go` | 0 |
| 6 | `launch-receipt` + `LaunchReceipt.tla` | `launch_receipt.go`, `fleetclient/lifecycle.go` | `create_background.go`, `create_shell.go` | 5 |
| 7 | `create` in the bar: `N n c`, `ctrl+] n/c`, saved resume, trust slot. until then the full-window launch draft keeps its two-row footer (`visitLaunchView`) | `create*.go`, `workspace_trust.go`, `browser_saved_open.go`, `pane_input.go`, compositor | `visit_launch.go`, `create_paint.go`, the draft fold, the rest of the browser park | 2, 4, 6 |
| 8 | worktrees place | `place.go`, `create.go`, `close_status.go` | `create_worktrees.go`, the worktree-removal `statusQuestion` (`close_status.go:125`) | 7 |
| 9 | defaults place (`D`) | `place.go`, new `defaults.go` | `create_defaults.go` | 7 |
| 10 | browser places and which-key: `? f2 U`, the saved preview, `a`, `ctrl+]`. agent history's folds (O16): its confirms (native history delete, `close_status.go:131`; bulk delete, `:133`; saved actions and the discard recovery slot, `browser_saved_actions.go`) and the browser half of the lifecycle menu (D22) | `place.go`, `keys.go`, `view.go`, `close_status.go`, `browser_saved_actions.go`, `browser_saved_open.go`, `conversation_lifecycle.go` | `fold.go`, `leaveStatusQuestion` | 4, 8, 9 |
| 11 | chat page frame. the full-window chat diff gains the bar; until then it keeps its two-row footer (`view.go` `statusFrame`, `checkout_diff.go` `frame`) | `passages_paint.go`, `passages_view.go`, place owners | `paintModalFooter`, the `stage()` chain, per-place scroll | 10 |
| 12 | chat questions to the bar, including `passages_status.go`, `passages_stash.go`, `passages_listeners.go`, and the chat entry (`ctrl+l`) of the lifecycle menu | `passages_*` question owners, `conversation_lifecycle.go` | per-surface key and paint arms; `statusQuestion` and the old `statusCanConfirm` | 11 |
| 13 | child form on create's slots | `passages_child.go` | the duplicate selection | 7, 12 |
| 14 | docs: supersede the clauses listed in the status line | docs | — | 13 |
| 15 | final journey run, then delete every journey; delete §10–11 here | evidence dir, this file | journeys | 14 |
| 16 | release | release pipeline | — | 15 |

**parallel lanes** (file sets disjoint):
- A: cut 1, after cut 0.
- B: cut 3.
- C: cut 5, then 6.

`keys.go`, `view.go`, `session.go`, `pane_input.go`, `rail.go`, `status_sources.go` and the compositor are hotspots, so their edits merge in cut order.

### 10.2 the loop, per cut

the owner's rule: live end-to-end journeys first, deleted at the end. so journeys accumulate across cuts and are deleted once, in cut 15, after a final full run.

**cut 0 builds the harness**:
- python3 over a pty, a private tmux, and private gateways.
- the template is `~/.local/state/dev-server/evidence/pane-navigation-publication/rehearse-pane-navigation.py`.
- the `TestDesktopSeatFixture` gateway it used is gone and must be rebuilt as a temporary file applied in the rehearsal checkout.
- the harness lives in `~/.local/state/dev-server/evidence/skid-bar-harness/`, outside the repo.

**per cut**:

1. **red**:
   - amend or write the model, and show its weak config fails.
   - add journeys for the cut's acceptance rows.
   - run them on `macbook` with dev-server's `scripts/rehearse-worktree` at the base commit. the new rows must fail.
2. **green**:
   - the designer's copy and frames land.
   - implement until every journey written so far passes.
   - Doherty: 10 samples per input kind, from just before injection to the first matching frame, capture overhead included. every sample is under 400 ms. host completion is timed separately.
3. **refactor** until it meets §6, the rules, and its line target. journeys stay green.
4. **review**: an adversarial opus reviewer reads the diff cold.
5. **evidence**: `~/.local/state/dev-server/evidence/skid-bar-<cut>-{red,green}-<sha>`, reopened and hashed. check outcome and cleanup outcome are reported separately.

**kept after cut 15**: the models, plus five unit tests:
- the bar reducer, as a table.
- slot dependencies.
- the grant, through `paneOutput.Write` (`pane_opening.go:322-375`). the reducer test can't see the write marker.
- the foreground classifier.
- an update-only imported observation never inserts a binding, and an unobserved imported binding reads unknown without persisting it (`TestImportedObservationUpdatesWithoutAdmission`).

### 10.3 lines and arms

counted as nonblank, noncomment production lines plus decision arms (`if`, `for`, `case`, `&&`, `||`), excluding tests. each cut freezes its in-scope baseline from its base commit. survey estimates:

| scope | baseline | target ≤ 1/5 |
|---|---|---|
| folds, presenter, key arms, metadata and parent editors | ≈1,600 / 530 | 320 / 105 |
| close and chord paths, including direct native | ≈1,200 / 385 | 240 / 77 |
| create, including receipts and trust | ≈5,050 / 1,020 | 1,010 / 204* |
| chat dialect plumbing (chrome and keys, not domain renderers) | ≈3,600 / 1,200 | 720 / 240 |

\*create's arms likely floor near 250 (1/4). see §13.

new code counts against its scope: the defaults and worktrees places. the foreground field has no scope row; cut 3 pays for it within its own diff.

### 10.4 qualification record

the 42-row replay at `a9f10587` with the first skid6 build passed 40.
the largest of 1,062 timed input samples was 151.2 ms. both failed rows
lost codex evidence because the new mouse field exposed an inherited
out-of-order key in tmux's binary-searched format table.

dev-server `03b39d0` sorts the table. its exact mac build passed the
native pane input and press controls, then the unchanged list and
six-member close journeys at the same app commit. all named fixtures and
detached checkouts cleaned up.
the reopened evidence lives under `~/.local/state/dev-server/evidence`.

the full `c0b6ccee` replay with `03b39d0` passed all 42 baseline journeys.
the drawer rerun waits for the whole command. the original fixture pressed
enter on the partial query `ter`, which the bar correctly ignored.
1,062 sampled inputs reached first feedback in at most 151.6 ms. every
fixture and detached checkout cleaned up. reopened manifest
`skid-bar15-matrix-c0b6ccee-0d07cce4/qualified.sha256`, sha256
`2709f211b5d97152ef935059f7983239ab62a2b52d3db42b992c0d07940fd10a`.

| check | reopened receipt sha256 |
|---|---|
| rebuilt tmux and held input | `9127dc347109ee05b7f9a7d1346bd73c3ad5596e9fe7abf27b0b5228de8ebc17` |
| native press | `4752520b94d9ea3bf10cd77e98b0f002bc62921b2501de38f7b5191c541d5ded` |
| list close | `82654c931f18bbf884fef77497484d89ec66cab268997fbc67005ec3908c5a40` |
| family close | `4d616c73086e4dbe4843846605eaec672678d056bf7de098c295fc670f0a1015` |
| native create and clone signal control | `6f0622d334c2e212dbc7c5b9e2579dcf16e4c8d0dfba680faac2f536d6bf2831` |
| standalone reader body, pane and caret control | `a0c08a88d87c0e50b7d17b8c5ff2a4ad4952e79eff3ef2b6c29ad57ca3dda511` |

the signed claude worktree red reproduced a missing consent slot with no
launch or checkout on `a9f10587`. green on `c0b6ccee` painted the exact path
and refused the narrow, early and held attempts. one fresh consent wrote
one native grant, then one signed writer opened with both exact members.
reobserving the original receipt sent no new grant. 20 yes/no samples
were at most 24.8 ms. the signed birth completed separately in 2.49 s.
both fixture and checkout cleaned up.

- red `skid-bar7-plain-worktree-red-a9f10587-e354b608`, receipt sha256
  `eb2c767148dcd8fa37a3aef7bb4891d3cdb80a5e834bf10464e90cd3cf744d57`.
- green `skid-bar7-plain-worktree-green-c0b6ccee-53addd15`, receipt sha256
  `a43fd8fb90ac1019b6e2352e6e74e5275b4567cdfbb7c777d87aa0db7ea20eba`.

the `3323eaf3` copy successor names the saved lifecycle operation in both
the heading and enter hint. choosing a wake time still opens the editor.
delete still means review, then a separate named confirmation. the signed
live visibility and headless restore journeys and app-only delete all
passed on that exact app and tmux pair. the 90 input samples reached first
feedback in at most 183.9 ms. both cleanups passed for all three journeys.
reopened `skid-bar15-saved-verbs-mac-3323eaf3/evidence.sha256`, sha256
`371fef236b1083cd13c747d14212a39249a334927a0ff9753041ef1c56b77f4b`.

ten signed native archive journeys on `e8bb2c34` used codex `0.177.3`
and skid6. the complete root id fit at 80 columns. early enter, cancel,
and clicking another archive left every rollout intact. confirming sent
one keyed root request, whose receipt could be read without another write.
native readback found the exact root and spawned child gone and the
unrelated archive unchanged. the 320 first-feedback samples were at most
180.4 ms. codex completed within 2.71 s. both cleanups passed in every run.
the final `d7309c43` replay confirmed that the catalog, painted warning,
request and receipt carry the same native id. progress painted in 168.5 ms
and both cleanups passed. separate host probes reproduced a replacement
binding dispatch on the old code and verified refusal before the new code
calls codex. the jarvis decoder accepted the actual mac catalog row.
reopened `skid-bar-native-archive-qualified-d7309c43/evidence.sha256`, sha256
`f65ea652f173c43dafd3342a2c55682be93ef717db2061a81b45cfdc86121673`.
[reopened receipts and handset limit](issues/managed-archived-delete.md)

## 11. acceptance

1. outside the transcript's provider questions, no skid question paints anywhere but the three bar rows, at 80×24, 120×40 and 170×36.
2. while a stage is shown, nothing paints over the list, the sidebar or the bar. no question parks, zooms or resizes the stage. a fixture guest counting SIGWINCH sees 0 across every question kind.
3. every question: enter performs the named verb, esc sends nothing, y and n are inert.
4. the grant:
   - `N⏎` and `x⏎` written in one burst do not perform, and the caption says `enter ignored · not yet shown`.
   - a held enter that opened a question (saved-row resume, a defaults line) does not perform it.
   - a held confirming enter reaches neither the list (no row activates) nor the origin guest. this covers stage-origin close and create.
   - a plan or evidence change between a paint and an enter blocks that enter until the next paint.
   - at a width where the subject or evidence would be elided, enter refuses with `widen to VERB` (for close, `widen to close`).
   - a pane focus change from `select-pane` cancels nothing. losing the outer client's focus cancels.
   - f2 and clicks in `%0` cancel, then act. a stage click goes to the guest with the keys, and the question cancels (D18).
   - if the origin visit retires mid-question, the keys land on the list.
5. every input kind in the journeys stays under 400 ms on all 10 samples.
6. close, against fixtures:
   - correct evidence for a working agent, a pending request, a terminal running `sleep 600`, a terminal that ran `exec vim`, an idle shell (no evidence), and a remote member.
   - degraded to counts at 80 columns for a family of six.
   - quiet success; selection moves to the successor.
   - works from the list, from a native stage chord, from a chat chord, from a drawer, and in managed direct enter.
   - direct native `ctrl+] x` does nothing.
7. create:
   - `N⏎` after the paint creates with recall.
   - `n` makes a terminal.
   - `c` seeds the exact row.
   - `ctrl+] n/c` work from a stage.
   - for claude, the trust slot appears before enter, including for a new worktree root.
   - refusals land on their slot.
   - a receipt stranded between sync and PUT recovers by re-PUT.
   - worktrees round-trip back into the draft.
   - the defaults place edits a line through the bar.
8. the chat:
   - one page frame for every place.
   - every listed question goes through the bar.
   - pastes and clicks reach the surface that has the keys, never the hidden composer.
9. models: strong configs pass, and each weak config fails on its named invariant.
10. §10.3 targets are met per scope, or each miss is stated with its reason.
11. the docs listed in the status line describe the new behaviour. the journeys are deleted. evidence is hashed outside scratch.

## 12. non-goals

- the phone, beyond cut 3's `foreground` rename and the native archive
  delete confirmation shared with the desktop.
- CLI prompts and verbs.
- provider approvals and questions.
- redesigning the list, sidebar, tabs, palette or idle footer content.
- an undo system.
- new capability beyond the two replacement places (defaults, worktrees).
- replacing the terminal diff popup with a page tenant.

## 13. trade-offs taken

- narrow layouts with a stage lose one row permanently (O9). in exchange: one geometry, and no resize when a question opens.
- an enter before the current frame is written shows `enter ignored · not yet shown`. if the notice covers required evidence, as on quota, the next fresh enter reveals it. a third fresh press performs after the evidence frame is written.
- every enter or shift+enter the browser reads arms the 750 ms latch, including in create, workspace trust and saved recovery. a second deliberate press inside that interval is dropped and restarts the interval. another key disarms it.
- a click on the stage while asking hands the keys to the guest and cancels the question. you cannot click into the guest to look while keeping a question open (D18).
- opening a browser place retires a native visit, and coming back reattaches it. the guest is not resized, but you see a reopen.
- esc on create drops a typed name. recall keeps the rest.
- foreground evidence for sampled panes follows the gateway's 2 s cadence, plus sample and watch latency. unobserved imported panes read unknown (§6.4, O13, O15).
- desktop new worktree no longer approves layout commands. projects that declare one refuse, and the refusal names `skid worktree-layout approve`.
- per-launch model and effort overrides are gone. set the default, or change the model after birth.
- close, create and chat miss the fivefold size target. the measured scope and
  reasons are in the [close](issues/desktop-bar-cut4-size.md),
  [create](issues/desktop-bar-create-size.md) and [chat](issues/desktop-bar-chat-size.md)
  records. flattening the rules into tables would hide decisions rather than
  remove them.
- re-put recovery relies on retention of launch rows and cancellation tombstones for the sealed admission id. `LaunchReceiptForgetTombstone` violates `CanceledHonoured`, the receipt counterpart of `CanceledNeverBorn` in `SessionLaunch.tla`. [host retention contract](session-lifecycle.md)
- cuts before 12 briefly retain the old chat question grammar. the candidate
  removes it. nothing releases before cut 16 (O8).
- the stage dims while the bar holds the keys (D8).
- the compositor needs the skid6 tmux press counter. physical stage input can revoke a question even across coalesced wakeups. a bare programmatic pane selection does not revoke it.
- the owner accepted codex's native archive deletion behavior on 2026-12-11.
  the confirmation names the selected archive, shows its full id and says
  that codex may also delete chats spawned from it. the provider chooses the
  affected descendants at deletion. the catalog and `thread.delete_archived_tree`
  request carry `archivedDeleteRoot`. the host compares it with the current
  native binding before dispatch. roll out the jarvis catalog reader with the
  gateway under O19.

## 14. risks and unknowns

- independent archive-cut review found two ways a saved id could resolve
  to a different native root. both were repaired. the requested opus review
  task remains open. skid could not find its supervising turn.
- macbook rehearsals use the reviewed dev-server detached runner from the pinned deployment tree. the checks wait for the mac when it is offline.
- a real mac fixture observed SIGWINCH at two changed sizes, none on the
  same-size `resize-pane`, and none through every sampled native create and
  clone question. a standalone reader has no separate guest. its check
  observes the body, pane and caret instead.
- the 750 ms latch assumes the delay before the first autorepeat is under 750 ms. x11's default is 660 ms. idk macOS's default, and its slower settings exceed 750 ms. a slower setting re-opens the held-enter hazard (`BarSlowRepeatWeak`).
- the quiet interval runs between processing times in `Update`. a stalled update loop can stretch or compress the measured gap between key arrivals.
- the inventory watch's `pane-program-status` hint (`status_watch.go:49`) fires only on codex status reports (dev-server's `lib/tmux-3.8-skid4.patch`, `input_codex_clear` and `input_osc_7501`). a shell's foreground change waits for the gateway's 2 s tick. a tighter bound needs a tmux patch that fires on a tpgid change, and idk how to detect one without polling.
