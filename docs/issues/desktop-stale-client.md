# the desktop browser outlives its release without saying so

an upgrade replaces the release directory under a running browser. the process keeps its old code and nothing in the window says so. `skid --version` in a new shell reports the new release, which makes the stale window look current.

impact: the owner sees behaviour the installed release has already changed and reports it as a defect.

evidence: 2026-12-08 on desktop. the browser's `/proc/<pid>/exe` pointed at `releases/v0.39.0-d90e4630…/skidbladnir (deleted)` while `skid --version` printed `v0.40.2 75380f80`. the window had been open since 2026-12-07 21:25, about forty minutes before `v0.40.0` was cut. it showed the settled shelf directly under the sessions; docking shipped in `v0.40.0`.

reproduce: open the browser, install a newer release, keep the window open.

resolved when a browser whose release was replaced says so in window status and names the remedy, or replaces itself without losing the shown session. verify by upgrading under an open browser on each desktop platform.
