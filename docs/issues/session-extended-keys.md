# shift+enter and ctrl+enter reach an agent inside skid as a plain return

problem: in ghostty the compositor asks the terminal for extended keys
(`compositor/compositor.conf:4-5`, and `:10`, which names ghostty alone), so
it receives shift+enter and ctrl+enter as their own keys and passes them to
the session's pane. apple terminal is asked for nothing and sends a plain
return itself. the session then runs
through a second tmux, the host's own, which the gateway attaches to with
`TERM=xterm-256color` (`internal/tmux/attachment.go:66-68`). with that tmux's
`extended-keys` at its default, `off`, both keys come out as `\r`.

impact: inside skid, claude code and codex cannot tell shift+enter (a new
line) from enter, nor claude code ctrl+enter (send now). option+enter and
ctrl+j still work.

## evidence

macbook, 2026-11-30, a replica on private tmux 3.8 servers: a pty as the
terminal, the compositor's key settings, a nested tmux as the session's
(`~/Documents/code/tabs-scratch/spike/keys-pointer`, `run_keys.py sess off`
and `sess always`; outside this repository).

- nested tmux with `extended-keys off`: shift+enter and ctrl+enter arrive as
  `\r`; ctrl+tab as `\t`.
- with `extended-keys always`: shift+enter arrives as `\e[27;2;13~`.
- a tmux started with no config reports `extended-keys off`.
- macbook's `~/.tmux.conf` does not set it. the terminal service runs the
  default server with the user's configuration, so that file decides.

not read: the owner's running tmux servers on any host. their setting decides
whether this is live. claude code's own notes ask for `extended-keys on` and
the `extkeys` feature under tmux.

a constraint this places on the compositor now: it must never bind shift, ctrl
or alt with enter, or the cure here would find them taken ([tabs](tabs.md)
keeps to this).

## resolved when

in ghostty, on each host, shift+enter typed into claude code in a skid
session starts a new line, and ctrl+enter sends; or the owner says he does
not want it.
