# passages in the live conversation

desktop and android · implementation spec

## what the user does

1. **select.** drag over words for **copy**, **quote** or **stash**. quote inserts the excerpt into the draft. stash keeps it for another draft. on android, long-press, adjust the handles and release. save only from finished replies. earlier replies stay available while the agent works.
2. **write.** choose a row. `q` inserts a citation at the main caret. `n` starts a separate note to this agent. on desktop, choose **child agent** from `ctrl+g` to set up a child question. type after the citation or return to the transcript to select another excerpt.
3. **send.** enter sends when idle or steers when supported. tab queues for the next turn in a busy editor offering queue. shift+enter inserts a newline. on desktop, tab moves through child setup. enter prepares a preview, then the separate `ask` confirmation opens the child. android offers labeled **send**, **queue** and **open child** actions. software return inserts a newline.
4. **jump.** click a citation in a draft or sent message. the original words light up in their scrollable conversation. escape or android back restores the caller, caret, position and follow setting, even across sessions. other viewers keep their places.

**desktop requests and stops.** a waiting marker opens the exact question or approval. choose **waiting for you** in the command menu to pick a request in the bar. enter only opens its card. answer separately there. a new request preserves the text and keyboard focus in your draft. read the scope before choosing a session-wide grant. check an uncertain answer beside its request. queued inputs appear above the draft. open `/tasks` for running work and `/tools` for installed tools and their settings.

**conversation visibility.** press `ctrl+l` to choose an action in the bar. choose a custom wake time to edit a local date and time in the same question. delete opens a separate confirmation naming what goes and what stays. the host will not delete a conversation whose writer is still live. an unconfirmed change can be checked from the same action picker without sending it again.

type `/` in an empty chat prompt or press `ctrl+g` to search the same commands. the picker matches command names by subsequence and shows the available key. it names the owner when commands share a name. escape returns to the draft. press ↑ at the top of the draft to recall prior input. once an explicit history read finds recallable text, the empty prompt shows `↑ history` for that writer. type to see the send and newline shortcuts. while a turn runs, its interrupt key appears beside it. `ctrl+c` closes the focused picker, clears a secondary field, interrupts an active turn, or stashes the main draft, in that order. on an empty composer, two presses within one second detach. `ctrl+v` attaches a local clipboard image where the conversation accepts files. on claude this interrupts the turn running when the request arrives. `ctrl+] d` detaches from managed chat with work still running. `ctrl+] b` returns to the preceding reader. `ctrl+] x` asks before closing the exact session. when it has children, choose between the session and its verified family. `ctrl+f` finds text in the retained conversation. with no pending rows, `shift+tab` from the draft focuses the last transcript row.

`option+t` opens the same command list at the transcript actions. `/find` searches the conversation. `/copy` copies selected text or the last response. with text selected, `/copy-last` still copies the last response. `/export` asks for a new file on this computer. when codex offers a local feedback archive, `/save-feedback` opens its consent screen. provider logs are off by default.

**source selections.** select across the visible cells of each block. copy and quote use the original bytes between the first and last selected cells, including enclosed markdown syntax. a closed body contributes no bytes. finding or jumping to an occurrence opens its fold and step.

**linked files.** select a completed reply. in the terminal, press **o** and choose the file. on android, tap **inspect file** or **linked files**. for a saved conversation, press **space** on its row in **resume** or tap **read history** on android. skid shows the source machine and resolved path. choose **open file** to read it. an external html report keeps its headings and tables. scripts, forms and neighboring files stay inactive. svg opens as source text. select the link again if the file changes.

**pull requests.** open the pull request beside the branch or type `/pr`. a deliberate `#` mention can also reference a pull request in a draft. enter attaches the selected title, branches, state and address to the draft. `ctrl+l` saves a bookmark on the conversation. a full github pull-request url can be saved offline. skid fills in its details when that checkout can read it again. android offers the same choices under **pull requests**.

use `ctrl+w` or **watch** to follow a pull request until checks finish or the request closes. stopping the watch keeps the bookmark. new review comments collect quietly. a change to checks or pull-request state can still queue a status notice.

open **review comments** with `ctrl+r` in the pull-request picker. read a full comment, select it, and repeat in the order you want. press `a` or tap **add to draft**. the draft keeps each selected version, including its author, permalink and original wording. send when ready. if a comment changed before you selected it, reopen its latest version.

use `skid pull-requests --ref <session> --comment-history --json` to page through observations, or `--watch-event <id>` for one event. `--select-remark` reads the full comment for its event, pull request, kind, id and version.

