# desktop polish: text fields, keys, courtesies

a plan for the desktop tui, written against `2b141af9` and carried forward to `e4a7ced4`. the desktop bar cut removed the initial-message form before this cut. it has three parts:

- one text-field core replaces about 28 private editors;
- every chord has one meaning per focus;
- five small courtesies follow.

the defects it answers are recorded in [text editing keys](issues/text-editing-keys.md) and [painted carets](issues/painted-carets.md).

o18 integration keeps the surviving browser bar and places. the old fold and creation editors below are historical, not restored. the bar uses the shared editor and one actual terminal bar caret, while esc and ctrl+c still cancel its question. test cursor position and shape separately from the golden text cells. the detached evidence below qualifies the original polish tree, not its integration after the browser cuts.

## owner decisions (interview, 2026-12-09)

| # | decision |
|---|---|
| D1 | scope: the keyboard, plus five courtesies: window title, bare-url links, a "new below" count, palette key hints with fuzzy match, ctrl+v image paste |
| D2 | the only terminal is ghostty, and skid runs in it directly, with no outer tmux. terminal.app and iterm2 are out |
| D3 | every text field moves to the core in one hard cut. no legacy editing path survives |
| D4 | each field has its own undo, redo and one kill slot, local to this process |
| D5 | row operations (cmd+⌫, cmd+←/→, home, end) act on the visual row |
| D6 | ctrl+c, codex style: a non-empty main draft is stashed and cleared; any other non-empty field is cleared; an empty composer leaves the chat; on the list, ctrl+c quits |
| D7 | esc unwinds the foremost thing first. once nothing is left to unwind, it interrupts a running turn |
| D8 | in every field, a click places the caret and a drag selects |
| D9 | for actions displaced from editing chords, the spec names the free keys, a designer assigns them, and the owner approves the table |
| D10 | ctrl+v pastes the clipboard image |
| D11 | two word units: words for the option and ctrl word keys, whitespace for ctrl+w |
| D12 | no OSC 9 notice: the mac notification app already alerts for every machine |
| D13 | every test written for the cut is deleted afterwards. reaffirmed after the review |
| D14 (2026-12-10) | the designer starts from `ctrl+o` files, `ctrl+t` compaction / fresh toggle, `ctrl+x` withdraw pending |
| D15 (2026-12-10) | esc closers that drop text stay out of this cut: [closers drop text](issues/closers-drop-text.md), a separate small pr |
| D16 (2026-12-10) | adversarial review of each implementation step and the joined revision |
| D17 (2026-12-10) | keep ctrl+d detach on the bare list. the reader's ctrl+c waits for this client's outstanding draft edit before stashing, and skips the generic field clear for the main composer |

D1–D16 are interview answers. everything else in this plan is either a research recommendation the owner approved in bulk or a choice made here, and all of it stays open to revision ("no decision final").

## goals and non-goals

goals:

- **G1** every field edits like a native mac field, as far as the keys ghostty delivers allow.
- **G2** a chord means one thing per focus, and an editing chord never fires an action.
- **G3** no keystroke closes skid or leaves a chat by accident. ctrl+c never drops text without a way to get it back. no navigation key wipes typed text.
- **G4** the five courtesies.
- **G5** `internal/sessionui` gets smaller.
- **G6** the doherty threshold holds: every key reaches a frame within 400 ms, and typing is no slower than on main.

non-goals:

- configurable keys or a vim mode;
- a kill ring, yank-pop, or yanking across fields;
- select-all (ghostty owns cmd+a);
- double-click word select, or shift+click (ghostty keeps it);
- android, or native panes (`skid enter`);
- @file mentions, context readings, or `$EDITOR`;
- fuzzy matching outside the palette;
- CJK word segmentation;
- re-probing the theme, or changing ghostty's config;
- OSC 9;
- esc closers that drop text, which are tracked in [closers drop text](issues/closers-drop-text.md).

## the channel

keys travel from ghostty on macos, with its default config, through the compositor's tmux (`extended-keys always`, csi-u) to ultraviolet. two consequences follow:

- tmux reads super as meta, so a cmd chord that ghostty does not consume arrives as alt;
- kitty flags do not get through tmux.

source: [text editing keys](issues/text-editing-keys.md).

