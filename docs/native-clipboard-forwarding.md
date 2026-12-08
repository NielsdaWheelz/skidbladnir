# clipboard forwarding for native panes

## target and authority

in mac ghostty, open a remote codex or claude code pane from skid’s desktop list. drag normally. pasting into another mac app must produce the selected text, including spaces and line breaks. qualify desktop and dev-server, skid-created and imported panes. the provider owns the gesture and its notices. [observed failure](issues/native-transcript-clipboard.md)

the owner permits any application in the open pane to write clipboard text, even without a drag. assume one viewing mac. ghostty owns pasteboard permissions. the provider may also copy on its execution host. skid receives no clipboard acknowledgement. scope excludes clipboard reads, images, multi-viewer arbitration, managed transcript copy, and other mac emulators. [ghostty clipboard permissions](https://ghostty.org/docs/config/reference#clipboard-write)

## capability and composition

**bind once.** use the existing authenticated binding to the exact server lifetime, session, window, pane and spawn serial. the tmux command takes exactly one mode:

| caller | tmux invocation, omitting existing identity arguments |
|---|---|
| desktop native terminal | `tmux -T RGB,clipboard attach-pane -W` |
| touch terminal | `tmux -T RGB attach-pane -T` |

the first `-T` advertises terminal features; the final flag selects the pane-client mode. reject missing or conflicting modes before readiness. require the actual clipboard output capability (`Ms`) on the desktop renderer; fail capability negotiation if absent. this applies to desktop native panes wherever opened, including standalone entry and the reader’s raw shell. desktop-list entry is the acceptance surface.

**parse once.** the execution host’s tmux already parses the pane’s output. extend its osc and dcs dispatchers. the new operation accepts either form below. the wrapper doubles each inner escape on the wire; dcs dispatch receives the unquoted body.

```text
plain   = ESC ] 52;c; BASE64(text) (BEL | ST)
wrapped = ESC P tmux; quote(plain) ST
ST      = ESC backslash
```

spaces in the grammar separate tokens. validate the entire request, including the inner terminator and end of the wrapper. the pure result is `write(text) | ignore`. require nonempty, valid utf-8 without nul. preserve tabs, line breaks, combining characters and trailing spaces. use the existing bounded parser and base64 decoder; tmux’s printable-string validator rejects newlines. ignore queries, clears, other selectors, bad encodings and overflow through the new route. never deliver a truncated prefix. qualify through 100,000 decoded bytes, codex’s current terminal-copy limit. larger writes depend on the configured parser and receiver limits.

**emit once per request.** at parser completion, use the existing live binding predicate `pane_client_pane(client) == source_pane` and desktop mode. emit via `tty_set_selection(tty, "c", bytes, length)`. reuse stock delivery when it already serves that occurrence; supplement the restrictive host policy (`set-clipboard external`, `allow-passthrough off`) at the parser. keep ordinary tmux clients and touch on their existing rules. the extension adds neither a host paste buffer nor arbitrary passthrough. equal requests from claude are independent writes. avoid content deduplication.

the binary pty stream already carries clipboard output through the mac compositor to ghostty. keep the websocket and control pipe schemas. imported codex can also target the attached client with native `load-buffer -w -t client`; tmux already calls the same encoder. an untargeted tmux command can choose the most active client. owned codex sees the outer workspace and uses the wrapped request when it finds no attached client there. a competing client may receive a provider-directed write. this is the single-viewer tradeoff. preserve the workspace identity used by ordinary shell commands. [attachment](../internal/tmux/attachment.go) · [compositor](../internal/compositor/compositor.conf)

**lifetime.** attaching → live → ended. eligibility is checked at dispatch. respawn invalidates the old binding. closing discards pending output for that visit; bytes already handed off may arrive. reopen starts fresh. preserve emission order within the visit. native tmux commands can finish asynchronously relative to application output. never replay after disconnect.

## ownership and acceptance

1. **qualification designer — red.** on macbook use dev-server’s `scripts/rehearse-worktree`. pin all versions. record the clipboard options, attached clients and binding for each fixture. seed the mac clipboard with a different marker before every normal drag. reproduce a failure on the old stack and retain already-green controls. the oracle is the exact selection pasted into an independent mac app.
2. **terminal protocol designer — host pr.** own the dev-server fork patch against tmux 3.8, principally `input.c`, `pane-client.c`, `tmux.h` and the existing selection dispatcher as needed. preserve the foreground readiness support from `3.8-skid2` and pin the combined patch as `3.8-skid3`. prove plain, wrapped and targeted writes. cover fragmented input, malformed and oversize recovery, queries, unrelated dcs, sibling output, touch, respawn and reopen. test with default clipboard features removed from an imported server.
3. **integration designer — skid pr.** own the two argv forms in `internal/tmux/attachment.go`. use one tmux version constant for readiness in `internal/install/terminal.go` and the imported-close guard in `internal/tmux/lifecycle_close.go`. exercise the existing exact-binding probe with `-W`. verify new/old mismatches fail before user input and produce the existing capability error. stage the two prs together through the [quiet-window cutover](native-terminal-controls.md#release-gates).
4. **qualification designer — green and refactor.** exercise both providers × both pane origins on both hosts through real mac ghostty. use physical or seat-injected drags, include multiline unicode, and run one 100,000-byte fixture through the complete mac path into an independent app. measure release to first exact mac pasteboard value on one monotonic clock; every measured drag must finish under 400 ms. verify ghostty denial, shell drag-copy and provider wheel/caret behavior. rerun on the refactored tree, delete temporary tests, run ordinary checks, and qualify the installed release. retain revisions, exact comparisons, timing and model receipts outside scratch; reopen and hash them. report fixture and checkout cleanup separately.

use tla+ to check complete-request admission, exact binding across respawn, payload, stream order and no replay. discharge byte parsing, physical delivery and latency with the live checks above. measure executable lines and branches across both repositories before red and after refactor. target fivefold reduction where existing logic is replaced, report new logic separately, and explain any miss.
