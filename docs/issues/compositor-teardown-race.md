# The browser's private directory can be removed under a stage still writing

Problem: `compositor.Launch` kills its private tmux server and then removes its
`skid-rail-*` directory with `os.RemoveAll`. A stage that the kill hangs up
writes its `outcome-N` file into that directory on its way out
(`runStage` in `internal/agentcli/pane.go`). Launch does not wait for the stage,
so the write can land while the directory is being removed.

Impact: quitting skid beside a session can occasionally exit 1 with `remove
private directory: …` and leave a `skid-rail-*` directory holding one outcome
file in `TMPDIR`. No session is affected: the visit has already ended.

Evidence: the sidebar change's temporary end-to-end tests ran the real
`compositor.Launch` with a stand-in stage that writes its outcome as `runStage`
does. Ending the browser beside a session, 1 of 90 concurrent runs left a
directory holding only `outcome-1` (`terminal detached`). With the stage ended
first, 0 of 180 did. The real stage was not run, so its timing is inferred.

Resolved when: Launch ends its stage before removing the directory, or the
removal tolerates the late file, and repeated quits beside a session leave no
`skid-rail-*` directory and exit 0.
