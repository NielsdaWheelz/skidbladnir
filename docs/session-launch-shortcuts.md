# launch another session from work

applies to the desktop browser and direct `skid enter`, native and managed, including a focused shell drawer. keep the [desktop prefix](session-shortcuts.md), create form and launch write protocol.

## behavior and decisions

| input in work | result |
|---|---|
| `ctrl+] n` | open the browser `N` draft with normal remembered defaults. if `N` would recover a parked launch, recover that same launch. bare browser `n` still opens a terminal draft. |
| `ctrl+] c` | open “another like this” from the exact focused session. copy machine, directory, group and terminal or profile + launch mode. the fields remain editable. |
| `esc` before submission | dismiss the form and return to the same work, caret, draft, scroll and drawer. if the origin ended, stay in browser chrome or return to the direct caller. show “session changed”. |
| confirm a foreground create | use the existing create operation. once proved ready, visit the new session in the browser's current slot or replace the direct visit. the original process and its draft survive. `ctrl+] d` from the new direct visit returns to the original caller. |

- **setup, not lineage.** do not copy name, parent, conversation, composer, attachments, citations, model/effort overrides, trust grants or worktree settings. copy the directory literally, including an existing worktree path. use ordinary launch validation and current defaults for all unseeded fields. no fork, resume or background launch is implied by a chord. explicitly chosen actions in the form keep their existing semantics.
- **focus, not selection.** a drawer targets its verified shell, not the surrounding chat. a linked reader targets the displayed reader, not the root. a saved reader needs its own complete retained setup. take group and launch metadata from the matched observation, never another row. known unassigned is not unknown. for native work, sample the exact pane's live cwd after the chord. pane identity alone does not make a cached cwd current. browser `c` uses the same projection and checks. partial or unbound setup says “setup unavailable” and stays put. `N` still builds a manual draft.
- **profile, not subscriber.** verify the profile is available for the copied mode. compare a managed source's account binding to the same kind of current profile scope, never a subscriber digest to a home-scope digest. refuse a known mismatch with “profile account changed · use new session”. for native sources without subscriber proof, show the configured destination profile/account as the new selection, not as a verified copy. revalidate on normal confirmation.
- **a form, not an instant create.** one extra confirmation buys an editable target and zero surprise launches. reopening the old visit by ordinary means beats a hidden visit stack. same-slot success preserves existing tab policy at the cost of not pinning the origin. strict refusal costs an extra manual launch when metadata is missing. no remote read or write is required to display the first response.

non-goals: android, bare tmux attachment, configurable keys, new tab behavior, new launch writes, pane-state persistence, agent journal redesign, provider changes and remote connection creation. preserve `d`, `x`, `b`, doubled prefix, modal precedence and navigation keys.

## boundaries and contracts

the launcher binds tty, renderer, inventory, recall and launch capabilities once. input adapters emit typed events to a pure visit transition. the form consumes a typed request and immutable observed context. effects run at the edges. dependency direction is entry → visit/form → existing fleet client → host. no visit state in the gateway, no rendered label as identity, no agentcli dependency inside the form.

| boundary | accepted input → result |
|---|---|
| visit input | one fresh unmodified press under the exact current prefix lifetime → `fresh` or `another(origin)`. an origin is the native visit + raw binding, managed reader + exact writer or retained reference, or drawer + exact raw binding. preserve existing framing and paired releases. a split stroke retains its original owner. |
| native setup read | exact enrolled instance → `{target: LiveTarget, cwd: absolute path, profile?: native profile, provider?: provider}`. add only `GET /v2/instances/{instance}?view=launch-setup`. use existing instance authority and `AdmitTerminal`/raw-owner checks. a proved current login shell takes precedence over its old agent birth. otherwise read the agent profile and provider from the exact native birth receipt or admitted foreground. refuse an unresolved conflict. no fallback to cached cwd or synthetic inventory rows. check the binding, ticket and current profile provider. paint “checking session setup…” before the asynchronous read. a timeout, stale reply or unsupported host cannot open a seeded form. one scoped read handles `cd` and a newly born agent before fleet inventory catches up. |
| launch form | `fresh` or exact bound source; existing roster, recall and checked setup → `createDraft` or typed refusal. reuse `openCreateForm`, `createTarget`, `folder` and `group.Label`; one projection into their fields. match the enrolled machine and pane generation/live target or managed conversation/account/epoch before reading metadata. no rendered row or chat cwd can stand in for a drawer. |
| submission | validated draft → one frozen command + `(host, enrollment, operation key)` or definite no-send refusal. reuse `ShellCreate`, `PUT/GET /v2/launches/{op}` and the agent launch path. the form seals the reviewed operation once for either launch kind. |
| opening | a proved exact `LiveTarget` + current foreground grant → existing browser open or exact direct enter. no fresh handle resolution. refusal returns to editing or shows a created-but-not-opened result, as applicable. if focus was revoked, record/show the receipt without taking keys. |

