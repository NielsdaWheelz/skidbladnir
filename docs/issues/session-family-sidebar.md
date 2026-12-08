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
- **fit.** for four or more children, make the heading actionable, e.g. `see all 7 children`, and show the first three names beneath it. when height is tight, use spare blank space first, then fold the names to that single control (`see child` for one). keep the parent link while it fits. give up family detail before displacing the branch/folder title, a conflict, checkout actions or the active managed selection. leave the git sections anchored at the bottom of the native pane. [native layout](../../internal/sessionui/side_pane.go) · [checkout footer](../architecture.md#checkouts)

## where the facts come from

the subject is the **shown session lifetime**. take it from the shown session, not the selected list row. the rail cursor, directory, git branch, provider thread and previous reader do not establish supervision.

the child host owns its current parent. reuse the desktop tree's settled parent (`relatedParent`) and direct `children`, before filtering, search or disclosure. this already resolves current lifetimes, uniquely owned former lifetimes and cycles. reparenting moves the link on the next settled observation. a passage aside counts when it has its own skid session and parent edge. provider-only subagents, historical forks and grandchildren add no rows. checkout sharing stays in the checkout report. the existing wire data suffices. [tree construction](../../internal/sessionui/navigation.go) · [host relationship projection](../../internal/sessions/manager.go)

counts describe the latest accepted observations across the adopted roster. a routine refresh can keep a healthy sample on screen. an unobserved, failed or invalidated peer, or an undecided relationship that could affect membership, makes coverage incomplete. count each observed lifetime once. use the heading `observed children` or the control `see 4 observed children` on partial coverage. keep available names and mark retained unavailable ones as last seen. with zero observed children and incomplete coverage, omit the number and show one quiet `inventory incomplete` indication if the surface does not already carry it. an older inventory row with no settled relationship evidence cannot establish a root or complete coverage. [inventory retention](../../internal/sessionui/inventory.go) · [inventory decoding](../../internal/fleetclient/response.go)

## opening and revealing

**a name opens one exact session.** use ordinary rail admission and native/managed dispatch. on release, check the shown source, the relation and the destination's current exact pane reference against the painted control. a removed edge, replaced pane or release outside the original control cannot redirect a click. on refusal keep source, focus and selection and expose the ordinary reason. after admission, reveal a folded target or select its guest row under the existing browser rules. visiting a child from the root-only `needs input` queue goes through `all`. [sidebar click](../../internal/sessionui/side.go) · [ordinary open](../../internal/sessionui/rail.go)

**the count reveals the branch.** select the shown session in the existing rail, expose its ancestors, force its direct children open, and give the rail the keys. keep a group view when it contains the whole observed family. otherwise use `all`. leave flat search and `needs input` for `all`. preserve other disclosures and scroll only enough to show the parent and first child when they fit. a second reveal keeps the branch open. the stage keeps its visit and dimensions. revealing the branch or moving the cursor acknowledges no session. down selects a child, enter visits, and `ctrl-]` returns the stage's keys. only offer reveal when the tree can expose the branch. if that changes during activation, keep the visit and give the changed-inventory reason. [rail disclosure](../../internal/sessionui/navigation.go) · [compositor focus](../../internal/compositor/client.go)

## the managed reader

[one desktop frame](../desktop-frame.md) supersedes the reader's checkout and family shelf. cut 1 deletes that shelf and the title's parent link. the shared browser sidebar will bring family links back in cut 5. standalone entry remains chat-only at every width, with selections available on demand.

the chat's `← <previous reader>` is a history link, not a parent link. back restores the prior reading position, selections, drafts and focus. settle edit and delivery replies on the reader that issued them, including when another session is visible. navigation never submits or retries a message. [reader returns](../../internal/sessionui/reader.go) · [editor settlement](../../internal/sessionui/passages_editor.go)

## acceptance

use a disposable session family and checkout on macbook. for a detached rehearsal use dev-server's `scripts/rehearse-worktree`. keep named frames and journey results outside scratch, reopen and hash them, and record fixture cleanup separately.

| journey | pass condition |
| --- | --- |
| root → middle → leaf | a root has no up link. the middle has both directions, including a cross-host child outside git. visit the leaf and use up to return. exercise a shared child and an unrelated checkout peer. a failed git read preserves family navigation. |
| folded and filtered | put the rail cursor on a different session. exercise a group, search and `needs input`. each name opens the shown session's exact relative. with seven children the count reveals the right branch, keeps the stage visible, and gives the rail focus. only enter visits the selection. |
| uncertain and changing | a missing host or undecided relationship yields observed rows and qualified counts. check zero observations and two fully visible names with an offline host. restore the host, then exercise reparenting, a uniquely restored lifetime and conflicting former claims. replace a pane or move a child between press and release. no substitute opens. |
| geometry and input | capture native and managed frames at 161 and 162 columns, normal and short heights, and in monochrome. check one, three and four children, long names, host qualifiers, conflicts, footer actions and the selected citation. reveal managed overflow in the browser list. adjacent cells and inactive rows do not activate a link. |
| managed round trip | in the browser, follow a citation from a to unrelated b with a native parent and four children. verify back returns to a and the family link visits b's parent. preserve the exact draft while away. in standalone entry verify back and no family controls. |

run `scripts/check verify host` on the candidate. close when the candidate journeys pass and the installed desktop shows the parent link, child list, overflow and distinct back/up behavior through the applicable native, embedded managed and standalone managed entries. record unobserved entries and unavailable hosts explicitly.
