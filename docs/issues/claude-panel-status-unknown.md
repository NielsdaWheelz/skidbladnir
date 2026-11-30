# claude task-panel rows block idle

problem: a claude composer can be visibly ready while a non-main agent or
workflow row sits in the task panel below it. `claudeReadFooter` marks every
non-main panel row `extra` (`internal/agentcontrol/claude_composer.go:454`) and
`claudeComposer` refuses idle on it (`:92`), even when the row reads `idle`,
`waiting`, `awaiting approval` or `N idle agents`. without other work evidence,
activity stays unknown, reason `partial`. row 11 of the
claude grammar
specifies this; it is an accepted limit.

impact: the session shows status unknown after a good capture. idle wait, ready
attention and guarded send (working or idle only,
`internal/agentcontrol/terminal.go:133`) all refuse it. dropping the veto without
stronger evidence is unsound: a ready composer says nothing about background work.

evidence: 2026-10-20, read-only on the macbook (v0.19.5): a claude 2.1.300 pane
(119x60) read unknown/partial with every other idle prerequisite met; removing only
the panel tail from the captured observation made it idle. a 2.1.302 session
without the row read idle. the row's real background state is unverified.

reproduce: with a ready claude composer above a non-main panel row whose state the
grammar cannot establish, run `skid info <handle> --explain`; expect unknown,
reason partial.
