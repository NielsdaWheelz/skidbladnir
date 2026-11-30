# phone backgrounding loses the selected terminal context

status: improvement proposal from the [workspace review](workspace-coherence.md),
not an approved change to phone lifecycle behavior.

problem: `SkidbladnirController.stopForBackground` cancels the client foreground
lifetime, closes its attachment and publishes the dashboard. returning therefore
requires finding and reopening the terminal. this does not stop tmux or provider
work. activity/process recreation also returns to the dashboard by contract.

impact: short interruptions and phone locking break continuity even though the
remote session still exists. recreating context becomes an ordinary repeated task.

evidence: `SkidbladnirController.kt:251-264`, `enterTerminal` at 783,
`TerminalAttachment.kt`, and phone terminal invariants.
the source baseline and `NOT_RUN` limits are in the workspace review; no physical
phone reproduction was performed for this proposal.
