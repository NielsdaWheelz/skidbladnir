# bare escape can miss 400 ms while tmux awaits terminal replies

a direct terminal seat closed the inspector in 61–77 ms across ten bare escape presses when the terminal answered its capability queries. an earlier rehearsal measured 557–577 ms with unanswered queries. tmux 3.8 imposes a 500 ms ambiguity timer during outstanding terminal queries even with `escape-time 0`. [tmux parser](https://github.com/tmux/tmux/blob/3.8/tty-keys.c#L921-L949)

reproduce with a private compositor, a visible f2 inspector and a pty that does not reply to the capability requests. time physical escape injection to the first restored frame. resolved when every supported terminal path meets 400 ms under the same test, including while negotiating capabilities. the desktop cutover leaves tmux's shared input protocol in place.
