# qualify numbered tabs with managed conversations

the owner chose to finish the managed rc first and integrate numbered tabs separately. main at `7408890a` contains pr 490. a trial merge into the rc found 12 conflicts spanning the terminal client, compositor, conversation and browser layouts, and their design notes. pr 489 must reconcile them before merging to main.

preserve both the tab's terminal identity and the managed conversation's exact writer. on the combined build, open a shell and a managed agent in separate numbered tabs. switch and resize, return from the reader with ctrl-], fail one open, and reopen the original tab. verify where keyboard input goes and that both original sessions survive. then rerun the host gate and verify github reports a clean merge.