**share into android.** choose skid from another app’s share sheet, then choose the machine, project and profile in **new conversation**. shared text and supported files appear in the new conversation’s main draft. review them and press **send** when ready. **discard** removes the pending share.

**open a linked draft.** `skid://threads/<machine-handle>/<app-thread-id>?prompt=<url-encoded-text>` opens that conversation’s main composer on an enrolled machine. choose **keep mine** or **replace** if the draft already has different text. attached files stay with the draft. copying selected references also carries readable text. **paste as text** inserts that text directly.

**lifetimes.** the shelf is local to one viewer and session until skid quits. the worker owns the shared main draft. each device keeps private notes and unsent child questions. each sent message keeps its own numbered citations across devices and restarts.

**desktop.** pin rows during drag while output continues. ignore empty ranges. show excerpts, one selected row and one key strip. use the existing right rail below folder details at 162+ columns, left rail at 110–161, edge overlay below 110. keep terminal dimensions fixed. click words to focus, number to jump. keyboard users focus the conversation, move with arrows, extend with shift+arrows and enter to save. letters in editors always type.

**copy.** skid receives plain drag during mouse tracking. desktop owns this temporary highlight and a clickable **copy** action that keeps keyboard focus. copy on the viewing mac with `pbcopy` via stdin, or on verified remote-terminal clipboards with `tea.SetClipboard` (osc 52). choose the clipboard at the outer viewing client before tmux. use the mac pasteboard only for an identified local gui terminal. an ssh login on a mac is remote. verify both paths with different clipboard sentinels. saving leaves the clipboard alone.

**android.** a compact tray, labeled 48 dp targets and a full-width editor keep controls reachable above gboard. preserve caret, draft and reading position across rotation and child visits.

**generated pages and figures.** select a published page and open its title to read the saved copy. local images stay with that copy after the original files move. select a reply diagram or tool image and open **item details** to choose a figure. **view source** shows the text that produced a diagram.

**embedded tools.** select the original tool result and press `v` in a graphical terminal, or tap **open app** on android. the viewer names the tool and conversation before asking you to send a message, change context, copy text or save a file. a confirmed message enters the ordinary queue. a context change applies to later inputs in that conversation. clearing it leaves previously delivered messages in the provider’s history. press `v` again to close the desktop viewer. on graphical linux, saving uses zenity or kdialog when installed. ssh and headless linux terminals show the text result.

**file changes.** choose **this turn’s changes** on a turn or **all changes** in the checkout sidebar. `/changes` opens the same checkout view at any width. the checkout includes other
people’s uncommitted and untracked files. press `b` to search local and remote-tracking
branches or choose an automatic base. the diff shows changes since the shared
commit, including current edits. the reader remembers the choice for this
conversation and checkout. agent edits show what the selected
conversation or work item actually changed. use `[` and `]` to move between
checkout files, or `tab` between files in one native patch. when the checkout
diff is truncated, the file list comes first. later pages show the retained patch.
enter reads the selected file’s current contents. `o` opens it in the configured editor on the
session host. `esc` returns to the same diff or draft. on android open **changes**
and choose the file, then **view file** or **open in editor on host**. the file
reader shows up to one mib of utf-8 text. a service restart or missing file can
leave an old edit readable after its working copy is unavailable.

to quote code, select lines in the file or diff, write your comment and choose
**add to draft**. you can add another selection before sending. each quote keeps
the exact lines you reviewed, even after the agent edits or renames the file.
the viewer leaves workspace files untouched, including markdown checkboxes.

**working html.** press `v` in the file reader, or tap **preview on this device**. the file opens offline. skid asks before it can contact each outside site. check the displayed scheme, host and port. the permission strip lists your choices until you close the preview. a browser that cannot verify the choices shows the original html source.

approving a site reloads the file and can clear unfinished form entries. approve a listed form site before typing. the form shows the response status when the browser can read it. an unreadable response or a redirect leaves the outcome unknown. check the receiving site before sending again. skid keeps the original file and your agent draft.

**host terminal.** in the desktop reader, choose **terminal** from the command menu. choose a shell pane on this host or open a new shell in the conversation’s folder. type into the shell while the transcript stays visible. drag across the exact characters to quote, or press `ctrl+g`, then `s`, to choose whole lines with the arrows and space. enter attaches the selection to the draft. sending requires a separate enter in the composer. a terminal citation retains the selected bytes and its original shell session and pane. on android, open the conversation’s terminal, select output, and choose **attach** to return to the draft.

