# shift+enter and ctrl+enter reach an agent inside skid as a plain return

status: the cure is written and proven in a rig, and is not on any host. it
is two lines in the user's tmux configuration, which dev-server installs
(commits `5f9d983` and `b8b6d16` on branch `feat/tabs` of the paired worktree
`~/Documents/code/dev-server-tabs` on macbook, not pushed), and one change in
skid: `skid enter` reads its `ctrl-]` in the forms a terminal sends once it
has been asked for these keys. what is left is the owner's: merge the
dev-server change, apply it on each host, restart the agents already running,
and press the keys.

problem: in ghostty the compositor asks the terminal for extended keys
(`compositor/compositor.conf`), receives shift+enter and ctrl+enter as their
own keys and passes them to the session's pane. the session runs in a second
tmux, the host's own, which the gateway attaches to. with that tmux's
`extended-keys` at its default, `off`, both keys come out as `\r`. no byte
sent from upstream can bring the difference back. apple terminal sends a
plain return itself, with or without this.

impact: inside skid, claude code and codex cannot tell shift+enter (a new
line) from enter, nor claude code ctrl+enter (send now). option+enter and
ctrl+j still work.

## the cure

appended to dev-server's `assets/dotfiles/tmux.conf`, the `~/.tmux.conf` of
every host:

```
set -s extended-keys on
set -s extended-keys-format csi-u
```

- `on`, not `always`. `always` gives the keys to programs that never asked:
  bash ran `2uecho` as a command and zsh lost the line (run).
- `csi-u`, not the default form. codex asks tmux for the keys only when the
  format is `csi-u` (read, 0.171.0). claude code reads both forms.
- no `terminal-features` line. tmux 3.8 learns `extkeys` from the
  compositor's own answer.
- the user's file owns it, not skid. the option is the key policy of his
  whole tmux server, and skid is a guest there: it checks the options it
  needs and sets none (architecture, "skid preserves normal user
  configuration"). a skid user without dev-server adds the two lines himself.
- the compositor must never bind shift, ctrl or alt with enter, or the cure
  would find them taken. [tabs](tabs.md) keeps to this.
- skid's one change. with the option on, the host's tmux asks the terminal
  `skid enter` runs in for the keys, and that terminal then sends ctrl+] as
  `\e[27;5;93~` (ghostty) or `\e[93;5u` (a tmux pane), not as the byte
  `0x1d`. `skid enter` found its detach chord only as that byte, so `ctrl-]`
  `d` went to the agent and nothing detached (run by the review). it now
  reads all three forms (`terminalclient`). the browser was never affected:
  the compositor binds `ctrl-]` itself.

the order matters. a skid without that change cannot detach from `skid
enter` on a host that has the two lines. so the skid release that carries it
goes onto every machine he runs `skid enter` from first, and the dev-server
change onto the hosts after.

dev-server reloads a live server when the file changes (`tmux -N
source-file`, `lib/tmux.sh`), so the rollout is one dev-server apply a host.

## costs, said once

1. agents already running keep a plain return until they ask again. codex
   asks only at start. claude code asks again on resume and after leaving
   the alternate screen (read, not run), so it may need no restart.
2. an agent killed without its cleanup leaves its pane asking. the shell that
   follows then gets every ctrl chord in the long form: `\e[99;5u` for
   ctrl+c, `\e[100;5u` for ctrl+d, and so for ctrl+z, ctrl+l, ctrl+r and a
   bare line feed (run). so ctrl+c interrupts nothing there, from his
   keyboard or from skid's stop, until `reset`, a respawn or the next agent's
   clean exit. with `off` this cannot happen. a prompt hook in his shell that
   writes `\e[>4m` inside tmux would end it; not added: his shell's file is
   outside this record.
3. skid's own `send-keys`, and the phone's control row, reach an agent that
   asked in that long form: ctrl+c as `\e[99;5u`, not `\x03`, and every
   other ctrl chord alike; return, tab, escape and backspace are unchanged,
   and so is a paste (run). it is the form the agent asked for, and the one
   ghostty sends it outside tmux. real agents NOT_RUN.
