# cmd+shift+← types `1;10D` into the composer

the plan (`docs/desktop-polish.md:84`, `:499`) says tmux turns cmd+shift+← into option+shift+←, so the chord selects a word. the rig does not bear that out. ghostty's derived bytes for the chord are `\e[1;10D`: xterm modifier 10 is shift plus super. the compositor's tmux (3.8-skid4) does not parse modifier 10. it reads the `\e[` as alt+[ and hands the pane `\e[91;3u1;10D`. the browser drops the alt+[ and types `1;10D`.

impact: if real ghostty sends these bytes, the chord writes junk into the draft today. the plan's cmd+shift+← row, and any J1 or J3 step built on it, rests on a premise that is false. which alternative the row should name is the owner's decision.

evidence: rig J0 row 19, `DIFFERS` (`~/work/polish/evidence/proof-20261210T024417/rr/j0-rig.txt:77-80`): sent `1b5b313b313044`, the pane received `\e[91;3u1;10D`, and ultraviolet saw `press alt+[, press 1, press ;, press 1, press 0, press D`. `controls.sh` negative 3 shows the draft settle on `hello world1;10D` at `11c80b13`.

uncertainty: the bytes are derived from ghostty's source, not captured. J0 in real ghostty is the authority. ghostty could also bind the chord itself (on macOS cmd+← is bound to `\x01`).

resolved when J0 in real ghostty records the chord's bytes, and the plan's row names what the browser actually receives, with a J1 or J3 step that checks it.