when an output action offers a terminal command, press enter to review the command in the stage and its checkout in the bar. a fresh enter runs it only when the full command and checkout fit. esc returns to the output choices without running it.

from a selected shell on its host, press `ctrl+g`, then `l` to list local tcp listeners. choose one and press enter to see its command, address, port and pid in the bar. press enter to request one termination signal or esc to cancel. press `r` to refresh the list and check whether the socket closed. a listener that shares its process or process group needs attention in the shell.

**project actions.** open **terminal** from the command menu, then choose the project actions on the host. choose a command with the arrows and read it with page up or page down. `i` imports the displayed command from `t3.json` into this project's local actions. `n` creates one, `e` edits it, and `ctrl+s` saves the changes. press enter on an active command to run it in its own shell in the thread's checkout.

each project can assign one setup command and one settle command. setup runs on worktree creation. switch off **async setup** to wait for a successful exit before the agent starts. agent-initiated creation requires full access to run setup. **on settle** runs in the thread's owned worktree. **stop on settle** closes that action's terminal when the thread settles. a failed setup or settle command leaves its terminal open for inspection.

in the terminal main composer, `ctrl+s` stashes the draft and its attachments. press it in an empty composer to restore the sole entry or choose among several. arrow down past the newest recalled prompt to return to the original draft. if you edit or send a recalled prompt instead, **prompt stash** keeps the draft you displaced. open it from the command menu to restore or delete an entry. it holds 100 entries until you restore or delete them. delete and cross-workspace restore ask in the bar. check the excerpt and, for a restore, both workspaces before pressing enter. esc leaves the stash untouched. linked conversations and citation chips need their original conversation. files need their original environment. their private copies expire after 24 hours. use `ctrl+o` to remove or replace an expired file before sending.

**resume at reset.** when a provider reports a failed turn and a future reset time, choose **resume at reset** for that limit from the offered actions and confirm. skid schedules one new turn in that conversation with the message “Continue where you left off.” a native workflow still needs its own controls. scheduling is off for each new failure. **cancel scheduled resume** withdraws the request before the worker claims it.

**hide chat until reset** controls visibility independently. after the deadline, the host checks the original account and checkout and can reopen the conversation. a later snooze, an occupied draft, or active work holds the retry.

## questions and attachments

codex can leave an optional question and keep working. open its card to answer
the fields in order. enter sends your answers, tab queues them for the next
turn, and **dismiss without answering** closes the card. your main draft stays
where you left it. a question that needs an answer before work can continue
still uses its original prompt.

choose **attach file** and select files in the order you want. skid keeps a
private copy. open a chip to see the bytes you picked. in the terminal, enter
previews, esc returns, and x removes the selected file. a photo marked
**prepared as jpeg** uses the prepared copy. **file only** means the agent
receives the original as a file. for example, codex receives an animated gif
this way so it keeps every frame. a recalled file stored only on the host needs
a connection to preview. in the cli, repeat `--attach PATH` in the order you
want the files sent.

when a question permits files, use its attachment picker. the files can be the
whole answer. **paste clipboard image** also works on macos and on a local
linux desktop with `wl-paste` or `xclip`. on ssh and headless terminals,
**attach file** reads paths on the machine running the viewer.

## capability contract

| | managed codex and claude | explicit native session or shell |
| --- | --- | --- |
| capture and jump | normal live conversation, exact range, historical loading | capture visible words when addressable. jump only when the same occurrence can still be verified and revealed. |
| quote and note | shared main draft or private note, with independently advertised start, steer and queue | offer literal insert only for verified prompt paste. an independent note requires a direct send capability that preserves the native draft. label literal text plainly. |
| ask | managed child on an eligible profile/model, with optional history | captured excerpts can start a managed child. history requires identifiable source items and a finished endpoint. |

new agent launches require an explicit choice of native or managed. see the [shared host contract](shared-session-host.md). existing sessions keep their interface. shells stay terminals. keep native application mouse handling and copy. dual pane, a generic reader, a transcript database, and complete provider-app parity are outside this release. [native parity issue](issues/managed-session-parity.md)

## ownership

one writer per boundary. each feature designer owns its labels, example and rejection test. integration owns shared registration, storage layout, release wiring and the temporary harness.

