# parent and children in the session sidebar

design approved 2026-12-01. implementation is on
`feat/session-family-sidebar`. signed release and installed-desktop verification
remain open.

the desktop sidebar should let you move one session up or down from the session you are reading. the previous design removed family rows because they repeated the left rail. the rail can be folded, filtered, or pointing at another session. finding a child today can mean first finding its parent again. [earlier sidebar decision](right-sidebar.md) · [session tree](session-branches.md)

## what the user sees

the top of the 32-column sidebar while visiting `quota refresh` looks like this.

```text
 ↑ parent  release review

 feat/quota-refresh

   ~/code/skid-quota
   shared with
 · docs sweep

   children
 ? verify resets
 ▸ check old hosts  dev-server
```

- **parent.** one whole-row link above the branch. the arrow and word `parent` are quiet, the name uses normal ink, and the branch stays bold. a root costs zero rows. a known edge whose destination cannot be reached reads `parent unavailable`. a disputed or undecided edge reads `parent unresolved`. both are quiet text. outside git the link sits above the folder.
- **children.** immediately below checkout sharing, or below the folder/worktree block when there are no sharers. a quiet `child` or `children` heading precedes up to three direct children in stable rail order. use the rail's status sign, work underline when applicable, and whole-row visit target. a middle session shows both directions. a leaf in complete inventory costs zero rows.
- **identity.** add a quiet host label when a relative is on a different machine from the shown session. preserve the host qualifier when clipping long names. reuse the rail's terminal-cell measurement and manual/automatic name shortening. monochrome preserves the arrow, labels, glyphs and indentation. [terminal design language](../design-language.md#17-terminal-browser)
- **overlap.** keep the existing `shared with` membership and compression. a child in the same physical checkout appears in both lists. a child in another checkout, on another machine or outside git still appears under children. a checkout read in flight or in error has no bearing on family links. [checkout observation](../../internal/checkout/checkout.go)
- **fit.** for four or more children, make the heading actionable, e.g. `see all 7 children`, and show the first three names beneath it. when height is tight, use spare blank space first, then fold the names to that single control (`see child` for one). keep the parent link while it fits. give up family detail before displacing the branch/folder title, a conflict, checkout actions or the active managed selection. leave the git sections anchored at the bottom of the native pane. [native layout](../../internal/sessionui/side_pane.go) · [checkout footer](../architecture.md#checkouts) · [managed shelf](../../internal/sessionui/passages_paint.go)

## where the facts come from

the subject is the **shown session lifetime**. take it from the native stage or current managed reader, including after a citation jump. the rail cursor, directory, git branch, provider thread and previous reader do not establish supervision.

the child host owns its current parent. reuse the desktop tree's settled parent (`relatedParent`) and direct `children`, before filtering, search or disclosure. this already resolves current lifetimes, uniquely owned former lifetimes and cycles. reparenting moves the link on the next settled observation. a passage aside counts when it has its own skid session and parent edge. provider-only subagents, historical forks and grandchildren add no rows. checkout sharing stays in the checkout report. the existing wire data suffices. [tree construction](../../internal/sessionui/navigation.go) · [host relationship projection](../../internal/sessions/manager.go)

counts describe the latest accepted observations across the adopted roster. a routine refresh can keep a healthy sample on screen. an unobserved, failed or invalidated peer, or an undecided relationship that could affect membership, makes coverage incomplete. count each observed lifetime once. use the heading `observed children` or the control `see 4 observed children` on partial coverage. keep available names and mark retained unavailable ones as last seen. with zero observed children and incomplete coverage, omit the number and show one quiet `inventory incomplete` indication if the surface does not already carry it. an older inventory row with no settled relationship evidence cannot establish a root or complete coverage. [inventory retention](../../internal/sessionui/inventory.go) · [inventory decoding](../../internal/fleetclient/response.go)

## opening and revealing

**a name opens one exact session.** use ordinary rail admission and native/managed dispatch. on release, check the shown source, the relation and the destination's current exact pane reference against the painted control. a removed edge, replaced pane or release outside the original control cannot redirect a click. on refusal keep source, focus and selection and expose the ordinary reason. after admission, reveal a folded target or select its guest row under the existing browser rules. visiting a child from the root-only `needs input` queue goes through `all`. [sidebar click](../../internal/sessionui/side.go) · [ordinary open](../../internal/sessionui/rail.go)

**the count reveals the branch.** select the shown session in the existing rail, expose its ancestors, force its direct children open, and give the rail the keys. keep a group view when it contains the whole observed family. otherwise use `all`. leave flat search and `needs input` for `all`. preserve other disclosures and scroll only enough to show the parent and first child when they fit. a second reveal keeps the branch open. the stage keeps its visit and dimensions. revealing the branch or moving the cursor acknowledges no session. down selects a child, enter visits, and `ctrl-]` returns the stage's keys. only offer reveal when the tree can expose the branch. if that changes during activation, keep the visit and give the changed-inventory reason. [rail disclosure](../../internal/sessionui/navigation.go) · [compositor focus](../../internal/compositor/client.go)

## the managed reader

at 162 columns and above, the managed checkout shelf gets the same family order, sharing facts and destinations. `← <previous reader>` belongs beside the conversation. `↑ parent <name>` belongs above the shelf's branch. following a citation from a to unrelated b can make both available. back restores a at its prior reading position. up opens b's current parent. below 162 columns preserve the selections layout and existing reader return keys. where the narrow reader already offers a parent shortcut, give it the up arrow and structural-parent semantics. direct native `skid enter` continues to open the terminal alone. [managed layout](../../internal/sessionui/passages_paint.go) · [reader returns](../../internal/sessionui/reader.go)

- **overflow and keys.** a full-window reader has no permanent session rail. on reveal, use the wide shelf's cells for the existing session-tree list, selected and expanded at the shown session. the conversation stays visible at the same width. escape restores the shelf, selection and prior focus. narrowing below the threshold dismisses the temporary list. reuse `ctrl+right` to focus the shelf, even when only family links are present. prefer the selected citation on entry when present, allow up/down to reach the session links, and use enter to activate them. citation commands act only on citations.
- **browser entry.** the outer browser supplies its fleet observations and dispatches visits. bound every managed control to its painted cells so a shelf link cannot also activate a history link, file or citation on the same line. use the same press/release identity check as the native sidebar. [browser dispatch](../../internal/sessionui/session.go) · [reader input](../../internal/sessionui/passages_view.go)
- **direct managed entry.** standalone `skid enter` has a reader and a tty, with no compositor or resident fleet tree. feed the same projection from the fleet client's adopted roster and inventories. use the same in-place tree for overflow. open managed relatives in the reader. for a native relative, suspend reader input and give the tty to the existing terminal client. detach or failed attach restores the originating reader and terminal modes. in browser entry, return to the origin when that specific managed-to-native visit ends. ordinary rail/stage focus switches keep it live. choosing an onward visit supersedes that return. [entry points](../../internal/agentcli/run.go) · [terminal ownership](../../internal/terminalclient/terminal.go)
- **return state.** preserve the source reading position, citation history and highlight, selections, composer text and caret, note or question draft, and prior focus. settle outstanding edit and delivery replies on the reader that issued them while another session is visible. returning to an already open pane reuses its editor and draft. the next edit must save. navigation never submits or retries a message. [editor settlement](../../internal/sessionui/passages_editor.go)

## implementation order

1. expose the existing fleet tree's view-independent relationships and coverage to both renderers. reuse browser inventory when available. standalone entry supplies the same inputs. leave filters, checkout observation and admission with their existing owners.
2. implement native rows, fit and reveal. reuse rail sign/name formatting and give sharer and family clicks the same exact-target opening path. hand focus to the existing rail without retiring the stage.
3. integrate the managed shelf, history return and structural up. route exact visits and their return through each entry owner. keep delayed replies with their source reader. exercise both standalone and browser entry before treating the shelf as complete.
4. run the journeys below. update the [desktop architecture](../architecture.md#browser) and [design language](../design-language.md#17-terminal-browser) with the verified behavior. use the existing desktop release process and check a reopened installed browser and standalone reader before recording live acceptance.

## acceptance

use a disposable session family and checkout on macbook. for a detached rehearsal use dev-server's `scripts/rehearse-worktree`. keep named frames and journey results outside scratch, reopen and hash them, and record fixture cleanup separately.

| journey | pass condition |
| --- | --- |
| root → middle → leaf | a root has no up link. the middle has both directions, including a cross-host child outside git. visit the leaf and use up to return. exercise a shared child and an unrelated checkout peer. a failed git read preserves family navigation. |
| folded and filtered | put the rail cursor on a different session. exercise a group, search and `needs input`. each name opens the shown session's exact relative. with seven children the count reveals the right branch, keeps the stage visible, and gives the rail focus. only enter visits the selection. |
| uncertain and changing | a missing host or undecided relationship yields observed rows and qualified counts. check zero observations and two fully visible names with an offline host. restore the host, then exercise reparenting, a uniquely restored lifetime and conflicting former claims. replace a pane or move a child between press and release. no substitute opens. |
| geometry and input | capture native and managed frames at 161 and 162 columns, normal and short heights, and in monochrome. check one, three and four children, long names, host qualifiers, conflicts, footer actions and the selected citation. open, resize and dismiss managed overflow. adjacent cells and inactive rows do not activate a link. |
| managed round trip | repeat via the browser and direct managed `skid enter`. follow a citation from a to unrelated b with native parent n and four children. edit b's unsent draft and delay its save reply. open/dismiss overflow, then use up to visit n. deliver the reply while away. detach to b, confirm another edit saves, then go back to a's original position. also open a managed relative and refuse an unavailable native relative. no message was sent. |

run `scripts/check verify host` on the candidate. close when the candidate journeys pass and the installed desktop shows the parent link, child list, overflow and distinct back/up behavior through the applicable native, embedded managed and standalone managed entries. record unobserved entries and unavailable hosts explicitly.
