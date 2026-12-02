# keep a raw connection on the selected pane

the owner chose pane selection inside skid. direct ssh and mosh keep native tmux navigation. the original authenticated raw connection followed outside focus and sent ordinary input and resize to a different terminal. stock tmux 3.8 cannot export every hidden mode of an already-running editor for a late pane pipe.

the private candidate gives each newly requested skid shell a single-pane terminal on a shared private tmux server. its outer workspace pane holds the anchor client. the gateway requires the outer identity, pane id and exact shell generation. shell input uses the outer tmux environment, so ordinary ssh/mosh commands still target that workspace. externally created splits and already-running unowned panes remain available in direct tmux. opening a new skid shell in the same directory leaves the existing application in place.

both public shell creation actions and the authenticated websocket passed on macbook. two independently created shells shared an ordinary tmux split after a native join. switching between them in the fixture preserved editor state, local resize, input and output. an unowned window, mismatched generation and same-pane external respawn were refused. the macbook’s normal split key retained its behavior. a custom binding based on the outer pane’s foreground cwd sees the proxy directory.

the authenticated upgrade now confirms the selected pane id and generation before the client sends a frame. typed reads take shell scrollback or the real alternate screen. workspace presence counts native viewers and skid connections. after an actual tmux restart, recovery opened a fresh shell in its saved directory, with a different generation. existing direct terminals stayed unowned.

close after the joined desktop and android callers pass against an unmodified host and deployed host versions qualify. the macbook host candidate and separate emulator checks are private rehearsals.