4. his own tmux clients: tmux asks a terminal it recognises for the keys
   while attached and gives them back on detach (run). a client that dies
   without detaching, as when ssh drops, leaves that terminal asking, and its
   tab's shell gets the long forms until `reset` (reasoned, not run). agents
   in plain tmux get shift+enter too.
5. a program that asks for the keys but reads only the older `27;…~` form
   gets `csi-u`. claude code and codex do not; other programs on the hosts
   are not audited.
6. tmux before 3.5 has no `extended-keys-format`. dev-server installs the
   latest tmux on every host, but a server left running from before 3.5
   fails the reload on that line, with the lines before it already applied,
   and fails it again on every apply until the server is restarted (run on
   3.8 with an unknown option standing in). the failure is left loud: on an
   older tmux codex would not get the keys anyway.
7. on the phone shift+enter is still a plain return: its keyboard sends
   one.
8. `skid enter` reads its chord only when the key's bytes come in one read,
   as a terminal writes them. a form cut in two by the link goes to the
   session as typed, and he presses it again.

## evidence

macbook, 2026-11-30, private tmux 3.8 servers, a pty as ghostty, the gateway's
own attach command nested (`~/Documents/code/tabs-scratch/study/extended-keys.md`,
scripts in `spike/extended-keys/`): the table of setting by program by bytes;
bash and zsh under each setting; a live reload; a dead agent; skid's
`send-keys`; what makes the host ask its terminal.

macbook, 2026-12-02, the whole chain (`spike/extended-keys-chain/real_chain.py`
under the tabs rig): the stand-in terminal sending ghostty's bytes, the real
browser, compositor, stage, websocket and gateway built from this branch at
`f6b881da`, and a private session server that loaded dev-server's file as
committed at `5f9d983` by `source-file`. the server went from `off` and
`xterm` to `on` and `csi-u`.

| program in the session | shift+enter | ctrl+enter | option+enter | enter | ctrl+c |
| --- | --- | --- | --- | --- | --- |
| asks nothing | `\r` | `\r` | `\e\r` | `\r` | `\x03` |
| asks as claude code | `\e[13;2u` | `\e[13;5u` | `\e[13;3u` | `\r` | `\e[99;5u` |
| asks as codex | `\e[13;2u` | `\e[13;5u` | `\e[13;3u` | `\r` | `\e[99;5u` |

the asking programs write the bytes read from claude code 2.1.333 and codex
0.171.0; neither agent was started.

`skid enter`, same day (`suite/tests/xkeys_detach.py` in the tabs rig, the
fix as commit `0184618c` on `feat/tabs`, the build before it for
comparison): with the two lines the host asks the terminal for the keys
through `skid enter` (the stand-in goes to `Ext 2`; without them it stays
`VT10x`). before the fix `\e[27;5;93~` or
`\e[93;5u` then `d` did not detach and the program read `\x1dd`; after it
each of the three forms then `d` detaches and gives the terminal back, a
form twice sends one `ctrl-]`, a form then `x` sends both, a `d` after a
finished chord is a plain `d`, and a lone escape reaches the program in
about 20 ms on both builds. a reviewer's copy that never cleared the pending
`ctrl-]` fails the same test. ghostty 1.4.0's source (`key_encode.zig`, read)
sends ctrl+] as `\e[27;5;93~` once asked and leaves caps lock and num lock
out of the number.

## not known

- real claude code and codex: that they take `\e[13;2u` as a new line,
  `\e[13;5u` as send, and `\e[99;5u` as their interrupt. only he can spend an
  account.
- real ghostty's bytes for these keys (read from its source, not
  captured).
- no test in the repository guards `skid enter`'s chord; the repository
  keeps none by its rule. this break went unseen until a review ran it.
- the hosts: their tmux versions and whether an apply is safe now.
- linux tmux. only darwin 3.8 ran.

## resolved when

the dev-server change is merged and applied on each host, and in ghostty on
each host shift+enter typed into claude code in a skid session starts a new
line and ctrl+enter sends; or the owner says he does not want it.