| press | skid sees |
|---|---|
| cmd+⌫ | `ctrl+u` |
| cmd+← / cmd+→ | `ctrl+a` / `ctrl+e` |
| option+⌫ | `alt+backspace` |
| option+← / option+→ | `alt+b` / `alt+f` |
| ctrl+⌫ | `ctrl+h` |
| shift+option+← | `alt+shift+left` |
| cmd+z, when ghostty has nothing of its own to undo | `alt+z` |
| cmd+shift+z | `alt+shift+z` or `alt+Z` (J0 settles it) |
| cmd+c / cmd+x, when ghostty has no selection | `alt+c` / `alt+x` |
| cmd+i | `alt+i` |
| ctrl+/ | `ctrl+_` or `ctrl+/` (J0 settles it) |
| ctrl+- | `ctrl+-` |
| shift+enter, option+enter, ctrl+j | `shift+enter`, `alt+enter`, `ctrl+j` |
| cmd+shift+← | physical capture pending. derived bytes become a literal suffix in the current compositor ([issue](issues/cmd-shift-left-literal.md)) |

## target behaviour

### 1 · field keymap

a field claims the chords below while it has focus, and nothing else sees them. a `line` field is one row. a `lines` field wraps and takes newlines.

| intent | chords | line | lines |
|---|---|---|---|
| type | any key with text; paste | ✓ (newlines become spaces) | ✓ |
| grapheme left / right | `left` `right` | ✓ | ✓ |
| word left / right | `alt+b` `alt+f` `alt+left` `alt+right` `ctrl+left` `ctrl+right` | ✓ | ✓ |
| row start / end | `ctrl+a` `ctrl+e` `home` `end` | ✓ | ✓ |
| row up / down | `up` `down` | owner's | ✓ |
| extend selection | `shift+` any motion above; `alt+shift+left/right` | ✓ | ✓ |
| delete back / forward | `backspace` `delete` `ctrl+d` | ✓ | ✓ |
| delete word back | `alt+backspace` `ctrl+h` | ✓ | ✓ |
| delete word forward | `alt+d` `alt+delete` | ✓ | ✓ |
| delete back to whitespace | `ctrl+w` | ✓ | ✓ |
| kill to row start / end | `ctrl+u` `ctrl+k` | ✓ | ✓ |
| yank | `ctrl+y` | ✓ | ✓ |
| undo / redo | `ctrl+_` `ctrl+/` `ctrl+-` `alt+z` / `alt+shift+z` `alt+Z` | ✓ | ✓ |
| copy / cut selection | `alt+c` / `alt+x` | ✓ | ✓ |
| newline | `shift+enter` `ctrl+j` `alt+enter` | — | ✓ |
| collapse selection | `esc`, only while a selection exists | ✓ | ✓ |

### 2 · units and rules

**atom.** the caret moves over atoms. an atom is one grapheme cluster or one chip (a citation, pull request or review comment). positions run from 0 to n.

**word.** every atom has a class: space, word (letter, mark, digit, `_`), punctuation, or chip.
- word back skips space and punctuation, then one run of word atoms or one chip. word forward mirrors it.
- `src/utils/foo.ts` is four words.

**whitespace back (ctrl+w).** skip spaces, then every non-space atom.

**visual row.** the owner's layout gives each position a cell.
- at a soft wrap, one index has two places. `Cursor.End` puts the caret at the end of the upper row.
- `ctrl+e` and `end` set `End`; any other motion clears it.

**kills.**
- ctrl+u deletes from the row start to the caret. at a row start it deletes from the start of the row above, so repeated presses keep going.
- ctrl+k mirrors it. at a row end it deletes to the end of the next row, newline included.

**vertical motion.**
- up and down keep a preferred column.
- in `lines`, up on the first row goes to position 0. up at 0 is an `Edge`, which the owner handles. down mirrors this.

**selection.**
- typing, paste, yank and every delete replace a selection.
- a delete from the kill group also puts the selection in the kill slot.
- a plain motion collapses a selection to its near edge.

**kill slot.**
- ctrl+k, ctrl+u, ctrl+w and the word deletes fill it.
- consecutive kills join: a backward kill prepends, a forward kill appends.
- ctrl+y inserts the slot. the slot never touches the system clipboard.

**undo.**
- a step is one splice plus the cursor before it.
- typing joins one step until a space ends the word, and consecutive single backspaces join.
- depth is 100. a new edit drops redo.
- the `Memory` keeps the doc exactly as its newest step left it. **before any record, join, undo or redo, the doc must equal that doc. if it does not, both stacks and the selection are dropped first.**
- this rule alone keeps undo from erasing another client's words ([invariants](#invariants-and-models)). it needs no hooks into revisions.

