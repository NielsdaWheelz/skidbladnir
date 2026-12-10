# private shells can outlive their outer terminal

on december 9, 2026, macbook's older tmux server had dozens of live private shells with no outer pane and no attached client. one still ran a native codex chat. the private server already had the `client-detached` cleanup hook. this proves the condition can survive the hook, not which path caused it.

registered terminals now use the exact private generation for survival, reattach, and close. losing the outer pane leaves the same terminal open and visibly detached. outer workspace recovery must not spawn a replacement for that generation.

pre-cutover panes that never received a binding remain a separate cleanup. the december 10 utc audit found 63 such shells without child processes and the live codex chat `diagnose test host routing`, root `01a25832-60ae-76e0-ade3-553c7cc4b47e`. none should be guessed into a slot or batch closed. attach to the existing exact private pane for the chat, and review the shell dispositions separately. resolution means each original pane is either reachable by exact identity or deliberately closed without losing saved work.
