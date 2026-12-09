# fix native codex idle detection

use the status codex already sends to its terminal. pass it to the existing ready detector. reopening a completed chat should show `idle` quietly. finishing a turn that the hub observed working should show `idle` and produce one ready alert.

## what broke

skid guesses activity from visible text. codex can fold the line that tells skid a turn finished. in one live pane skid saw work, then returned `unknown` both five seconds before and 48 seconds after completion. the ready detector was waiting for idle. [incident and reproduction](issues/native-codex-idle.md)

## what to change

1. **read the pane.** codex emits a terminal status report called osc 7501. the installed tmux build lacks the upstream reader. adapt it in the pinned fork and read it through the existing guarded pane observation. stamp each report with its pane lifetime and observed foreground. the hub uses the exact pane and agent provider, pid and process birth already in the inventory. retain the main report and scoped startup dialogs separately. clearing a dialog reveals the main report. a main clear, missing report or observed foreground replacement gives unknown activity until a fresh main report arrives. subscribe before reading the first snapshot. signal each change, including in a detached pane. [codex emitter](https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/tui/src/terminal_program_status.rs) · [tmux parser](https://github.com/tmux/tmux/commit/434ab3a25072837616c34f6d6256f82f52ed988b) · [pane observation](../internal/tmux/observation.go)
2. **publish one status.** map main `working` to working and `idle` or `done` to idle. `blocked` reports a request and `error` reports a notice. neither establishes idle. keep activity, interaction and notice as separate fields. preserve visible prompts, menus, errors, interruptions and the existing checks for safe typing. delete the screen rules that guess codex activity. use `codex_pane` when a report contributes evidence. without a report, visible interaction still works and activity remains unknown. identify the source in `skid info --explain`. [codex reader](../internal/agentcontrol/codex.go) · [status contract](../internal/api/status.go)
3. **feed the existing alert.** in both `observe` and `project`, add `codex_pane` to the existing `screen` and `terminal` source check. the separate `native` branch belongs to agy. the existing rule requires work or a human request followed by idle with no interaction and no notice in the same eligible foreground. the first idle reading stays quiet. repeated idle readings retain the same alert id. publish a changed pane status on the existing current watch after it is readable. the signal triggers the hub’s existing inventory read. that read supplies the detector. its five-second poll alone exceeds the foreground timing budget. notification handling and delivery stay with their current owners. [hub rule](../internal/notifier/transitions.go) · [observer](../internal/notifier/observer.go) · [current watch](../internal/fleetclient/current.go)

ship skid clients, gateways and the companion tmux 3.8-skid2 pin together. the deployment workflow drains existing tmux servers before replacing them. the new source value is a hard cut with no old-client translation. the companion dev-server commit is `979e024`.

the unit of observation is the displayed native terminal. following a conversation after the user switches away is outside this fix.

## acceptance

- **red.** use a disposable native codex pane. at 80×24, reproduce the folded completion that reads unknown. capture the current reading and independent turn outcome.
- **green.** reopen a completed chat and verify idle with zero alerts. in the same foreground, start a real turn and observe working while the answer streams. let it finish with the completion line offscreen. verify idle in skid, one ready episode at the hub and one alert on an enrolled client. reread idle and verify the same episode id and no second alert.
- **guards.** exercise a startup dialog over idle, an error notice, a detached pane and a foreground replacement. a pending request or visible notice prevents ready. a replacement cannot inherit the old pane report. verify typing still refuses a changed editor.
- **timing and refactor.** on healthy connected clients, measure both paths from the codex report. time the visible badge on every state change and the visible ready indication on every qualifying return. take ten runs per path. each worst upper bound must be ≤400 ms. measure background notification delivery separately. rerun the same journeys after deleting the old activity heuristics. the three displaced helpers measured 83 production lines and 26 decision sites. target ≤16 lines and ≤5 sites for their replacement, counting tmux and skid glue. report net changes and any miss. retain the results and delete the temporary live harness. [tmux cutover](native-terminal-controls.md)

the [hub model](models/codex-readiness/HubPolicy.tla) checked existing ready eligibility over 204 states. the [pane model](models/codex-readiness/PaneWatch.tla) checked 64,197 states over one pane, three foreground lifetimes and one subscriber. clearing a dialog preserves the main report. replacement cannot inherit a report or look like an idle transition in an earlier lifetime. five faulty variants produced counterexamples. the model covers observed replacement and delivery after a fresh sample. actual terminal bytes, transport and latency require the live check.

## qualification

macbook, 2026-12-08. the exact final skid production source was rehearsed with the companion 3.8-skid2 pin. the stock red run saw working, a codex completion and a native `done` report. the old detector still read `unknown` and the hub stayed armed after another poll. the final run reopened quietly and returned one stable ready episode after a folded completion. the same path worked without an attached pane viewer. a changed editor refused input. tmux rejected stale status across replacement and respawn. a separate live protocol fixture held a startup permission dialog over idle and then an error. both projected the existing action notice without ready while present.

ten final turns stayed within 400 ms on the connected desktop. the worst upper bounds were 96.3 ms for the working badge and 95.9 ms each for idle and ready. the separately authorized macos fixture recorded one non-silent ready post and one matching notification center item, within 376.1 ms of the report. this does not measure physical sound or android notification latency.

the screen classifier removed 201 net lines. the full skid production diff added 108 net lines. the companion tmux parser and watch added 188 c/header lines and removed four, excluding blank lines, comments and brace-only lines. its 37 new decision sites already exceed the proposed five-site target. the replacement missed the size target across both repositories.

the macbook checks used stock codex 0.174.0. host and android engineering checks and the macos and linux-amd64 tmux builds passed. the prototype was qualified in isolation. no fleet was updated.
