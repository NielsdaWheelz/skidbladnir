# native transcript copy misses the viewing machine

on 2026-12-08 the owner reported opening a native codex or claude code row on desktop or dev-server from skid’s desktop list on macbook. dragging transcript text gives a “copied” notice. pasting on macbook still gives the previous clipboard contents.

on desktop, skid v0.40.2 exposed the outer workspace’s `TMUX` and `TMUX_PANE` to both providers. that workspace had zero attached clients. the skid viewer attached to the pane on the private raw tmux server. the outer identity serves ordinary workspace commands over ssh and mosh. [launch](../../internal/tmux/raw_pane.go) · [attachment](../../internal/tmux/attachment.go) · [workspace contract](../architecture.md#attach-and-handoff)

- codex 0.174.0 counts a successful execution-host clipboard write as confirmed. its separate tmux forwarding path looks up a client on the outer server. with none there, it writes a tmux-wrapped osc 52 clipboard request to its terminal. [copy result](https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/tui/src/clipboard_copy.rs#L265-L276) · [client lookup](https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/tui/src/terminal_capabilities/tmux_clipboard.rs#L90-L110)
- in a network-isolated terminal, dragging seven characters in the installed claude code 2.1.339 produced its “copied 7 chars to clipboard” notice. with ssh unset, stand-ins for the execution host’s clipboard helper and `tmux load-buffer -w -` both received the exact selection. claude also emitted plain and tmux-wrapped osc 52 requests. the notice still appeared when every helper returned failure and the test terminal discarded both requests. separately, the installed tmux 3.8-skid1 returned exit 0 for `load-buffer -w -` and stored the marker with zero attached clients. [claude’s fullscreen selection](https://code.claude.com/docs/en/fullscreen#keep-native-text-selection)
- the live raw server had `set-clipboard external` and `allow-passthrough off`. an isolated pane-client probe with the installed binary dropped both plain and tmux-wrapped osc 52 under those settings. enabling application clipboard writes admitted the plain form. enabling passthrough admitted the wrapped form. the test captured terminal output without writing a system clipboard. shell drag-copy uses tmux’s own clipboard path, which is why the earlier shell check could pass. [earlier qualification](../native-terminal-controls.md#release-gates)

the original drags were observed by the owner. the transport checks ran on desktop. the exact backend used for either reported gesture and dev-server’s live tmux options were not traced.

close when an ordinary drag in each native provider, viewed in mac ghostty against both kinds of remote pane, replaces a known old mac clipboard value with the exact selected text. verify by pasting into an independent mac app. the owner chose a single viewer and permits clipboard text writes from any program in the open pane. [implementation plan and acceptance criteria](../native-clipboard-forwarding.md)

## design evidence · 2026-12-08

opus 5.5 passed implementation plan `c78dd0efefefd104a6eac952ba414b8d770dc8c8b49f37f8ad2acab2a9aa2ff7`. qualification should exercise stock delivery under both `set-clipboard on` and `allow-passthrough on`, as well as the restrictive installed configuration. the review and exact drafts are on desktop under `~/.local/state/dev-server/evidence/skid-native-clipboard-opus-20261208-5aswoofo/`.

the revised tla+ model explored 2,390 states. all ten weakened variants produced counterexamples; two witnesses exercised both osc forms and a native command completing after an intervening pane write. bounds were one viewer, two visits, two process lifetimes, two requests and two payloads. admission, byte identity and ordering were checked from parsed request to stream handoff. live mac paste and timing remain implementation gates. the model, configurations, traces and hashes are on desktop under `~/.local/state/dev-server/evidence/skid-native-clipboard-forwarding-binding-design-20261208-fPlBIhpg/`.

## candidate evidence · 2026-12-08

skid `1166ca9f` with dev-server `7e45b8bf` passes the mac wire, compositor and version checks. a valid selection survives busy paint and redraw. all 34 wire cases passed, and 100,000 bytes arrived exactly once through the offscreen compositor. those checks do not measure pasteboard delay.

the owner confirmed a first exact paste into textedit from desktop's owned codex pane on the isolated candidate. that drag was untimed. finish the physical matrix, timing, and ghostty permission checks before declaring the candidate fully qualified. the owner deferred installation. retained receipts and review are on desktop under `~/.local/state/dev-server/evidence/skid-native-clipboard-implementation-20261208-D18bPIXa/`.
