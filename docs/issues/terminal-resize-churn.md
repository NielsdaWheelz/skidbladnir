# keyboard animation resizes the shared tmux window repeatedly

problem: raising or hiding gboard on the phone terminal can send a burst of
`Resize` frames instead of one. under tmux `window-size latest` each frame makes
the phone the window's latest client and resizes the shared window, so the
desktop client and the foreground tui redraw once per step.

impact: transient reflow on the desktop and the phone, and extra repaint work
for codex and claude on every keyboard toggle. a tui that leaks a copy of its
screen into scrollback on resize repeats the leak per step. the final geometry
is correct; only the intermediate steps are waste.

evidence (source-derived, not measured):

- `TerminalScreen` sizes the terminal from compose window insets, which follow
  the ime animation frame by frame, so the webview's bounds change on each
  animation frame.
- `terminal.js` refits on every `ResizeObserver` callback, coalesced per
  animation frame, and publishes `Resize` whenever the integer grid changes; it
  has no settle step (`terminal.js`: `refit` and its `ResizeObserver`).
- `TerminalAttachment.resize` forwards each fitted grid unchanged while the
  terminal is visible. Passage review holds the latest fit until it closes.
- tmux makes the resizing client the window's latest before it recalculates
  sizes (tmux source), and skid's attachment requires `window-size latest`
  (`internal/tmux/attachment.go`), so every frame in the burst claims the window
  for the phone.
- prior art (read from source by a research pass, not run here): vs code's
  `terminalResizeDebouncer.ts` resizes rows at once and debounces columns;
  connectbot's compose console sizes from the ime animation target and
  suspends pty resizes during transitions.
