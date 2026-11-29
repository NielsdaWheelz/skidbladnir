# put the browse disclosure beside the session name

on 2026-11-29 a live 215-column browse pane showed `▸▸` on a working session
with hidden children. the working sign and the disclosure read as one symbol.
a fixed disclosure column also separates nested arrows from their names. a
trailing arrow would wander with the length of each name.

```text
today                   proposed
▌▸▸ jarvis              ▌▸ ▸jarvis
 ?▾ skid                 ? ▾skid
 ·▸   hover · macbook    ·   ▸hover · macbook
 $  notes                $  notes
```

## row contract

at widths of eight columns or more, the browser and its 28-column rail put
the selection marker in cell 1, status in cell 2 and a blank in cell 3.
the disclosure occupies cell `4 + indent` and the name starts at `5 + indent`.
indent two cells per visible tree level, capped at `max(0, name_width − 3)`,
where `name_width` is the measured name column in terminal cells.

a row with children available in this view shows a muted `▸` when collapsed
and `▾` when expanded. leaves, search results and needs-input rows reserve a
blank. gaining a first visible child fills that cell. the spacing costs zero
cells of the measured name width.

below eight columns, names are hidden. width one shows status alone. width
two adds the leading selection marker. widths three through seven add the
disclosure cell in column three.

clicking the arrow selects that session and toggles its children once.
clicking the visible name, including a child suffix, follows `enter`.
each control gets its own hover underline. status and padding are inert.
a press on one control released on the other activates neither.
[desktop pointer contract](../architecture.md#desktop-pointer-acceptance)

## implementation plan

1. in `tableLines`, emit the existing `1 + indent` spaces before the
   disclosure span when drawing a name. append the name directly after it.
   update the comment on `rowNameStart` (four cells). mark only the glyph
   with `pointerDisclose` and the name with `pointerAttach`. these spans
   own both click and hover.
   [row renderer](../../internal/sessionui/layout.go) · [hit testing](../../internal/sessionui/view.go)
2. update the two column-three rules alongside the renderer.
   [browser layout](../architecture.md#browser) ·
   [terminal design language](../design-language.md#17-terminal-browser)
3. run `./scripts/check verify host` on macbook and the acceptance checks
   below. retire this issue once they pass.

## acceptance

- compare the specimen in full browse and the 28-column rail. check the
  working parent in monochrome and a nested name long enough to clip. give
  `notes` a child. its `n` stays in cell 5. metadata lines up wherever its
  column fits. search and needs input show blank disclosure cells.
- resize a standalone pane from seven columns to eight on a nested parent.
  its arrow moves from cell 3 to cell 4, its name starts at 5, and cell 8
  stays blank.
- focus the browser and use disposable sessions. hover and click across status,
  separator, indentation, arrow and name. only the arrow and name respond. check the
  reserved blank on a leaf and a press on the arrow released over the name.
  clicking the first name cell of another attachable session opens it.
- select a collapsed parent with its facts closed. `space` opens facts and
  children. clicking its arrow folds the children and leaves the facts open.
