# terminal transport replacement is deferred

problem: process awareness, terminal output access and tui reading and selection
friction motivated replacing tmux, but they have different owners. whether a
control-mode client or an owned pty runtime best meets the remaining terminal
requirements is not established.

the ownership cutover retains tmux and assigns
its supervision to a native service. that settles process ownership; replacing the
terminal transport remains deferred and is outside that cutover.

impact: choosing from the shared symptom could create a new process-lifetime
owner without solving conversation identity or history, or keep a bridge whose
state-restoration complexity exceeds the runtime it avoids.

evidence: the [research](https://github.com/NielsdaWheelz/skidbladnir/blob/12b15163d9faf529416d486e0156b8b83821fa4a/docs/terminal-runtime-research.md)
records source, product precedents, specialist disagreement, trade-offs and
candidate experiments. ordinary attachment reads tmux's rendered output; control
mode exposes pane output; an owned pty still establishes neither provider turn
state nor complete fullscreen history. no candidate was exercised.