**copy and cut.**
- they put the selection on the clipboard through the existing `windowStatus.copy`.
- chips copy as their visible label.
- with no selection, they do nothing.

### 3 · routing

1. a modal that owns the keys gets them first, as today.
2. the owner may intercept typed triggers before the field sees them:
   - `/` and `#` on an empty draft (`passages_editor.go:1212-1219`);
   - `/` during a provider switch (`passages_view.go:1107`).
3. the focused field gets every claimed chord, and the chord stops there.
   - `textedit.Claims(mode, key)` is the single list of claimed chords.
   - `preparePromptHistory` (`passages_history_cycle.go:101-126`) admits exactly that set. otherwise a claimed chord would end a preview and then edit the parked draft.
4. the owner gets everything else: enter, tab, esc with no selection, ctrl+c, ctrl+g, and its list keys.

an owner binding on a claimed chord is dead, and the cut deletes it. today the reader runs `shortcut()` before `editKey` (`passages_view.go:1147`). the field moves ahead of it.

### 4 · moved chords

the field takes these chords from actions. the designer assigns the replacements, and every action stays in the palette.

| today | where | proposed |
|---|---|---|
| option+f (attach, restore input files) | composer, answer and work forms, hints in 12 places | `ctrl+o` |
| option+c (compaction / fresh toggle) | composer address row | `ctrl+t` |
| option+x (withdraw pending edit) | composer pending row | `ctrl+x` |
| option+enter (retry pending, check side chat) | composer | palette; the row names `ctrl+g` |
| ctrl+right (focus held selections) | composer | `ctrl+p` |
| alt+i (dismiss the answer, with its text). it is cmd+i's twin | answer (`passages_view.go:1134`) | designer. inspect-pending keeps alt+i, since opening it is harmless |
| alt+d (dismiss question) | message question | designer |
| alt+s (send with files, skip) | answer form | designer. cmd+s arrives as alt+s |
| ←/→ cycle choices | parent query (`parent.go:184`), new-thread model (`create_defaults.go:565`), child model (`passages_child.go:621`) | designer; ↑/↓ where free |
| ↑/↓ clear the answer note | answer (`passages_controls.go:345-361`) | still move the choice, but keep the note |
| ctrl+a, ctrl+w (attach file, capture window) | new-session prompt | designer |
| ctrl+e, ctrl+a, ctrl+w (settings, keep path, new worktree) | new-session form | designer |
| ctrl+a (automatic title) | rename | designer |
| ctrl+y, ctrl+d (copy path, use folder) | worktree picker | designer |
| ctrl+w (watch pr) | pull picker | designer |
| ctrl+y (copy sign-in link) | work confirm | designer |
| ctrl+u "clear" | ten fields | deleted: the field's own ctrl+u does it |
| ctrl+d detach | browser visits | stays on the bare list |
| ctrl+v "next paste stays inline" | composer, answer form, new-session prompt | deleted (C6) |

**free in the reader:**
- `ctrl+o`, except in the workspace picker, which keeps its own;
- `ctrl+t`, `ctrl+x`, `ctrl+b`, `ctrl+p`;
- F1–F12;
- the palette.

**taken in the reader, and staying:** `ctrl+g f l s r n z`, `ctrl+up`, `ctrl+end`, and `alt+` i o q t u # , . 1–9.

**rule:** an alt+letter action must be harmless when its cmd twin fires it.

### 5 · ctrl+c and esc

today ctrl+c in the reader becomes esc (`passages_view.go:1018`). these ladders replace that. the first match wins.

**reader**

1. a query surface (palette, pickers, input-history search, diff base) or a menu: close it. query text is disposable.
2. a focused entry field with text, outside the main composer: clear it. cmd+z restores it while the surface stays open.
3. a focused entry field that is empty: close the surface, but only if none of its fields holds text and it has no staged files. otherwise show the receipt "esc closes".
4. a running turn: interrupt it. the draft stays.
5. a main draft with text: stash it, then clear it, through the ctrl+s path (`keepDraft`, `passages_stash.go:305`).
   - if this client's draft edit is outstanding, wait for its exact receipt. a different draft, editor, or writer cancels the stash and keeps the draft. if the stash itself refuses, the draft stays and the receipt says why.
   - any other composer scope (follow-up) is cleared as one undo step.
