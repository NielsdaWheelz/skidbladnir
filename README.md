<img src="site/assets/ship-mark.svg" alt="The Skíðblaðnir ship mark" width="96">

# Skíðblaðnir

Every tmux session on every machine you own, on your desktop and your Android
phone. The same live terminals, straight over your tailnet. Nothing hosted, no
skid account, nothing to migrate.

> It is so great that all the Æsir may man it, with their weapons and armaments,
> and it has a favoring wind as soon as the sail is hoisted, whithersoever it is
> bound; but … it may be folded together like a napkin and kept in one's pouch.
>
> — *Gylfaginning* 43, in Arthur Gilchrist Brodeur's 1916 translation of the *Prose Edda*

- **Room for all:** every session on every machine.
- **A fair wind wherever it's bound:** straight over your tailnet, with no relay of
  ours.
- **Folds into a pouch:** your phone.

A small gateway on each computer runs beside its tmux. The session browser (a terminal UI on any of those computers) and
the Android app list every session on every computer. From either you open a
terminal, or an agent such as Codex or Claude Code, and attach to the same live
terminal the other sees; detach, and the work keeps running in tmux. On a terminal
110 columns wide or more, the browser keeps its list beside the session you attach.
The phone is a terminal, not a chat view. skid itself hosts nothing and has no account;
Tailscale needs an account, and may carry traffic through its encrypted DERP
relays when no direct path exists.

Skíðblaðnir is a single-user prototype, built and run by one person.

[![The same terminal on a desktop and a phone: the desktop runs git log and detaches, the phone opens the terminal and runs ls, and the desktop returns to find it.](site/assets/continuity.png)](site/assets/continuity.mp4)

[Releases](https://github.com/NielsdaWheelz/skidbladnir/releases) · [Website](https://skid.nielseriknandal.com/) · [License](LICENSE)
