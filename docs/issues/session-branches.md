# session branches

space shows nested sessions. `p parent…` transfers supervision of a running subtree. this plan covers the desktop table, its 28-column rail and the shared branch protocol. android keeps its existing controls. diagnostics live in `skid list` and `skid info`.

## what ships

| gesture | result |
| --- | --- |
| space or disclosure click | select the parent and toggle its visible direct children. remember opened grandchildren. keep the parent’s screen line unless the first child would be offscreen. then scroll the minimum to show both, yielding a group heading if necessary. one drawable line keeps the parent. |
| down, enter | after expansion, down selects the first child and enter attaches. enter on the parent still attaches to the parent. disclosure sends no terminal input, changes no visit and acknowledges nothing. |
| space without a visible branch | inert in the list. search boxes and editors retain ordinary text input. advertise `space expand` or `space fold` only where it acts. |
| `r rename…`, `g group…`, `p parent…` | directly edit the selected available session, including a root or orphan. save/cancel returns to the list. keep its lifetime, surviving expansions and existing guest/successor rules. a late receipt cannot reclaim focus. one key definition drives dispatch, fitting hints and `?`. |

build on the incoming name-adjacent `▸` / `▾` (reviewed at `7c147ec`), including its below-eight-column and separate arrow/name hit rules. retire the old facts-opening rule. indent names two cells per level. show a nested child’s terminal host when it differs from its displayed parent’s machine identity. a child displayed without its parent keeps its host and existing parent context.

the selected caption names the child’s own group when it differs from the visible root heading. show `children in all` when the current filter hides known direct branches that `all` can reveal. compare observed and projected edges in groups. search stays flat and needs-input stays root-only. partial inventory never justifies a zero count. outcomes, status and loss take priority over contextual hints, which precede optional profile/model/place. drop whole optional facts when room runs out.

## parent editor

prefill the exact current parent, `top-level`, or `current parent unavailable`. typing filters the create-parent picker by name and host. left/right chooses a lifetime. enter/tab accepts it and focuses save. erasing the field or `ctrl-u` explicitly chooses top-level. an untouched orphan keeps its edge. unresolved text or a vanished candidate blocks save.

review `<name> on <host>` or `top-level`. wrap enough to distinguish candidates at 28 columns. enter saves. `ctrl-s` can save an accepted choice or explicit clear. escape cancels. unchanged sends nothing. exclude self and known descendants across filters. a stale original edge keeps the draft for review. a lost subject disables save.

the selected session and its descendants keep their terminals and groups. the new parent’s close confirmation includes them. nested sessions retain status and stop alerting independently. clearing an edge establishes a fresh top-level notification baseline. distinguish `parent changed`, `parent changed · former parent cleanup pending` and `parent change unconfirmed`.

## data and authority

| value | contract |
| --- | --- |
| lifetime | existing machine, tmux id and identity token. independent of pane and display name. |
| relationship | `{parent, revision}`. tmux records birth membership, creation admission and previous lifetimes. a fresh root starts at `{null,base}`, a new child at its creation admission. an edit installs its fresh 128-bit id as the revision in the child’s existing branch store. it writes no tmux option. |
| parent registration | `{child, revision}`. reserve, complete, compare and unlink an exact generation. a retired generation cannot be reintroduced. |
| edit | `{id, child, expected:{parent,revision}, parent}`. explicit null clears. same id and tuple returns its recorded disposition. changed arguments conflict. |
| hub grant | `{epoch, generation, edit}`. one durable slot for nonblank edits of existing sessions. `GET /v1/fleet/parent-edit` reads, `PUT` acquires an empty generation by compare-and-set, `POST …/settle` releases that grant on matching participant receipts. a stale generation cannot reacquire it. |

one projection serves inventory, inspect, ancestry, close and notifications. prove the session exists in tmux, then apply its committed store override to birth membership. load one branch-store snapshot per inventory. keep the format marker outside the store. after initialization, a missing or unreadable store is unresolved. retain nodes whose only remaining data is an override, disposition or abort fence.

advertise branch protocol 2 in machine capabilities. preflight participating writers. require version 2 on branch requests, parented create and fenced close. reject old writers before dispatch with `409 BranchProtocolMismatch`. android surfaces an upgrade-required outcome. extend the session branch endpoint with `set-parent(edit, grant?, reservation?)`, `edit-status(id)` and `abort-edit(edit, grant?)`. dispositions are unseen, committed, aborted or unresolved. missing desired parent is invalid. retain inspect/reserve/complete/unlink and mode-bound close fences.

## committing a move

