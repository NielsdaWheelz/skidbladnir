# one desktop frame

baseline `8af510ab`. applies to the desktop browser and every session it shows. supersedes the movable shelf in [pane navigation](desktop-pane-navigation.md), "the managed reader" in [family sidebar](issues/session-family-sidebar.md), and the reader clauses of [architecture §11](architecture.md) and [design language §17](design-language.md). excludes gateway, storage, phone, cli verbs, the shell drawer and the chat's own transcript.

a chat (managed session) and a terminal (native session) get the same window: list left, session in the middle, checkout right, status and keys below. today a chat takes the whole window and redraws poorer copies of its neighbours: three files where a terminal shows twelve, no committed or pushed sections, no commit, push or pr. the cause is one early decision. the reader was built as a full-window program with its own layout, hit map, sidebar, checkout reader and focus model. this cut makes it a **tenant of the middle** and deletes the copies.

## decisions

all settled by the owner. each cost is listed under [costs accepted](#costs-accepted).

- both sidebars are the same for both kinds of session.
- status stays one full-width row. keys stay the last row, always.
- selections live in the right sidebar, under the branch, folder, sharers and family rows.
- under 162 columns selections open on demand over the right edge of the chat.
- selections take typing (`q n a j x`, up, down). `ctrl+right` reaches them. escape returns.
- on a short window selections spend the blank gap first, then shrink to one counted line. they never vanish while any are held.
- **standalone.** `skid enter` on a chat shows the chat alone: full window, status and keys rows, selections on demand, no sidebars. family links were its only way to a terminal, so tty lending is dead code and goes. this reverses "including in standalone entry". rejected: the whole layout without tmux, a second and worse browser. deferred: `skid enter` opening the full app, which changes what the command means.
- **width.** the list and sidebar are always drawn at their thresholds. a chat is narrower for it. rejected: a chat-only exception, which is the fork again.
- **diff.** a sidebar click on a file or section under a chat opens the chat's own diff over the window, so its lines can be quoted into the draft. rejected: the terminal's popup, which is another process.
- **title row.** the chat's parent link and `folder · branch` go. the sidebar shows all three.
- **order.** the shelf is deleted first and the shared sidebar arrives last. between them a chat on main has no checkout or family rows.

## target behaviour

one layout, chosen by window size alone. the kind of session never enters it.

| columns | drawn |
|---|---|
| under 110 | session over the whole body. no list, no sidebar. |
| 110–161 | list (28) · divider · session |
| 162 and up | list (28) · divider · session · divider · sidebar (32) |

rows, top to bottom: tab bar over the session's columns where the stage keeps its minimum height under it; body; status (full width); the list's selection caption where it fits; keys (full width, last row).

```text
 needs you  all  mine    │ 1 atlas  2 hull                │ feat/one-frame
 ● atlas                 │                                │ ~/src/skid
 ○ hull                  │   a terminal, or a chat.       │ hull shares this folder
                         │   same rectangle either way.   │
   settled 3             │                                │ selections 2
 7d  62% left            │                                │  1  the fork point is…
 status, full width                                          (illustrative)
 keys, full width
```

**rules.** each holds for both kinds unless it names one.

1. **geometry.** the stage rectangle is `compositor.State.Stage`. tmux computes it from the window alone, so it is valid with a chat shown; go reads it. nothing else measures.
2. **one painter per cell.** the frame paints list, dividers, tab bar, sidebar, status and keys. the tenant paints the stage and nothing outside it. two exceptions, both existing: a diff covers the whole window (a terminal's is a tmux popup, a chat's is its own view), and `f2` inspection draws in the list's columns beside a terminal and in the stage beside a chat, because tmux covers a terminal's stage.
3. **left.** the list is the browser at 28 columns: view strip, sessions, settled shelf, the selected profile's weekly usage. unchanged.
4. **right.** the sidebar is `sideLines` for the shown session: parent, branch, folder, worktree, sharers, children; then a tenant section; then the gap; then uncommitted, committed, pushed; notes; default-branch rule; verbs. an empty section is absent.
5. **selections** are the one tenant section. heading `selections` with the held count; rows `n  text`, at most five, then `… n more`. rows yield before any git or family row, down to the heading. with the keys, the focused row also stays. the heading and that row never yield; a chat's minimum stage (rule 12) leaves the sidebar seven rows, which is exactly title, heading, focused row, two notes, rule and verbs. below that minimum no section is passed.
6. **narrow selections.** with no sidebar drawn and selections holding the keys, the frame paints the same section over the stage's right 32 columns (stage width less four where narrower). it yields to a live shell drawer and to any chat modal. losing the keys removes it.
7. **status** is the window's one presenter at full width. a chat's questions, failures and receipts go through it as a terminal's do.
8. **keys row** belongs to whoever has the keys and starts at column 0. it is a line of spans. the chat editor's changing verbs, model selection and use-suggestion target belong to its [composer](managed-composer.md), inside the stage.
9. **sidebar verbs** act on the shown session through one path (`click`). two effects are the tenant's: opening a diff, and telling the agent to resolve conflicts. under a chat that goes through the chat's own send at its default delivery and leaves the draft alone; never a bare `send` behind the composer.
10. **pointer capture.** the region a press lands in gets its motion and release. the stage hears the pointer in its own coordinates.
11. **`ctrl+right`** with none held does nothing. sidebar controls are reached by `ctrl+]`, as beside a terminal.
12. **minimums.** a terminal needs the stage tmux already enforces. a chat needs six stage rows and twelve columns (today's eight rows less the two the frame now owns). under it the stage is blank and status carries the existing size notice.

## concepts and owners

| concept | meaning | owner |
|---|---|---|
| frame | the window's regions and who paints each | `view.go` (`paint`, `window`), `layout.go` |
| stage | the session's rectangle | `compositor.conf`, read through `compositor.State` |
| tenant | what the stage shows: a terminal (tmux paints it) or a chat (go paints it) | `rail.go`, `reader.go` |
| shown key | the tenant's exact reference and binding: pane generation for a terminal, live target and writer for a chat. the list highlight, sidebar and family follow it | `rail.go` |
| keys owner | list, tenant, or navigation | `rail.go`; tmux's active pane backs it for a terminal, a model bit for a chat |
| checkout lane | the one fenced read of the shown session's folder | `side.go` |
| tenant section | rows the tenant lends the sidebar | `side_pane.go` paints; the chat supplies |

the chat keeps its transcript, composer, diff, pickers, drawer, drafts, history and its `changes` and `pr` commands. it loses every opinion about the window.

## capability contract

```go
// tenant is what the stage shows. sealed: *visit or *passageView.
type tenant interface{ tenantKey() shownKey }
// model.tenant is nil at the table. layout uses compositor.State.Stage.

type keysOwner uint8 // keysList, keysTenant, keysNavigation
func (m *model) keysOwner() keysOwner

// stagePaint is one flushed frame of a chat. pointer answers for this frame
// even while a later layout is pending. all coordinates are the stage's.
type stagePaint struct {
	rows    []string // exactly height; none wider than width
	caret   *tea.Cursor
	pointer func(tea.MouseMsg) tea.Cmd
}
func (p *passageView) paint(width, height int) stagePaint
func (p *passageView) keysLine(width, issues int) line // at window width

// none held: the zero value. rows carry pointerSelection targets. focused is -1 without the keys.
func (p *passageView) selections(hasKeys bool, width int) (section sideSection, focused int)

func (m *model) sideLines(height int, section sideSection, focused int) []line
func (s *side) owe() // the tenant says its folder may have changed
```

- **paint.** `window` composes each body row as list line, divider, stage cells, divider, sidebar line. stage cells are blank under a terminal and `rows[y-top]` padded to the stage width under a chat. chrome and tenant paint separately: hit-testing (`currentPointer`) repaints chrome only, and a pointer motion the stage has not captured reuses the last `stagePaint`.
- **size.** a chat is sized to the stage; its open diff is sized to the window. `readRail` holds the list at 28 columns whenever a tenant is shown. standalone has no tabs and no chrome: its stage is the whole body from row 0.
- **keys.** `keysOwner()` gives an active modal its keys, then navigation, then the tmux active pane for a terminal or the chat's list-focus bit. revealing a family count or opening a list form gives the list the keys. enter on the shown row, a press in the stage, and the form closing return them. paint and dispatch use the same owner. the reads that drive tmux stay.
- **pointer.** events in the stage, or captured by a press that began there, reach `stagePaint.pointer` and the chat translated by `(-left, -top)`. everything else is the frame's. the frame sets one mouse mode.
- **sidebar.** `side` keys its lane by `shownKey`, so a chat rebound to a new writer under the same reference is fenced as a new pane generation is. `sideCheckout` keeps its pane and ssh/mosh guards for a terminal; a chat needs its exact listed reference. the chat's lane call sites (turn finished, workspace changed, diff closed, first size) become `owe()`.
- **click** gains `pointerSelection` (jump, after checking the chat and id are current; it may land in another chat). pane navigation then finds selection rows as ordinary sidebar spans, so `navShelf` and `navCitation` go and `navTarget` has one variant.
- **modals.** the chat's own modals and the all-sessions close question stay inside the stage. the close question still blocks the whole window while open.
- **audit** what the chat positions absolutely or sets on `tea.View`: caret, figures, app panels, mouse mode, focus reporting. each crosses the boundary once.

**composition.** [pane navigation](desktop-pane-navigation.md) keeps its reducer; its sidebar region gains rows, not states. [window status](desktop-window-notices.md) already says embedded views borrow the one presenter; `statusWidth` and `footer` lose their chat branches. [settled shelf](settled-shelf.md) and tabs are unchanged and now visible beside a chat. opening a session is unchanged for each kind.

## states

the kind of tenant is one sum, today spread over two nullable pointers (`rail.visit`, `managed`) whose fourth combination is illegal. keys ownership beside a chat is implicit: a chat on screen gets every key but `alt+n`. both become explicit.

| state | keys go to | entered by | leaves by |
|---|---|---|---|
| table | list | no tenant | opening a row |
| opening | as today for each kind | a row, tab or link | ready → tenant; refusal → what was shown, which for a retired terminal is a re-attach that can fail to the table |
| tenant | the session | ready; enter on the shown row; a press in the stage | `ctrl+]`; a family reveal or list form; leave or detach; `ctrl+right` |
| selections (chat) | selections | `ctrl+right` with one held; collecting one | escape, `q`, `n`, `a` → tenant; `j` or enter → tenant, possibly another chat; `x` on the last remaining → tenant |
| list | the list beside a tenant | a family reveal; a list form or fold | enter on the shown row; a press in the stage; the form closing |
| navigating | chrome | `ctrl+]` | as [PaneNavigation](models/PaneNavigation.tla) |

**invariants.**

- **one tenant.** never a terminal and a chat at once.
- **keys need a tenant.** tenant or selections keys imply a tenant; selections keys imply the shown chat holds at least one.
- **focus visible.** selections keys imply the focused row is painted, in the sidebar or the narrow panel, never both.
- **held visible.** a chat at its minimum or larger, holding selections with the sidebar drawn, shows at least the counted heading.
- **resize keeps focus.** crossing 162 columns moves focused selections between panel and sidebar. focus and draft survive.
- **hidden keeps focus.** a chat hidden with selections focused keeps that focus for its return; the frame reads only the shown chat.
- **capture closes.** every press is released to the region that took it.
- **sidebar follows.** the sidebar's report, family and verbs name the shown key; a late reply for another is fenced.

**model.** [desktop frame](models/DesktopFrame.tla) checks tenant, keys, focus, held count, size, occlusion, press and a pending checkout reply. the finite strong model exhausted 5,448,600 distinct states. the weak configuration dropped the focus floor and violated `FocusVisible` at depth five. the unchanged `PaneNavigation` and `PaneRoute` models passed. the geometric cases remain with the in-process fit test and the real compositor journeys. model results cover the modeled transitions, not the implementation by themselves.

the frame keeps remembered selection focus separate from effective input. resize, hiding, a drawer or a modal can suspend that input without changing the remembered row. closing the cover restores it when the stage fits. ordinary tenant-owned async operations may still settle on a hidden chat. stale presses may cancel their original gesture but cannot act on a new binding.

## cuts

one code chain, each cut a pr that leaves main working. in parallel and touching no code: the model, the journeys, and the content briefs. a designer per feature writes its brief first: golden frames at 80×24, 110×30, 161×40, 162×50 and 200×60 plus a short statement of what good means. the brief defines good; the red journeys assert it.

| cut | change | files, from grep | content brief |
|---|---|---|---|
| 0 | model, journeys, briefs | `docs/models/DesktopFrame.*`; temporary journeys | all four below |
| 1 | **delete the shelf.** checkout shelf, family shelf and tree, the cloned browser model, the chat's checkout lane, `navShelf`, the title row's parent link and `folder · branch`. selections stay as the chat's on-demand panel at every width until cut 5. | delete `passages_family.go`; `passages_rail.go`, `passages_paint.go`, `passages_view.go`, `passage_region.go`, `passages_status.go`, `passages_navigation.go`, `pane_paint.go`, `pane_input.go`, `pane_navigation.go`, `reader.go`, `reader_terminal.go`, `inventory.go` | none |
| 2 | **delete tty lending.** loan, `terminalLent`, `directTerminal` and its two partners. | `reader_terminal.go`, `reader.go`, `pane_input.go`, `pane_opening.go`, `pane_navigation.go`, `pane_paint.go`, `session.go`, `status_sources.go`, `inventory.go`, `create_prompt.go`, `rail.go`, `view.go` | none |
| 3 | **the chat reports, the frame places.** `stagePaint`, `keysLine`, the pointer snapshot. still full window; no visible change. | `passages_paint.go`, `passages_view.go`, `passage_region.go`, `view.go` | a chat's keys row at window width: order, ranks, the model label |
| 4 | **the sidebar follows the tenant.** lane keyed by `shownKey`; `sideLines` takes a section; `owe()`. no visible change beside a terminal. | `side.go`, `side_pane.go`, `side_actions.go`, `pointer.go`, `session.go`, `status_sources.go`, `inventory.go` | the selections section: heading, row, focus mark, overflow, monochrome |
| 5 | **the frame hosts the chat.** the cutover, and the largest: `tenant()`, `keys()` and the bit; the `visit != nil && Live` gates; stage sizing; `window` splice; pointer translation; motion reuse; frame-owned status and keys rows; selections in the sidebar and the narrow panel; `pointerSelection`; diff and resolve by tenant; the chat's minimum. | `view.go`, `layout.go`, `rail.go`, `reader.go`, `keys.go`, `status_sources.go`, `session.go`, `side.go`, `side_actions.go`, `pointer.go`, `pane_paint.go`, `pane_input.go`, `pane_opening.go`, `passages_paint.go`, `passages_view.go`, `passage_region.go`, `passages_reading.go` | the narrow panel; a chat's sidebar reasons and empty states; the too-small notice |
| 6 | **one tenant field.** fold `rail.visit` and `managed` into the sum. | the files holding their 56 + 82 references | none |
| 7 | **not taken.** frame-owned placement and pointer spans are shared. the chat still supplies its own contextual hint wording and truncation order. | none | none |

each superseded doc is amended in the cut that makes it false: pane navigation and family sidebar in cut 1, architecture and design language in cut 5. cut 5 cannot be split without a transitional fork, which the hard cut forbids.

**proposed, not yet ruled on.** cut no release between cuts 1 and 5. merging to main only runs verification, so the installed binary then never shows the gap. and show the owner each brief's frames once before its journeys are written.

## acceptance

**red.** temporary live journeys through a real pty against private gateways, written before the code and failing on `8af510ab`.

1. **same frame.** a terminal and a chat of one checkout at 200×50: the left 28 and right 32 columns match cell for cell, except the selected row and the selections section. the last two rows have the same structure.
2. **same widths.** at 109, 110, 161 and 162 columns both kinds draw the same regions and report the same stage.
3. **sidebar works under a chat.** twelve files, committed and pushed sections; a file opens the chat's diff over the window and a quoted line reaches the draft; commit, push, pr, branch copy and editor act; resolve arrives as a chat message; a parent or child link opens that session and the list follows; the rows refresh when a turn ends.
4. **selections.** hold seven: five rows and `… 2 more`. `ctrl+right`, down ×6 scrolls; `x` removes; `j` jumps; `q` inserts a chip and returns the keys; escape returns. shrink to the chat's minimum: rows go first, the counted heading and the focused row stay.
5. **narrow.** at 120 columns `ctrl+right` opens the panel; resizing to 170 moves focused selections into the sidebar; back again. the draft survives. a live drawer keeps its half.
6. **keys.** nothing typed reaches the wrong owner: a draft is intact after `ctrl+]`, a full cycle and enter; revealing a family count gives the list the keys and enter on the shown row returns them; the keys row is present in every modal and the composer's model label opens the picker.
7. **status.** a chat's question and failure span the full window width.
8. **standalone.** `skid enter` on a chat at 200 columns draws the chat alone.

**green.** all journeys pass. input to frame stays under 400 ms for a keystroke in a 2,000-row chat at 200×60, pointer motion across that window, a tab switch between chat and terminal, and a resize across 162. `scripts/check` passes. tlc exhausts `DesktopFrame`; its weak configuration fails.

**refactor, then delete.** use the single tenant of cut 6, then remove the journeys after green. these greps reach zero: `familyShelf`, `shelf(X|Y|Rows|First)`, the chat's `git*` lane fields, `navShelf|navCitation`, and `terminalLent`. kept: the model and one table-driven fit test with no i/o.

**evidence.** run on `macbook` with dev-server's `scripts/rehearse-worktree`. store captures outside scratch, reopen and hash them, report check and cleanup separately.

the model evidence is in `~/.local/state/dev-server/evidence/desktop-frame-model-11aab3a1` on macbook. the baseline structural red is in `desktop-frame-baseline-8af510ab-r5`. code revision `eb5d3d46` passed the session ui and compositor tests and `scripts/check verify all` in `desktop-frame-check-eb5d3d46`. its check log and receipt were reopened and hashed, and the detached checkout was removed. the retained fit test checks the seven-row selection floor and cell boundaries at 109, 110, 161, 162 and 200 columns.

the exact same code passed the real pty geometry, checkout and family, selections and drawer, standalone, and local-editor journeys in `skid-desktop-frame-journeys-green-r8`. r8's combined runner returned nonzero for latency setup, not those five journeys. the focused rerun in `skid-desktop-frame-journeys-green-r9` passed latency on the same code. the macbook evidence preserves both outcomes. the native and managed wire responses used private loopback fixtures. git commit and push used a real disposable repository and local remote. pr creation used a private forge fixture. the local editor boundary ran an actual process with the exact folder argument.

| input in the 2,000-row chat | samples | maximum |
| --- | ---: | ---: |
| keystroke | 10 | 50.314 ms |
| pointer motion | 10 | 55.300 ms |
| chat/terminal tab switch | 10 | 60.407 ms |
| resize across 162 columns | 10 | 257.520 ms |

**established by reading.** a chat's worker reports working and idle (`internal/agentcontrol/managed.go`), so the sidebar's own refresh and resolve settlement hold for it. a row with an ssh or mosh connection has no agent (`internal/sessions/manager.go`), so it is never a chat. **not established:** whether a press on a terminal's stage returns its keys; the tmux build is custom and its root bindings are unbound. a chat's press in the stage is defined here. a terminal keeps whatever it does today.

## costs accepted

- a chat is 29 columns narrower at 110–161 and 30 narrower from 162. from 110 the list's caption costs it one row.
- under 162 columns a chat shows no branch and no parent link.
- a standalone chat loses checkout rows, family links and the hop to a terminal relative.
- the sidebar's `→ pull requests` and zero-change `all changes` links go. both remain as the chat's `pr` and `changes` commands.
- `ctrl+right` no longer reaches family or checkout controls; `ctrl+]` does.
- two minimums remain: a terminal fits a stage of five rows, a chat needs six. from 110 columns a chat also needs one more window row than today, for the caption.
- two tenant-specific placements survive: the diff's process and `f2` inspection.
- between cuts 1 and 5 a chat on main has no checkout or family rows.
- three approved specs are amended within weeks of approval.
- the cutover is one large pr.
- **5× is not reached.** the implemented `internal/sessionui` diff adds 1,421 lines and removes 1,930, including the retained fit test. two sidebars become one. a fivefold cut to the package would require reworking the reader itself.
- the chat's back-pointer to the browser (`p.browser`, 125 references) survives. the construction cycle is smaller, not gone.
- the kept fit test departs from "delete the tests". strike it if unwanted.

## non-goals

a list toggle or zoom. `skid enter` opening the full app. the shell drawer. the transcript, composer and pickers. sidebar content for a terminal. phone. new sidebar sections beyond selections. lowering the chat's minimum to a terminal's. the demo media kit, which needs approval per run.