| owner | principal files | what the designer must demonstrate |
| --- | --- | --- |
| source and jump | worker `_review_items.py`, `_worker_codex.py`, `_worker_claude.py`, `_claude_history.py`. skid `internal/{review/source,api/review_source,gateway/review_pages}.go` | the second of two identical sentences lights up. distinguish “finding original…”, “source offline” and “original position unavailable”. |
| quote, note and delivery | worker `_worker_terminal.py`, `_worker_review.py`. skid `internal/review/{render,delivery}.go`, `internal/{api/review,gateway/review_input}.go` | “message to backups” and “note to backups” show whose draft is open. “queued for next turn” and “delivery unknown · inspect backups” describe distinct effects. |
| ask and context | new worker `_context_transfer.py`. skid `internal/{review/aside,api/review_aside,gateway/review_asides}.go` | “ask with”, “include chat through reply 8”, destination, bytes and preview tell the user what will travel. “child opened · question not sent” links to the child. |
| desktop | `internal/sessionui/{review_*,side*,create}.go`, `internal/compositor`, managed visit/enter | a saved selection and one key strip fit all three widths. grabbing text to copy never steals focus. |
| android | `TerminalScreen.kt`, `TerminalSelection.kt`, `PassageReview*.kt`, `Review{Editor,Draft,Aside,Data}.kt`, `AsidePanel.kt`, `ForgeSheet.kt` and controller | two cited comments stay legible with the keyboard up. all actions are reachable by touch. |
| integration | gateway registration, `internal/{managedworker,fleetclient,agentcli,sessions}`, `internal/review/store.go`, worker `worker.py`, dev-server worker pin | an incompatible peer names the component requiring update before a write. |

## source and jump

both clients render the normal managed session from ordered provider items, including browser visits, `skid enter` and resume. preserve activity, interrupts and permission prompts. printed terminal rows lose item identity. native keeps its terminal transport.

```text
conversation = provider + stable account scope + thread
source route = owning machine + session locator (re-resolve on reopen)
item         = conversation + turn + provider item id + kind
part         = item + projection version + [startByte,endByte) + prefix digest through endByte
citation     = id + exact displayed words + ordered parts or verified native locator
segment      = text | citation
editor       = identity + revision + ordered segments
binding      = execution conversation + turn + accepted user item → home + action
```

reuse `ReviewSource`, `ReviewBlock.StartByte` and layout `window/atX/parts`. seal a finished reply from the history used by seek (codex thread items or claude journal). reject a drag crossing unfinished output. offsets count utf-8 bytes in the unwrapped item, on grapheme boundaries. soft wrap adds zero bytes. convert android utf-16 at the layout edge. verify every part’s version, identity, bytes and order. re-resolve the route by stable conversation on reopen.

the [managed ledger](managed-history.md) renders typed provider records, with details folded in the reader. showing a record does not make it eligible for a citation, transfer or export. those paths still exclude hidden reasoning, system prompts and previously undisplayed fields. keep exact projected byte addresses and preserve redactions, binary placeholders and truncation labels. page long visible output. the inspector can read exact retained provider frames. never fetch omitted data from files or raw logs.

index item-to-provider cursors in bounded worker memory during paging. cold seek uses keyed reads where available. for opaque cursors, scan one bounded page per step. return control within one second with “finding original…” and an expiring continuation. reuse an outstanding read across polls. cancel on navigation or transport deadline. only exhaustion or failed identity verification proves the position unavailable. disconnection means “source offline”.

## composition and delivery

the desktop [composer address](managed-composer.md) names the current enter and tab effects from the same contract that dispatches them. tab does not queue an idle draft that enter can send. a newly appearing compaction offer keeps a begun draft's full history unless an answer for that offer was already given by key. a fresh-context delivery uses the provider's queue admission, including when the conversation is idle.

the worker atomically persists the segmented main draft, revision and pending action on its host. restore before publishing a new worker epoch. this model replaces the plain tty prompt buffer. tty, desktop and phone edit the same segments under one lock. each viewer owns its caret at an observed revision. move, replace and delete a citation as one unit. typed `[1]` stays ordinary text.

journal each local edit, including the composition last reported by gboard, to the existing private atomic draft with editor id, base revision, edit id and offsets. coalesce committed edits after a typing pause. send in order, one in flight. leave active composition with the input method. before dispatch, finish composition, flush and await acknowledgement. after a crash restore unacknowledged text visibly. retry an uncertain edit under its original id. on conflict preserve it for explicit reapplication.