6. an empty composer: show "ctrl+c again leaves". a second press within 1 s leaves the chat.

**browser**

1. a fold with a focused field that has text: clear the field.
2. a fold whose fields are all empty and that has no staged files: close it. a fold that still holds text shows "esc closes" instead.
3. session search with text: clear it.
4. nothing busy: show "ctrl+c again quits". a second press within 1 s quits.

ctrl+c never clears attachments.

esc in the reader keeps today's order (`passages_view.go:1160`), with two additions: a selection collapses first, and after the last rung a running turn is interrupted. the idle double-esc (`focusMessage`) is unchanged.

### 6 · mouse

- a press inside a field's text focuses the field and places the caret.
- a drag extends the selection from that anchor. a drag past the field's edge clamps to the field.
- skid keeps one selection at a time. starting a field selection clears the transcript's (`p.book` anchor, `p.copy`), and the reverse.
- shift+click belongs to ghostty.
- fields register hit rectangles during paint, alongside today's button hits (`passages_paint.go:596`, `pointerKind` in `view.go:39`).

### 7 · caret, scroll, selection paint

- every focused field reports its caret cell. the frame turns that cell into `tea.Cursor`: a steady gold bar, as the composer shows today.
- no field paints a caret glyph. this deletes `passages_action_form.go:300`, `passages_transcript.go:137-151` and `code_quote.go:433`.
- an unfocused field paints no caret.
- a `line` field keeps a horizontal `scroll` and moves it by the least amount that keeps the caret in view. a `lines` field does the same with rows.
- a selection paints inverse. a chip inside a selection paints inverse as a whole.

## architecture

```
cmd/skidbladnir ─▶ sessionui (shell: owners, paint, i/o) ─▶ textedit (pure core) ─▶ api (segment type), uax29 graphemes, bubbletea key type
```

### `internal/textedit` · the core

the core is pure: no i/o, no clock, no globals.

`Memory` is a value:
- the core never mutates a `Memory` it was given;
- the owner keeps the returned `Memory` only when it applies the result, so a refused edit leaves no step behind.

```go
// Atom is one grapheme cluster or one chip. Only the constructors make atoms.
type Atom struct{ g string; chip *api.ReviewSegment }
func Grapheme(g string) Atom
func Chip(s api.ReviewSegment) Atom // s.Text == nil
func (a Atom) Text() (string, bool)
func (a Atom) Segment() (api.ReviewSegment, bool)

type Doc []Atom
func Plain(s string) Doc
func FromSegments(s []api.ReviewSegment) Doc
func (d Doc) Segments() []api.ReviewSegment    // adjacent graphemes join one text segment
func (d Doc) String(label func(api.ReviewSegment) string) string
func Same(a, b Doc) bool                       // chips compare as passageSameSegment does today

type Mode int // Line, Lines
type Cursor struct{ Caret, Anchor int; End bool } // Anchor == Caret: no selection
type Cell struct{ Row, Col int }
type Layout []Cell // len(doc)+1 cells

type Memory struct{ /* last Doc; undo, redo []step{splice, inverse, before Cursor}; kill Doc; run; column */ }

// Result is a sealed union.
type Result interface{ result() }
type Ignored struct{}                                       // unclaimed: the owner handles it
type Moved struct{ To Cursor }
type Edited struct{ Start, End int; Insert Doc; To Cursor } // replace doc[Start:End]
type Cut struct{ Edited; Text Doc }
type Copied struct{ Text Doc }
type Edge struct{ Down bool }                               // lines: past the first or last position

func Claims(mode Mode, k tea.Key) bool
func (m Memory) Key(mode Mode, d Doc, at Cursor, layout func() Layout, k tea.Key) (Memory, Result)
func (m Memory) Insert(mode Mode, d Doc, at Cursor, text Doc) (Memory, Result) // paste, owner-typed text
func (m Memory) Press(d Doc, at Cursor, l Layout, c Cell, extend bool) (Memory, Result)
func (m Memory) Clear(d Doc) (Memory, Result)                                  // ctrl+c: one undoable edit
func (m Memory) Fresh(d Doc) bool                                              // d is what this memory last produced
```

contract:

