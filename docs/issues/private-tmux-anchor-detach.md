# private shells can outlive their outer terminal

on december 9, 2026, macbook's older tmux server had dozens of live private shells with no outer pane and no attached client. one still ran a native codex chat. the private server already had the `client-detached` cleanup hook. this proves the condition can survive the hook, not which path caused it.

registered terminals now use the exact private generation for survival, reattach, and close. losing the outer pane leaves the same terminal open and visibly detached. outer workspace recovery must not spawn a replacement for that generation.

the december 10 utc audit found 63 unbound shells without child processes and the live codex chat `diagnose test host routing`, root `01a25832-60ae-76e0-ade3-553c7cc4b47e`. an isolated macbook probe showed that a graceful anchor disconnect can leave the private pane alive while the old hook looks up another session. it did not establish the trigger for every historical pane.

the owner authorized closing the 64 reviewed panes on december 10. all 64 exact panes and their processes exited. both tmux servers kept their identities, every other pane from the before sample remained, and the original codex transcript bytes were unchanged.

close this issue once the fixed gateway and clients are rolled out. the old installed build can still lose an anchor and hide a registered terminal.