freeze one action uuid, target, editor revision, ordered segments and expanded text. number citations in message order. expand each beside its comment using the existing renderer. settle only the accepted editor revision. queue acceptance freezes its payload. a note leaves the main draft intact.

every human main submit, including tty enter/tab, reserves at the managed session’s home gateway before execution claims it. provision a credential limited to this session’s main input and exact target at launch. the tty records the pending action on its draft, releases the lock, then calls the authenticated gateway asynchronously. only the claimed worker operation contacts the provider. gateway offline leaves the draft and id intact. at admission compare the submitted revision under lock. an earlier racing edit rejects it before provider contact. once claimed, freeze that revision, show pending on every editor and keep newly typed words local. on settlement clear only accepted text and offer those local words in the current draft. an unknown effect stays inspectable and permits a fresh draft without replay. remove direct tty start/steer. delegated jobs retain their own admission.

keep the citation manifest with the durable home action and the home locator with the execution claim. bind sent pages by accepted user item. batch lookup by stable conversation across devices. prove each relation live before building dependent ui.

| operation | required provider evidence |
| --- | --- |
| codex start or queued dispatch | persist the action-to-root marker before contact. bind the accepted root to its provider-designated initiating user item. |
| codex steer | the accepted item id and its echoed action uuid. |
| claude start, steer or queued dispatch | submit the action uuid as the user uuid. follow the recorded acceptance or queued-command source uuid to the concrete user item. a steer can arrive as a new turn after native contact. bind its actual turn and item and show “sent as the next turn”. |

accepted without a binding reads “sent · citation link pending”. recover by observation. text, time and a shared turn id cannot distinguish identical steers. an unprovable relation blocks release.

## child question

reuse the `N` form. default to the parent’s profile/model. allow another configured managed profile and its default or explicit model id. discover models where supported and clear the old model on provider change. verify the actual child, account and model or provider-confirmed alias. the child replaces the parent in the main window. click its parent name to return. it uses its own permissions.

**include chat** starts unchecked. off sends the cited excerpts and question. on defaults to recorded history through the latest selected finished reply, including visible tools. a tool passage ends at its enclosing reply. preview destination, exact text, bytes, endpoints and any missing beginning. a missing endpoint disables history. a gap or capacity refusal requires an explicitly shorter complete range. retain disjoint excerpts beside the question. visible file contents can travel to another account.

seal history as quoted background followed by the question. the parent gateway owns both the preparation and its confirmation. stream the exact utf-8 first input in 32 kib pages, reusing offsets and hashes in `review/aside.go` and `api/jobs.go`. decode once reassembled. preview and submission read identical bytes. the 16 mib answer limit is inapplicable. bound storage by available space. use provider capacity preflight where available, otherwise prove intact input or explicit refusal. byte counts alone cannot prove fit. after refusal before provider custody, a revised question can target the same child under a new action when its destination stays the same. after a provider capacity refusal with retained input, keep that child inspectable and open a fresh child under the same parent for a revised question. unknown delivery permits inspection only.

## api changes

extend authenticated home/exec routing. each mutation validates its exact target.

| operation | request and result |
| --- | --- |
| create | replace agent wire `managed: bool` with `interface: auto / managed / native`. resolve auto once from the configured profile. use native for native-only profiles. reject unsupported explicit choices. |
| view | extend `POST /v1/review-pages` and worker `review_page` with exactly one of latest, cursor, seek. subsequent reads require the same thread. return bounded blocks, older/newer cursors, epoch/revision, active root, activity, modes, draft revision and pending interaction. read changes since that revision as ordered deltas or reset. edits preserve sealed positions. |
| edit | `PUT /v1/sessions/{session}/managed/editor/{editId}` carries target, epoch, editor, expected revision, replacement range, segments and resulting caret. coordinates count graphemes and atomic citations. same id/body observes its prior result. conflict returns current draft. sibling `interactions/{id}/answer` consumes one answer to the exact current prompt and epoch. |
| submit | existing home `deliveries/{action}` freezes one message. execution `review-input/{action}` claims it in the observed mode/root. main compare-and-set occurs at worker acceptance. queued receipts gain their binding only on actual dispatch. ordinary submitted text is at most 32 kib expanded, ordinary request envelopes 64 kib, view responses 1 mib. validate both text and serialized limits before claiming a send. store the segment manifest once, reference it by action across hops. |
| prepare | `PUT /v1/review-context/{action}` seals source thread, ordered range, question and destination. manifest binds action, source, endpoints, full child setup, account, model, length and sha256. `GET …/{action}?offset=N` reads a bounded preview/page. `DELETE …/{action}` cancels unsubmitted work. a changed form needs a new preparation. |
| stage | `PUT /v1/review-asides/{aside}/input/{action}?offset=N` carries manifest and page. serialize offset advances. exact duplicate bytes return progress, gaps or conflicts reject. fsync, reopen and verify complete length/hash before launch. clean on cancel or settlement. expire idle unsubmitted preparations, retaining claimed/unknown state for reconciliation. |
| open | existing `PUT /v1/reviews/{home}/asides/{aside}/turns/{action}` reserves confirmed form and manifest. claim launch → create with parent/admission → bind child → claim first input. socket accepts an ordinary brief or an action-bound sealed-input reference. worker opens its own private spool, verifies identity and digest, and submits exactly one first message. recovery uses the same child and action. |