**launch receipt custody.** shell and agent submissions seal the same desktop receipt, including any parent admission, before the first put. recovery checks the original key and can re-put the sealed bytes. [desktop receipt contract](desktop-bar.md#65-create)

use closed sum types at these seams. only payloads needed by a variant belong to it. the stage wire carries two named suffix strokes and a draft handoff verdict in its existing visit/lifetime/stroke envelope. no new capability bit or launch write field. the sole new public read is the native setup view above. current host/profile capability, workspace trust and enrollment checks remain the only launch authority. missing capability refuses before effect. no synchronous host probe on either chord.

## ownership and transitions

`working → prefixed(origin) → handing off(ticket, origin, intent) → checking setup if needed → editing(ticket, draft) → submitted(key) → opening(exact target) → working(new visit)`

arm before checking layout. on `n/c`, park the old physical reader without stopping its guest. discard unread tail and pre-form input while keeping incomplete framing and paired releases with their owners. paste, release, repeat, blur, pointer or origin change cannot start a form. grant keys only after the exact form is painted and the old route yielded. cancel resumes the binding captured at handoff, never re-resolves it. carry the original direct caller separately from the current visit. drop ordinary input between confirm and the exact destination's first frame, including the submitting read's tail. let only painted local park/recovery controls act while pending. report dropped typeahead. blur or navigation revokes the attach grant for that attempt. an accepted launch settles once anyway. a parked result never moves focus.

on a legacy tty, retain the ambiguous prefix of a possible split paste after cancel until a later byte proves its meaning. a literal `[` can wait for that byte. commit only the literals first acquired by the resumed owner. complete or explicitly encoded keys do not wait.

if the window becomes too small, keep the draft but allow only escape. enlarging the window requires a new paint before editing or confirmation. refocus does not restore a submitted launch's revoked attach grant. if direct managed entry has already handed off to the destination, revocation reopens the exact source draft with its normal entry caret. only pre-submit cancel promises the original caret.

| owner and content designer | exclusive files / what good looks like |
|---|---|
| **input and stage** | `internal/terminalclient/{detach,navigation,terminal}.go`, `internal/compositor/{navigation,client,compositor.conf}`. decode once. share route admission and retirement across wide/narrow and direct raw. designer defines prefix cues and ignored-input feedback. no hints in guest cells, no ghost typing after a burst. |
| **exact setup read** | `internal/gateway/lifecycle.go`, `internal/sessions/{attachment,launch_setup}.go`, `internal/{api,fleetclient}/launch_setup.go`. own the checked sample and strict query shape. designer defines checking, changed and unavailable copy for the form to render. directory after `cd` comes from the selected pane or nowhere. |
| **visit and entry** | `internal/sessionui/{pane_input,pane_navigation,reader_terminal,rail,tenant,session}.go`, `internal/agentcli/{run,lifecycle}.go`. own origin, input grants and exact return/open. direct managed mounts the same form in the existing reader model. direct raw hands its tty to that same form owner and accepts a typed return or destination. no second browser, nested tty reader or back stack. designer defines cancel, unavailable origin and opening frames and tests them with a live partial draft. |
| **form and create** | `internal/sessionui/{keys,create,create_form,launch_receipt,create_paint}.go`, `internal/fleetclient/{start,lifecycle}.go`. share the whole operation with table `N/c`, not just default construction. both launch kinds use the same receipt owner. designer defines the seeded-field hierarchy, visible machine/directory, parked-result and refusal copy at minimum supported form size. a frame that cannot paint the form must name why and cannot acquire keys for it. |
| **qualification and help** | `docs/models`, this spec and the linking shortcut docs, temporary outer-tty journeys. own scenarios, model checks and evidence. designer checks hints against the real key map and that each outcome is legible without color. put production help changes in the owning file lanes. |

stack two small vertical slices, browser-hosted then direct. owners keep their files exclusive within each slice. consolidate current table draft construction, managed suffix dispatch and native singleton/navigation decode where they duplicate the operation. remove displaced paths in the introducing slice. ship the joined desktop/stage together, no aliases, dual dispatch or version fallback. freeze replaced symbols before red. refactor to at most 20% of their nonblank production lines and decisions, counting moved helpers once. report whole-pr net and new behavior separately. prefer negative net. a miss needs numbers and an explicit owner decision before activation.

## acceptance and delivery

1. **red.** on macbook use dev-server's `scripts/rehearse-worktree`. drive the real outer tty and installed entry points with disposable sessions. fail `n/c` assertions before production changes. cover browser at 109/110 columns, direct `skid enter`, native shell/agent, managed agent, linked reader and focused drawer. include default outer tmux. keep existing bindings as controls.
2. **green.** compare seeded values against known setup. highlight another row, change cwd and wait for the guest prompt but not the inventory poll, reuse a pane, replace a writer, change profile scope and test incomplete saved setup. cover split reads, cancel/resize/blur, doubled prefix, paste, extended keys and `prefix c enter` in one read. assert recipient bytes, unchanged source draft/caret and liveness, zero effects before confirm, one create and exact new ready frame. kill the shell launcher before put and after admission, and lose an agent reply. reopen by original key and prove one birth without stealing focus. keep already-green controls.
3. **prove.** retain a bounded tla+ bridge model composed at the assumptions of `PaneRoute`, `NewSessionForm` and `NewSessionSubmission`. check exact origin/sample, paint/route admission, exact cancel, sync before dispatch, same-key crash recovery, exact destination and no late takeover. weaken each guard and require a counterexample plus a successful launch witness. run ten seat-to-frame samples per warm path on macbook, including refusals. maximum plus uncertainty must be **under 400 ms**. cold gateway, offline and delayed remote setup/launch must also paint real progress or refusal under 400 ms. measure their readiness separately and preserve the warm local create/attach budget. tlc does not prove tty bytes, actual durability or timing.
4. **refactor and hard cut.** get adversarial opus design and joined-revision review. simplify, rerun the same journeys, verify standard affected checks, and reopen and hash named frames, timings, identities and receipts outside scratch. inner checks own fixture teardown. report functional proof and cleanup separately. then delete the temporary end-to-end tests and fixtures, retaining formal models, scenarios, existing tests and evidence. nothing deploys from this spec alone.

### bounded checks

[visit launch](models/VisitLaunch.tla) models pane reuse, ordered reader yield, paint and physical input acquisition as separate events. it bounds resize to one shrink and restore and checks that only the current grant can edit the draft and that resize preserves it. [launch receipt](models/LaunchReceipt.tla) checks durable custody, replay and retirement across crashes. the configs and verdicts are in the [desktop model results](desktop-bar.md#7-state-machines).

from `docs/models`, run `java -jar /path/to/tla2tools.jar -workers 1 VisitLaunch`. for each negative case copy its config to scratch and replace `Weak = "strong"` with the named value. pass that copy with `-config`.

| model | negative values for `Safe` | reachability |
|---|---|---|
| `VisitLaunch` | `origin row yield sample cached skip paint repaint resize draft return input gesture retry ready late` | keep `strong` and check `CloneWitness` and `ResizeWitness` separately. one trace clones a directory after `cd` and attaches it. the other keeps a pre-shrink edit, repaints after restore and attaches. |

## macbook qualification

the joined production tree at `d16506e9` passed the two outstanding cases. the same saved codex conversation reopened at a new instance and epoch. the stale suffix caused no launch or editor change, and a fresh clone opened in 43 ms. the host qualified the running daemon copy by matching the proved installed executable, without executing the copy.

the warm shell run passed ten launches per entry route. the slowest exact first frame was 282 ms at browser width 109, 379 ms at width 110, and 224 ms in direct entry, rounded up. each next key reached the exact new shell. the fixture used the installed macbook service priorities. busy-host completion is measured separately from prompt feedback.

the host checks, checkpoint custody, formal checks, and teardown passed. the temporary journeys were deleted after verification. this is qualification, not deployment.
