# private shells can outlive their outer terminal

on december 9, 2026, macbook's older tmux server had dozens of live private shells with no outer pane and no attached client. one still ran a native codex chat. the private server already had the `client-detached` cleanup hook. this proves the condition can survive the hook, not which path caused it.

the upgrade must leave these processes and histories alone. an orphan is not a visible session, a writer claim, or a restore candidate. a missing outer pane alone cannot prove the shell exited.

resolve by reproducing the loss of the permanent anchor on an isolated server. distinguish explicit close, client failure, and outer server loss. prove what should remain reachable in each case and that no surviving shell or chat is killed or reopened by mistake.
