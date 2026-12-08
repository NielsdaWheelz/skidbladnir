# desktop pane navigation

press `ctrl+]` once to give skid the keyboard. tab and shift+tab can then cycle indefinitely. enter on work restores the keys and caret, even halfway through a draft or shell command.

**owner decisions.** cycle visible regions only. sidebar enter matches the exact click, including commit and push. accept typing immediately on return to the same ready pane. discard early input to a different session and say so.

## interaction

| input | result |
|---|---|
| `ctrl+]` in work | highlight work immediately. keep the visit, reader, draft, attachments, caret, scroll and active tab. |
| tab / shift+tab | move forward / backward around **browser → work → sidebar → tabs → browser**, skipping regions without a visible usable target. movement has no effect on the active session. |
| arrows | browser up/down selects rows. tabs left/right selects occupied tab bodies by number. sidebar up/down traverses actions top-to-bottom, left-to-right, reaching both verbs on a shared row. stop at ends. on region entry retain its exact item, else use its existing selection or first usable item. |
| enter | resume work, activate the browser row, open the selected tab ready for typing, or invoke the sidebar action with its existing confirmations. a local action returns to navigation if its view survives. a form or popup takes its ordinary keys until it returns. |
| escape | return to the exact working view that yielded. if it ended, return to local chrome and say why. |

derive membership from the clipped frame. native rail and sidebar appear at 110 and 162 columns. the chat's old checkout shelf is removed. the on-demand selections panel supplies citation targets even in standalone entry. [one desktop frame](desktop-frame.md) brings the browser's list and sidebar beside the chat. with work alone **on entry**, keep ordinary raw detach or managed back/leave. during navigation, resize preserves the selected region, then prefers work, then the first remaining region. shrinking to one keeps navigation active. visit loss follows ordinary teardown. growth never reattaches.

if an item changes under selection, clear its mark and disarm enter. any selection arrow can select its replacement, including a lone item. clicking work resumes the exact pane and delivers its ordinary gesture once. hovering leaves keyboard selection alone. keep a held mouse press paired through release. ordinary forms, modals, browser attention jumps and guest tab bindings retain their own keyboard scopes.

**appearance.** use an existing edge or title for the gold region mark, with a solid shape for monochrome. give the selected item a separate caret or underline. preserve active-tab styling, readable dimmed text, native geometry and status questions. use the existing hints row at minimum size. show `enter to type` on work or the actual verb, e.g. `enter to push`. an illegible target or verb cannot activate.

## states and owners

the desktop model owns the pure transition `step(state, event, frame) → (state, effect)`. use closed go variants. effects are repaint, resume exact binding, invoke existing action or leave. launchers bind input adapters at construction. events carry the current visit and selection. existing session, checkout and reader owners perform effects and settle receipts.

| state | data and transition |
|---|---|
| working | exact native visit and pane incarnation, or managed reader and subfocus. a prefix requests navigation. |
| navigating | origin, interaction lifetime, selected region and item. arrows and rotation only select. escape requests origin. enter requests the selected action. |
| activating | one intent pinned to source, destination and verb. success grants the exact ready destination or returns from a local action. refusal restores valid chrome. blur revokes a pending grant. refocus affects only that same revoked state. a later click that resumed work keeps it. an already-submitted mutation settles once. |
| local chrome / caller | visit ended or origin expired. discard revoked input. |

each surface publishes its visible targets from the spans it paints. reuse the typed browser row, working binding, selection action, or **tab slot plus occupant**. check the painted identity and verb before dispatch and the binding again at input grant. coordinates, labels and bare pane ids can be reused. keyboard and mouse call the same action owner.

## input contract

compose on the pending [native decoder](native-terminal-controls.md) and [status frame](desktop-status-bar.md). the embedded stage keeps its tty reader. flush preceding guest tokens in order, gate at the prefix, and classify the remainder of that same read under the resulting owner. managed events call the reducer directly. in a managed drawer the reader handles navigation before forwarding ordinary shell keys.

use one private, ordered, duplex local connection per browser-hosted stage, with one keyboard request in flight. the desktop event loop serializes keys, clicks, resize, blur and teardown. tag messages with the visit, fresh navigation lifetime and monotone stroke sequence. grant at most once for that request.

| message or outcome | contract |
|---|---|
| `begin` → `native-prefix / navigate` | decide from the current frame on each fresh prefix. with work alone the native decoder keeps detach, doubled literal and unknown-suffix replay. |
| `stroke` → `stay / resume-same / literal-same / yield` | send a normalized gesture and retain unread tail bytes. in navigation, an immediate `d` detaches. an immediate second `ctrl+]` emits one literal to the original native guest. any intervening key, paste or blur disarms both suffixes. unbound keys and marked paste have no action. |
| browser-originated resume or revoke | deliver at idle or across a pending stroke. a terminal verdict ends its lifetime and cancels its outstanding wait. an already sent stroke counts as consumed. ignore late messages for the ended lifetime. revocation at idle or during opening returns to local chrome and discards the tail, retaining any ignored-input notice. channel loss tears down the visit. |
| same-binding return | validate the lifetime and binding. resume at the next unread token. in a single `ctrl+] tab shift+tab enter text` burst, only the text reaches the original guest. |
| different destination | close the old route first. show `opening <name> · input paused`. after exact attachment, present the first guest frame or interactive managed reader and grant input in one serialized local step. no input dispatch between arming the gate and writing the frame, no second acknowledgement after paint. a failed write revokes the grant. discard old-read tails and keys during the wait. show `early input ignored` if any arrived. refusal leaves input local. |