1. **prove ancestry.** a nonblank move holds the hub slot while the client follows authoritative links to a proven root. refuse self, repeated lifetimes, or any unavailable or undecided ancestor. creating a fresh leaf and clearing cannot introduce cycles. a clear needs only the child host to commit.
2. **reserve and set.** reserve the destination first. reserve and set carry the full grant. each host verifies it against the hub, then binds the tuple under its local gate and rejects retired epochs/ids and close fences. the reservation blocks destination close. under the child gate check the exact lifetime, expected relationship and matching reservation receipt. commit the override and operation disposition in **one atomic branch-store replacement**. after an ambiguous filesystem result, reopen and establish durability before certifying either outcome. an unresolved record blocks another edit, close prepare and raw `BeginClose` on that lifetime.
3. **settle.** complete the destination only on a child commit receipt. abort the child first, fencing even an unseen request under the same gate. only its durable abort authorizes canceling the reservation. the hub releases against matching terminal receipts from both. after client loss an explicit save can finish decided bookkeeping or offer to settle the named predecessor. an unrelated save cannot silently abort it. unresolved hosts can hold all nonblank edits. no expiry or force-release. if the hub journal is lost, freeze assignment until continuous history is proved or **every fleet host** durably drains/fences and acknowledges a new epoch. an epoch bump alone fences nobody.
4. **clean up.** unlink the former parent by child and revision. its host may be offline without holding the slot. go and android classify a registration after proven lifetime mapping. matching committed parent and revision means live. a different committed relationship or proven permanent absence means obsolete. unreachable or undecided means unresolved and blocks close. inspect is read-only. confirmed close revalidates and prunes only the obsolete generation before existing leaf-first dispatch.

**restore.** carry the committed relationship, disposition and abort fences across the existing proven lifetime mapping. reject writes addressed to the former lifetime. restore may rewrite birth references/aliases for the replacement. a checkpoint supplies no evidence of a later edit. a root enters the promoted notification baseline when its revision differs from both `base` and the observer’s last revision.

**hard cut.** quiesce branch writers while tmux stays up. one restartable converter rewrites live family options, branch records and workspace recipes, publishing the format marker last. legacy durable promotion wins, then exact live family, then a verified recipe if it is the only source. use `base` for pre-cut attachments and untouched roots. give previously promoted roots a distinct durable clear revision. preserve aliases and creation admissions. hold unproved state and unsettled pre-cut admissions/fences. remove both stored `promoted` flags. android’s make-top-level becomes a clear.

## non-overlapping work

| owner | deliverable and files |
| --- | --- |
| host protocol | freeze wire types in `internal/api` first. own `internal/fleet`, `gateway`, `sessions` and tmux birth/restore encoding. deliver grant, atomic decisions, membership projection, migration and fences. |
| protocol clients | `internal/fleetclient`, `internal/notifier`, android `Branches.kt` and wire models/callers. own orchestration, close proof, notification baselines and receipts. |
| rows designer | `internal/sessionui/{navigation,layout,pointer}.go`. own projection, scrolling, captions, hit targets and replacement of `toggleInfo` with one disclosure action. good copy exposes exceptional host/group and never asserts missing data. |
| controls designer | remaining `internal/sessionui` files. own hints, review text, editor and result copy. a reader can predict whether a key selects, opens or writes. reuse create-parent selection, group save and metadata reconciliation. guard empty selection during pending readback. delete `foldOpen`, facts rendering, open-only keys/help and tab carry. retain shared `current`, `rowFooter` and `rowForReference`. |
| integration | temporary journeys, evidence and final contract updates in `docs/architecture.md` and `docs/design-language.md`. integrate the incoming geometry first, then hosts, clients and browser. scope excludes a new cli command, android editor, family-only view or sidebar redesign. |

## executable acceptance

on macbook use dev-server’s `scripts/rehearse-worktree`, isolated network namespaces, real admitted tmux/gateways, an outer pty driving unmodified skid, and android for its shared operations. private loopbacks isolate the fixed gateway port. delay/drop replies at the transport boundary. the inner journey owns fixture teardown.

1. **browse.** in the full table and 28-column rail, expand a last-row parent by key and click. capture the first child **before down**, then attach and return. cover remembered grandchildren, sibling branches, inert leaves, monochrome hit targets, cross-host/group captions, flat views and partial inventory.
2. **edit.** rename/regroup save/cancel, lost target, empty selection and late readback. parent picker covers duplicate names, blank, orphan, candidate loss and no-op. verify exact targets through a fresh client and zero writes on cancel/navigation.
3. **race.** move a live subtree across hosts with the old parent offline. preview close on both parents once reachable. clear while disconnected from the hub. verify session survival, zero tmux writes from editing and alert baselines. race inverse moves and a prepared close. delay an unlink across leave/rejoin. read back registrations and raw-close refusal.
4. **recover.** drop commit replies, kill the client/gateway, restart, restore an older checkpoint. prove one effect, fenced abort and either settled receipts or an explicitly held slot. convert populated pre-cut state. exercise android create/clear/close and an old writer’s pre-dispatch refusal.

record baseline reds at the intended assertions and passing controls. setup failures do not count. once reachable, force the inverse-move and late-unlink faults to prove those assertions discriminate. implement, pass, refactor and rerun the same journeys plus `./scripts/check verify all`. retain named evidence outside scratch, reopen and hash it, report checks and cleanup separately, delete the temporary tests, then run the ordinary gate on the final tree.
