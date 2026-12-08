# bottom-align the settled shelf

the [window notices contract](desktop-window-notices.md) governs status, catalog warnings and footer geometry. the shelf placement below remains current.

desktop terminal browser · implementation plan · source baseline `v0.39.0` (`d90e4630`).

## target

live work starts at the top. the compact settled section rests at the bottom of the list body whenever the entire list fits. the intervening blank lines disappear first as work arrives. this applies to the full browser and left rail in all, group and session-search views.

| state | content designer’s acceptance examples |
|---|---|
| folded | `▸ settled-solid 0` means complete and empty. `▸ settled-solid 3+` means three verified matches with incomplete coverage. omit the number when coverage is incomplete and zero are verified. omit the group suffix in fleet scope. |
| expanded | keep the heading selected. it rises to make room for up to ten closed chats, newest settlement first, with existing titles and right-aligned ages where width permits. with twelve matches, `show 2 more` continues in the same group and closed-only history. existing cached results land on chat eleven. delayed results retain their activation guard. escape returns to the invoking row by key. |
| partial or pending | catalog warnings appear in window status for the visible list. inspect writer uncertainty with `f2` and choose `show saved chats` to open scoped settled history with closed-only off. pending changes stay above the gap. |

one down-arrow from the final row above the gap selects the heading. blank cells have no target. space previews a saved chat, enter uses its existing verified open. with only the shelf present, it still rests at the bottom. full history uses ordinary top-down placement. needs-input still shows pending changes. the family overlay, git inspector and android have independent layouts.

## implementation boundaries

1. **row order — catalog and navigation.** in `internal/sessionui/browser_saved.go` and `navigation.go`, order the keyed list as follows — drafts and live tree, pending changes, compact settled heading, disclosed children and continuation. construct pending rows once. preserve full-history order and search’s invoking group. identify the boundary with the existing `browserRowKey` for source `settled`. after removing any previous guest, clamp insertion of a retained live guest to the live block, before pending changes or settled. keep its identity even if that moves its index.
2. **coordinates — browser viewport.** in `internal/sessionui/layout.go`, use `tableViewport` and `[]tablePlacement` (index, line, optional heading). only the compact browser with a settled row and `m.fold.kind == foldNone && m.fold.lost == nil` gets the rule below. help needs the spare lines and a preview owns its footer. `session.go` stores the resulting `frame.top`; painting must use that same viewport decision. leave the shared table primitive usable by the family overlay.
3. **input — existing browser adapters.** `tableLines` paints the placements. `view.go`, `pointer.go` and `pane_paint.go` derive hit targets and pane controls from the same spans. navigation walks existing keys. preserve release-time target validation, selection reconciliation on refresh and the initial all-view choice of the first live row. layout performs no i/o.

**placement.** let `h` be available body lines after chrome and usage. a zero-height body paints zero rows. use the actual placer, including section headings and spacing.

- **fit.** when all rows placed from zero fit, use top zero. if prefix and shelf occupy `p,s` lines, translate suffix row and heading coordinates by `h−p−s` (leave absent heading sentinels alone). the resulting intervals are prefix `[0,p)`, inert gap `[p,h−s)`, shelf `[h−s,h)`. they prove order, distinct targets and bottom alignment for arbitrary heights. exact fit adds zero lines.
- **overflow.** use ordinary cursor-following placement with zero gap. if it reaches the last logical row with unused lines beneath, backfill earlier rows. try starts from `max(0, len(rows)−h)` through the ordinary top; take the first whose layout still reaches the last row. the ordinary top qualifies, the cursor stays in view, and every earlier feasible row is recovered. a heading plus its row may require two lines when only one is free. if the final row is offscreen, keep the user’s position.

**state.** toggle changes disclosure, resize changes capacity, refresh replaces keyed rows. history entry saves the invoking key and escape restores it when present. the existing cursor and scroll origin persist. the gap is derived. tlc models row membership, disclosure, focus, scroll origin, fold and height; it checks reachability, ordering, hit identity and geometry. proof, bounds and replay commands are on macbook in `~/.local/state/dev-server/evidence/settled-shelf-design/proof.md`. real headings, lost-key recovery, input delivery and timing require live checks.

**cutover and trade-offs.** use one placement path and the existing typed keys. wire, storage, settings, catalog reads and writer ownership need no changes. git supplies the spacing precedent; its truncation policy belongs to git. settled can scroll offscreen under pressure. expansion or a late catalog result can move its heading. an open fold temporarily releases the gap so help can use that space. the window status row explains incomplete coverage even when the shelf is folded. remove displaced logic and count net production lines and branches across the change. fivefold savings have no established baseline here.

## historical implementation gate

one small pr. on macbook use dev-server’s `scripts/rehearse-worktree`, a private tmux server, disposable sessions and catalog fixtures. write temporary end-to-end journeys through the actual `skid` entry point. capture the outer terminal grid.

1. **red.** assert the folded shelf occupies the final available body line in a sparse frame. separately assert pending recovery precedes the heading. show both assertions failing on the base.
2. **green.** check both browser widths, folded and expanded, exact fit, one row over, one available line, then grow after scrolling. also grow a 30-row list from 10 to 20 body lines with its last row selected. require rows 11–30 for single-line entries. check the heading and first loaded child on expansion with two lines. include group headings, help, preview and usage band. verify one-step navigation, inert gap, moved disclosure, and no activation of a replacement between press and release.
3. **preservation.** exercise a retained live guest, partial count and warning, pending recovery in needs-input, and scoped history continuation/return. delay a catalog reply. meaningful local feedback must appear before it completes.
4. **refactor.** remove duplicate placement or content logic. rerun the journeys and existing `browser_settled_test.go`. measure input to first matching visible frame for movement, disclosure, resize and return. take ten samples per applicable path with monotonic timestamps and ≤10 ms frame polling. the observed maximum plus sampling uncertainty must be **under 400 ms** for every path. time remote completion separately.
5. **finish.** after final green delete the new temporary tests. this trades permanent geometry coverage for retained model and replay evidence. keep the existing suite. save named frames, inputs, timings and fixture recipe outside scratch, reopen and hash them. the inner run removes its fixtures. report evidence verification and teardown separately.