- **preconditions:** `0 ≤ Anchor, Caret ≤ len(d)`, and `layout()` returns `len(d)+1` cells.
- **postconditions:**
  - every result position is in bounds for the doc it applies to;
  - `Ignored` returns `m` unchanged;
  - `Key` returns `Ignored` exactly when `!Claims(mode, k)`;
  - undo and redo results are minimal splices.
- `layout` is called only for row, vertical and wrap-end motion, so typing never builds a layout.

files:

- `doc.go`: atoms, conversions, equality;
- `keys.go`: `Claims`, and chord to intent;
- `motion.go`: units and rows;
- `edit.go`: `Memory`, undo, kill, results.

### `internal/sessionui` · the shell

**`field.go` (new).**
```go
type field struct {
	doc    textedit.Doc
	at     textedit.Cursor
	mem    textedit.Memory
	mode   textedit.Mode
	scroll int
	max    int
	accept func(string) bool
}
```
- methods: `key`, `paste`, `press`, `clear`, `text() string`, and `paint(width, rows) (lines []string, caret *Cell, hits rect)`.
- an edit whose result exceeds `max` (in each surface's current unit) or fails `accept` is refused whole, exactly as today's per-surface checks refuse it.
- every non-composer surface holds a `field` in place of its string (table below).

**composer adapter (`passages_editor.go`).**
- text stays in the journal.
- `editorText()` (:483) also returns its owner's process state, `composerField{mem textedit.Memory; anchor int; end bool}`. this state lives in the view and is never persisted. there is one slot each for main, note and follow-up.
- the child slot remembers which `*passageChildDraft` it belongs to, and starts fresh when that changes.
- the history preview has no slot, so undo there is `Ignored`.
- a `Memory` therefore serves exactly one owner. the value guard covers foreign edits within an owner, never across owners.
- `editKey` builds `FromSegments(*segments)`, calls `Key`, and applies `Edited` through `replaceEditor(start, end, insert.Segments())`. it keeps the new `Memory` only if `replaceEditor` accepted the edit.
- `composerSelection` (`passages_paste.go:18`) gives way to `anchor`.
  - `anchor` and `end` are honoured only while `mem.Fresh(doc)`.
  - `observeEditor`'s clamp (:482) covers the caret.
- `movePrompt`'s column search becomes the core's vertical motion, and an `Edge` opens the history cycle.

**paint.**
- `paintPanel` (`passages_panel.go:188`) returns the focused panel field's caret.
- `stagePaint.caret` (`passages_paint.go:19`) takes either the composer's caret or the panel's.
- the browser's `foldLines` returns the focused field's cell. `paint()` offsets it by `foldAt`, and `View()` sets `view.Cursor` when the browser owns the keys (`view.go:437`).

**app chords.** `passages_keys.go` (new) names each moved chord once, and both hints and dispatch read the constant. today `option+f` is spelled out in 12 strings.

| surface | mode | limit, accept |
|---|---|---|
| composer: main, note, follow-up, child question | lines | `api.PromptTextLimit`; a paste of 32 KiB or more becomes a file |
| child model, child directory | line | as today; now also accepts paste |
| action form values | line (`queue.edit`: lines) | as today |
| transcript find / export / feedback | line | 1,024 B / 4,096 B; no control characters |
| thread-reference, pull, workspace pickers | line | 256 B, 2,048 runes, 4,096 B; no control characters |
| input-history search, palette, diff-base search | line | as today; diff base now also accepts paste |
| message question fields | lines | as today |
| callback answer note | line | as today |
| plan save path | line | 4,096 B; horizontal scroll replaces the hard wrap at `/` |
| code-quote note | lines | as today |
| attachment paths | lines (one path per row) | no NUL |
| snooze | line | ≤16 characters; `0-9 - : space` only |
| project action name / command | line / lines (enter inserts a newline in command, as today) | as today |
| saved search, session search, worktree search, parent query | line | 256 B where capped today; saved search now also accepts paste |
| rename, group, lost draft | line | as today |
| new-session filter, name, paths | line | as today |
| new-thread model, effort, window | line | as today |
| usage prices (5) | line | field 0 locked when `existing` |
| bulk wake | line | ≤16 runes; gains the backspace it lacks today |

### consolidation and deletions

- **edit switches.**
  - the private edit switches in about 28 surfaces go, with their 29 backspace sites and ten ctrl+u clears.
  - `editText`'s fold switch (`keys.go:30-87`) becomes `activeField() *field`.
- **field painting.** five ad-hoc painters become `field.paint`:
  - `trimField`'s focused branch;
  - `sessionFormField`'s tail;
  - the action form's byte window;
  - the attachment path's `TruncateLeft`;
  - the plan path's hard wrap.
- **composer helpers.** `passageSegmentSize`, `passageSplit`, `passageJoin` and `passageSameSegment` move into `textedit`. their sessionui copies go.
- **paste.** `pasteComposer` and `pasteInitialPrompt` share one pure `pastePlan(text, limits)`, which returns inline or file.
- **ctrl+c.** the ctrl+c→esc conversion (`passages_view.go:1018-1021`) goes.
- **ctrl+v.** two ctrl+v handlers, three `plainPaste` fields and five readers of them go (C6).

## courtesies

| | behaviour | seam |
|---|---|---|
| C1 title | the outer title reads `2 need input · <focused session> · skid`. it is written only when it changes. while a native visit is presented, skid names the visited session | the compositor's title option is independent of pane-title acknowledgements. the rail uses the same rank as the needs-input list. J7 checks a literal `#` survives |
| C2 links | bare `http(s)` and `www.` urls become OSC 8 links. emails do not | add `extension.Linkify` (`passage_markdown.go:49`, goldmark 1.8.7). for a mid-line url, linkify's `Pos` sits on the trigger byte (space `*` `_` `~` `(`), so `AutoLink` (~348-356) starts after it; `<` marks the angle form. `webTarget` stays the gate |
| C3 new below | `ctrl+end 2 new below`. the count includes new prompt and reply blocks. when the latest page no longer overlaps the window, it shows `ctrl+end new below`. zero shows the ordinary live action | the reader counts the suffix after the newest proved overlap and caches the count while painting |
| C4 palette | rows show their key. ranking: exact name first, then a fuzzy subsequence match on the name, then the label. ties keep the list order | `passageCommand` gains `key`, read from `passages_keys.go`. a new `fuzzy.go`, about 40 lines. only the name part of `name arg` is matched (`passages_shortcuts.go:188`) |
| C6 image | ctrl+v in the composer or answer form attaches the clipboard image. over ssh, the receipt says why not. a paste of 32 KiB or more still becomes a file | `pickClipboardImages` (`clipboard_image.go:60`), which the composer picker cannot reach today. delete `plainPaste` everywhere |

## invariants and models

| id | invariant | how it is held |
|---|---|---|
| I1 | undo, redo and joined typing never erase another writer's committed atoms | the value guard on every memory operation (§2). [FieldUndo](models/FieldUndo.tla) passes: 2,772,685 distinct states. two controls break it, each in 7 states. [no guard](models/FieldUndoNoGuard.cfg): type twice, the other client commits, a conflict adopts its draft, undo restores the stale snapshot, and the flush erases. [no join guard](models/FieldUndoNoJoinGuard.cfg): typing extends a step recorded before the adoption |
| I2 | they never revive an atom another writer deleted, unless this view's own delete, undo or redo removed it too | the same guard. it compares values, so a coincident removal counts as this view's own, and undoing it restores the atom. TLC found both coincidences (one by a delete, one by an undo) before this exception was written down |
| I3 | with no other writer, the guard never refuses this view's own steps | FieldUndo `OwnStepsUsable` |
| I4 | a `Memory` serves one editor owner | by construction (see the shell): one slot per owner, and the child slot is keyed by draft identity |
| I5 | a claimed chord never reaches an owner | `Claims` decides both `Key` and preview admission, and the field runs ahead of `shortcut()` |
| I6 | skid has at most one selection, either in a field or in the transcript | starting one clears the other |
| I7 | ctrl+c never drops text without a way back | a main draft is cleared only after a durable stash; every other clear is an undo step; ctrl+c closes only a surface with no text and no files |
| I8 | cursor positions stay within `0..len(doc)` | the `textedit` postconditions, plus `observeEditor`'s clamp |
| I9 | the second cancel applies to the same surface within its one-second lease, and a stash clear has a durable copy | [DesktopCancel](models/DesktopCancel.tla) checked 1,280 distinct states. removing the scope guard fails in 68 states. clearing before save fails in four |

state machines made explicit:

- `Memory`: the newest doc, the open typing run, the kill direction, the preferred column;
- the undo and redo stacks;
- selection ownership;
- the two-press arm for leave and quit, which expires 1 s after the first press.

the ctrl+c and esc ladders are priority tables (§5), not machines.

the models were checked with TLC 2.19 (tla2tools v1.8.0) in docker. this view has atoms {a1, a2}, the other client {b1, b2}, and both insert and delete; stack depth is 3. that makes it a bounded check, not a proof. to rerun, from `docs/models`: `java -cp tla2tools.jar tlc2.TLC -config X.cfg FieldUndo.tla`.

## lanes

- in each phase, every file belongs to exactly one lane.
- each lane pairs an engineer with a content designer. the designer writes the lane's words table (hints, receipts, key rows) before code, and signs off the frames after.
- the owner approves the moved-chord table before B0 lands.

| phase | lane | files | designer defines |
|---|---|---|---|
| A | L1 core | `internal/textedit/*` (new) | — |
| B0 | L0 seams | `field.go` (new), `passages_keys.go` (new), `passages_panel.go` (caret return), `view.go`, `fold.go`, `pointer.go` (caret and hit plumbing), `passages_view.go` (routing order, ladders) | the moved-chord table, ladder receipts |
| B | L2 composer | `passages_editor.go`, `passages_paste.go`, `passages_history_cycle.go`, `passages_shortcuts.go`, `passages_contract.go`, `passages_paint.go`, `passages_stash.go`, `fresh_context.go` | composer hint words, the address-row toggle |
| B | L3 reader fields | `passages_action_form.go`, `passages_child.go`, `passages_transcript.go`, `passages_thread_references.go`, `passages_pull_requests.go`, `passages_workspace.go`, `passages_history.go`, `passages_message_question.go`, `passages_controls.go`, `passages_plan.go`, `code_quote.go`, `checkout_diff.go`, `checkout_diff_base.go`, `passages_attachments.go`, `passages_attachment_queue.go`, `passages_work.go`, `passages_activity.go`, `conversation_lifecycle.go`, `project_actions.go` | per-surface key rows |
| B | L4 browser | `keys.go`, `rail.go`, `create*.go`, `metadata.go`, `parent.go`, `usage_prices.go`, `action_details.go`, `browser_saved_actions.go`, `conversation_triage.go` | browser form key rows |
| C | C1–C4, C6 | per the courtesy table | title words, new-below words, palette key column, image receipts |
| D | L5 integration | the docs that name moved chords (`managed-terminal-controls.md`, `managed-composer.md`, `design-language.md` §17, `terminal-passages.md`, `architecture.md`, `managed-session-references.md`), `codebase-map.md`, the issue records | — |

B0 is serial and small. it lands every shared seam while keeping today's behaviour, so afterwards L2, L3 and L4 share no file. L2 owns the child's composer scope through `editorText`; L3 owns the child's model and directory fields. each lane updates the hints in its own files from `passages_keys.go`.

prs stay small:

- L1: two (doc and motion, then memory);
- B0: two (field and paint, then routing and ladders);
- L2: two;
- L3: one per four surfaces;
- L4: two.

## method and acceptance

each lane works red, green, refactor with dev-server's `scripts/rehearse-worktree` on macbook.

- **rig:** the real gateway, signed claude and codex, and a private pty that writes ghostty's bytes (see the channel) into the compositor.
- **probe:** reads the outer grid with styles, the pane's cursor and the outer title.
- **order:** write the failing journey first.
- **tests:** the journeys are the only tests, and all of them are deleted after the cut (D13).
- **evidence:** keep named evidence outside scratch, reopen and hash it, and report fixture teardown separately.

| | journey | lane |
|---|---|---|
| J0 | on the mac, capture ghostty's real bytes for every row of the channel table. the unverified rows settle here | L1 |
| J1 | composer, every keymap row: send the bytes, then compare the host draft's exact segments and the pane's cursor cell. covers atomic chips, soft-wrap row ends, kills that repeat, and the preferred column | L2 |
| J2 | shared draft: a second client inserts and deletes during a local typing run, an undo and a redo. nothing it wrote leaves, nothing it deleted returns, and when it stays out the view's own undo stays exact. a child opened after a ctrl+c clear undoes nothing into the child | L2 |
| J3 | routing: option+→ moves a word and opens no picker. cmd+c and cmd+x on a composer selection copy (observe OSC 52) and cut; nothing toggles or withdraws. alt+backspace during a history preview edits the preview | L0, L2 |
| J4 | every surface in the field table: type, word-delete, undo, click, drag, paste. the real cursor sits at the caret, and no glyph caret is painted | L3, L4 |
| J5 | ctrl+c ladders, both columns of §5: an answer with text clears, then shows "esc closes". a stash refused while offline keeps the draft. four quick presses leave only after the armed second press | L0, L2, L4 |
| J6 | esc with a popup open and a turn running: the first esc closes the popup, the second interrupts | L0 |
| J7 | C1–C4, C6: title text for a session name containing `#`; a mid-line bare-url OSC 8 with exact offsets; `↓ n new` and `↓ new`; the palette key column and ranking; a png on the clipboard attaches | C |
| J8 | latency: ten samples each of a typed character, word delete, undo, click and drag, in a 2,000-row chat at 200×60 and again with a 120,000-character draft. every maximum under 400 ms with probe uncertainty; the typed character's p95 no worse than main in the same rig. publish all samples | all |
| J9 | size: lines and branches added and deleted per lane against `2b141af9`, with the baseline functions named | L5 |
| — | owner check on the mac in real ghostty, about two minutes, ten chords: cmd+⌫, option+←/→, option+⌫, ctrl+⌫, cmd+z, cmd+shift+z, cmd+c/x on a selection, ctrl+v image | L5 |

after the journeys:

1. run `scripts/check` on the joined revision, refactor, and rerun.
2. an adversarial opus review of the joined revision covers routing, undo and the ladders.
3. hard cut: the old editors, toggles and aliases are deleted in the same prs, and nothing is kept for compatibility.

**size, honestly.**
- the per-surface editing branches shrink to one delegation each. they are:
  - 29 backspace sites;
  - ten ctrl+u clears;
  - about 28 append and insert switches;
  - three hand-rolled overflow painters.

  that part can plausibly reach 5×.
- new code: the core adds about 500 lines outside `sessionui`, and `field.go` about 150. carets, hit-tests, scroll, ladders and four courtesies add more inside `sessionui`.
- a net-negative `sessionui` is a goal that J9 measures, not a promise. part of any reduction is relocation into `textedit`, and J9 reports that separately.

## trade-offs

**rows and words**
- visual-row kills differ from readline in long paragraphs.
- ctrl+h never means backspace.
- a run of CJK text counts as one word.
- cmd+shift+← still needs a physical capture. ghostty keybind changes are out of scope.

**undo**
- undo resets on any foreign edit to the same draft, when a field closes, and on restart.
- if another client deletes the same text you deleted, your undo can restore it: value equality cannot tell the two deletions apart.
- each step costs one O(draft) comparison per key, which matters in a 120,000-character draft. J8 measures it.

**ctrl+c**
- clearing a main draft goes through the stash, so it shares the stash's 100-entry limit and its refusals.
- ↑ recall of cleared drafts is gone.
- leaving a chat and quitting each take a second press.

**ghostty's cmd keys**
- cmd+z reaches skid only when ghostty has nothing of its own to undo.
- cmd+a selects the whole terminal.
- shift+click selects in ghostty, not in skid.

**moved chords**
- alt+letter actions, ctrl chords in forms, and ←/→ choice cycling all move, so muscle memory has to be relearned.
- ctrl+v no longer forces a large paste inline.

**fields and courtesies**
- the plan path no longer wraps at `/`.
- a focused field changes the terminal cursor shape.
- the title hides the visited agent's own title.
- the new-below count counts blocks, not words, and loses the number beyond one page.

**tests**
- with every test deleted, keymap and undo regressions are caught only by review and the owner's chord check.

## open items

1. physical J0 bytes for cmd+shift+z, cmd+shift+←, ctrl+/ and ctrl+-.
2. [physical and managed pty acceptance](issues/desktop-polish-live-acceptance.md), including short-draft typing parity.
3. [child-question file delivery](issues/desktop-paste-file-scope.md) and [the source-size goal](issues/desktop-polish-size.md).
4. the status bar now owns rename, group, and parent selection. its fields use the shared editor and undoable ctrl+c. [the bar's custody changes still discard text](issues/closers-drop-text.md), and the old lost-draft field was retired with its fold.

on the mac, `81c4311e` passed the full go suite, the temporary desktop journeys, `scripts/check verify host`, and real tmux fixtures for browser cancellation and title transport. `e380568f` passed the signed codex 0.174 writer probe and a 17-sample process/socket audit.