reject invalid shape (400), changed target/revision/conflicting replay (409), over-limit input (413) or a proven lost occurrence (410). keep transport loss and resumable lookup distinct. an unconfirmed external effect can remain unknown.

## hard cut and proof

abandon all old passage selections, private review drafts, receipts and unfinished review sends. fence old writes and retire old passage queues/workers on each execution host before enabling new writes. atomically move old stores/outboxes outside runtime lookup. rollbacks must start with an empty old namespace. an already-contacted provider may finish. never drain, adopt or replay an old action. reject incompatible clients pre-write. discard obsolete local files on next startup. offline phones need no migration. preserve ordinary provider history, unrelated jobs and projects.

retire the old passage-reader bindings and `f6`, the full-screen reader, phone read entry, durable marks on capture, batch editor, native-fork paths and obsolete routes/decoders. preserve direct git diff, terminal copy, parent navigation and shared input/receipt primitives still in use.

1. check the installed worker on both profiles. the examined dev-server pin is `ea10c540` and the observed mac link named `bd3f28e9`. write the red journeys before implementation. qualify gestures and source/delivery identities first, then child transfer. build both clients against the contracts. change defaults and cut legacy last.
2. get green on macos with both providers, a second viewer, physical trackpad in ghostty and apple terminal, and a paired android with gboard and hardware keyboard. a swallowed option gesture fails that terminal’s qualification. refactor duplicate range, segment and claim logic at its owner. rerun the journeys on final code.
3. record fixtures, revisions, provider/model and expected/observed effects. delete temporary journeys after green/refactor. the retained scenarios and receipts permit recreation, at the cost of continuous regression coverage. use declared deployment hosts.

| temporary red journey | required green |
| --- | --- |
| ordinary drag while typing. try saving a streaming rewrite with partial escape bytes and a finished reply. save the second repeated phrase across wraps. cross items and wide/combining glyphs. resize, page out, jump, scroll and return. repeat by touch. | normal copy retains focus. only finished replies enter the shelf. the exact original lights up on this viewer only. no clipboard change on save, no resize, original caret and follow restored. cold lookup stays responsive. a missing occurrence never jumps to its twin. |
| start with `left▏right`. quote there. separately send or queue two excerpts and comments, then remove their shelf entries. submit a cited main message from the tty. edit on the phone with gboard composing, lose the connection and kill the app before acknowledgement. race an approval and restart. | exact submitted message, one effect, a typed draft retains focus when an approval arrives, recovered local words appear exactly once, including after a conflict. tty-sent citations reopen on the phone. native reports actual capabilities. |
| accept duplicate-text starts, repeated identical steers and a queued dispatch on each provider. force one claude steer across the turn boundary. reopen on the other device and after restart. | sent numbers stay fixed, each binds to its own accepted item and original range. codex steers stay on the observed root. claude reports delivery in the next turn when that occurs. unresolved sends never borrow a duplicate’s identity. |
| ask in both provider directions, switch model, send with history off and on. include a tool call, a long result and a later excluded sentinel. interrupt a transfer over 128 kib, repeat a page, corrupt it and test model refusal. lose launch and first-input acknowledgements. | first/middle/last bytes and destination match preview, excluded words absent, one child and at most one first input. corrupt input never reaches the provider. a refused question remains editable. a revised question after a native capacity refusal opens one fresh child under the same parent. |
| rotate with gboard open, return from a child, reopen after process death and worker restart. test all desktop widths, native copy and stale worker. upgrade an old offline phone and an unresolved legacy send. | touch and keyboard work. loose shelf expires on quit, sent citations persist. old pending action stays abandoned. mismatched components make zero writes. |
