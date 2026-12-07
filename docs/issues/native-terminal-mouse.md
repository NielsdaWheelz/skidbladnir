# native controls in desktop terminal visits

opening a terminal from the desktop list should give the selected pane the same controls it has when opened natively in the same terminal emulator. this applies to imported and skid-created panes. the foreground program owns the input it requests. the viewing terminal owns its native selection, clipboard and link gestures when the program leaves those to it. skid owns controls drawn outside the pane.

opening native codex from the desktop list can leave its transcript stuck at the newest message. this affects the direct attachment used for existing tmux panes. skid-created terminals use a separate attachment.

the direct attachment renders the remote tmux window and sends keyboard bytes to the selected pane. it filters out mouse-reporting requests because the renderer uses window coordinates. the desktop stage consequently sees no request for the mouse and drops the wheel. [direct renderer](../../internal/tmux/direct_display.go) · [desktop bindings](../../internal/compositor/compositor.conf)

pr #493 fixed a first-row click that could disable input. its wheel bindings are identical to v0.38.0. [mouse pr](https://github.com/NielsdaWheelz/skidbladnir/pull/493)

on 2026-12-07, macbook ran main `7f30c09c` against its v0.38.0 gateway and stock codex 0.174.0 with a 70-message synthetic transcript. native wheel input moved the last visible marker from 69 to 67 and back. after a click opened the same direct pane from the desktop list, the stage had focus and input enabled, but mouse reporting was off. five wheel-up reports over the transcript left markers 60–69 visible.

the same desktop-list check on a skid-created terminal moved the last visible marker from 69 to 67 and back. both checks injected wheel reports through a pseudo-terminal and removed their fixtures and checkouts. the two `wheel.json` files were reopened and hashed under `~/.local/state/dev-server/evidence/`:

| run | sha256 |
|---|---|
| `skid-native-wheel-main-20261207-04` | `0aa2736327a9076ac81daf61ebbd54c5c83954a863c383e831777ee13333a26a` |
| `skid-native-wheel-owned-main-20261207-02` | `7aa61d02f90f44c872d2a0150a8f11c096755ba009481000ab187fbef71159a9` |

compare a native visit with both desktop-list attachment paths using the same emulator and foreground program. check the visible effect of each control:

- in codex, scroll to an earlier marked message and back, click an on-screen control and use a native shortcut.
- in a mouse-aware editor, check modified keys and chords, button presses and releases, modified clicks and drag selection. in a split, repeat at a pane edge and change focus during a drag. input must stay with the pane that received the press or the gesture must be cancelled if its target disappears.
- at a shell prompt, check text selection and copy, link opening, multiline paste and scrollback. switch into and out of the editor in the same visit to exercise the handoff of mouse ownership.
- check the desktop escape. `ctrl+] d` leaves the visit and doubled `ctrl+]` sends one literal. `ctrl+b d/x` and `option+1–9` reach the foreground program while the pane has focus. the [implementation spec](../native-terminal-controls.md) owns the remaining behavior and release gates.


## release status

the candidate unified owned and imported attachments on a pane-bound tmux client.
rehearsals exercised native codex and vim, shell selection and links, a physical
phone, and empty-only retirement under launchd and systemd. evidence lives under
`~/.local/state/dev-server/evidence/skid-native-controls-implementation-20261207/`.

the issue stays open through the installed cutover. wait for the old fleet to
drain and for each participating host to be reachable. close it when exact
binding probes and the desktop-list, standalone and phone journeys pass against
the installed release.
