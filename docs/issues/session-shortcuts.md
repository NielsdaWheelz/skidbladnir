# detach and close use different prefixes

at `8af510ab`, open a native shell with `skid enter`. `ctrl+]` then `d` detaches. open a managed chat the same way and its detach chord is `ctrl+b` then `d`. in the native visit the guest receives `ctrl+b x`. in managed chat the same chord requests close, although an unqualified writer can refuse before the question appears. [native decoder](../../internal/terminalclient/detach.go) · [managed reader](../../internal/sessionui/passages_view.go) · [managed close refusal](managed-codex-session-close.md)

the separate `session-close` candidate handles native `ctrl+b x` by holding a guest `ctrl+b` for up to 300 ms. its detach gestures still differ. when skid runs inside ordinary tmux, the outer client gets its configured prefix first. with default bindings its `x` addresses the outer pane.

the agreed desktop design uses `ctrl+] d` to leave, `ctrl+] x` to review one named tree and `ctrl+] b` for reader history. cut the managed aliases and native timer together. direct tmux attachments and android keyboard changes are outside this cut. [implementation plan](../session-shortcuts.md)

resolved when the same two chords work in native and managed visits, including a shell drawer and skid under default outer tmux. detach preserves the work. the close question identifies the viewed session, even if the browser highlights another row. cancellation restores the visit. a confirmed family close ends the named skid descendants, children first, and leaves a sibling running. a changed family requires fresh consent. marked paste and input buffered before the question cannot confirm it.

on 2026-12-08, opus 5.5 passed spec `4529824ada27352f5b048872fa965718b4fba1bd4bc61cd8c5d19b9eb2f6fac6` for implementation. the owner accepted the local tty boundary for one-key consent, including the possibility of delayed input from outer tmux or ssh. tlc checked 921 distinct states, seven negative controls and one recovery witness on desktop. review and model receipts are in `~/.local/state/dev-server/evidence/session-shortcuts-design-20261208/`. product implementation and live verification remain open.
