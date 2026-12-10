# desktop bar: foreground evidence has no event, and linux is unproven

the tmux fork's `pane-program-status` event fires for codex osc 7501 reports and their clearing (`dev-server/lib/tmux-3.8-skid4.patch`). ordinary foreground changes wait for the gateway's 2 s sampler, plus sample and watch latency. the bar spec records that contract in §6.4, §13 and §14. the bar journey harness runs on darwin only.

the darwin `foreground_field` case in `~/.local/state/dev-server/evidence/skid-bar-harness/bar-journeys.py` listens on each fixture server with `wait-for -Er pane-program-status`. on macbook at `172e204e` with tmux 3.8-skid4, it recorded no event around `sleep 600`. the fake codex positive control fired one. see `info.program_status_events` and `verdict.unverified` in `~/.local/state/dev-server/evidence/skid-bar-0.1.3.5-red-172e204e551a.11`.

on dec 10 a linux probe against tmux 3.8-skid4 kept one imported bash birth across idle, `sleep 600`, an ssh stand-in and `true | sleep 600` after its leader exited. the latter two read external at that revision, with unknown foreground for the pipeline. the probe called the sampler directly. gateway timing, privilege restrictions and shell replacement still need the journey below.

an update-only imported row now keeps `open.kind = "direct"` and the same birth-root target, with `agent` and `connection` cleared. the published evidence refreshes. the gateway's existing open checks still apply.

linux reproduction on a disposable host running the fork and a gateway built with cut 3. watch `/v2/current` or poll `skid list --json` for an owned pane and an ordinary tmux pane already admitted as imported.

1. start with both shells at their prompts. both rows show idle.
2. run `sleep 600` in each pane and observe `foreground: "sleep"`. interrupt it and watch idle return.
3. run `sudo vim` as an ordinary gateway user on a system that denies reading the elevated leader's executable. each row shows `foregroundUnknown: true`. the imported row keeps its instance and direct descriptor. a visit is refused until the prompt returns.
4. while both shells survive, upgrade the shell package to a version that unlinks their executable. confirm `/proc/<shell-pid>/exe` ends in ` (deleted)`. both shells read idle if their image base names remain in the shell set. verify that the imported evidence continues to update even if the open check rejects the unlinked image.

resolved when linux evidence records the expected transitions and the imported instance across step 3, confirms the documented post-upgrade behavior, and timestamps ordinary updates within the sampler bound (the journey checks `fresh_within_3s_of_start`). capture the event listener alongside the codex positive control to verify which updates wait for the tick.