terminal output and protocol replies continue during navigation. negotiated releases for pre-prefix guest presses pass to their original live binding. drop repeats while gated. before retiring a live route, finish still-held reported presses with one matching release and consume their later physical releases. death discards the pairing. legacy terminals cannot distinguish unmarked paste or a held key from identical typing. keep window focus, logical keyboard ownership and managed conversation visibility separate.

## implementation cuts

| owner and content designer | exclusive responsibility and fit criterion |
|---|---|
| terminal interaction | `internal/terminalclient/{detach,terminal}.go`, `internal/agentcli/pane.go`, `internal/compositor/{client,compositor.conf,launch}.go`. own decoder, local adapter, readiness and revocation. bursts preserve ordering. remove competing embedded raw bindings. |
| keyboard interaction | `internal/sessionui/{session,rail,reader,reader_terminal,keys,passages_view,passages_terminal}.go` and local reducer. own state and effects. focus movement preserves folds, search and reader position without hide/resume or host reads. consolidate the 16 prefix exceptions in `passageView.key` at `f59f9fa6` into one routing decision. |
| visual and content design | `internal/sessionui/{view,pointer,side,side_actions,side_pane,passages_paint}.go` and `docs/design-language.md`. own clipped targets, marks and verbs. reuse `tabKey` and existing sidebar and family activation. design for shared rows, monochrome and minimum width. |
| qualification design | own the executable models, temporary journeys and key tables in architecture/help. verify recipients, mutations and visible feedback. |

small dependent prs, one hard cut. remove displaced routes and hints. count branches and lines across the whole replaced path, including extracted code. aim for fivefold less duplicate routing and negative net lines where possible. the local stage connection buys ordered input without guessing at guest contents. scope excludes new panes, mobile, configurable shortcuts, saved focus, new gateway APIs and changes to remote actions.

## acceptance

1. **red.** use dev-server’s `scripts/rehearse-worktree` on macbook with disposable sessions. reproduce failing gestures through the actual desktop browser and standalone entry. capture seat input, visible frames, recipient bytes, active tab and action receipts.
2. **green.** cover native and managed codex, claude and agy, a shell and a managed shell drawer. cycle twice each way with a half-written draft. recover caret, attachments and scroll. exercise ordinary native modes/completion, managed suggestions, browser attention jumps, modal input, singleton back/leave and mouse entry. activate a tab, a file and both commit and push against a disposable remote. verify each action runs once.
3. **races.** exercise the same-read burst, doubled literal, detach with a tail, unknown suffix, marked paste, repeat/release, blur and click during a held key. reuse a tab slot, change a checkout verb, revoke a grant after re-entry and end an origin. inspect old and new destinations. cross 109/110 and 161/162 columns and the tab/footer height thresholds. type before and after a delayed destination’s ready frame.
4. **latency and finish.** every response must show meaningful feedback in **under 400 ms** from seat input to the first matching visible frame, including sampling uncertainty. take ten observations per applicable path for entry, forward/reverse hop, return, sidebar action and cold open. report local/fleet median and maximum. the maximum decides the gate. time cold readiness separately from progress. refactor and rerun. after final green, delete temporary tests and retain formal specs. store named evidence outside scratch, reopen and hash it, and report teardown separately.

### formal check

tlc 2.19 exhausted both bounded models. [navigation](models/PaneNavigation.tla) reached **16,640 states** over four regions, all visibility subsets, two items per non-work region and one target or verb change. it checks reversible rotation, origin lifetime and exact effects. [input routing](models/PaneRoute.tla) reached **1,026 states** over two visits, including the enter-to-work burst, delayed replies, a held release and retirement before cold admission. progress assumes fair local processing. the models meet at the exact grant. their composition, actual bytes, physical modifier pairing, cursor memory, mouse, painting, host mutations and timing are live obligations.

from `docs/models`, run `java -jar /path/to/tla2tools.jar -workers 1 PaneNavigation` and repeat for `PaneRoute`. add `-config PaneNavigationWeak.cfg` before `PaneNavigation` to weaken final admission. in six states, enter selects tab a, b takes its slot, and the weakened rule grants b.

use `-config PaneRouteWeak.cfg` to remove the retirement guard. tlc then reaches a new visit while the original reported press is still held.
