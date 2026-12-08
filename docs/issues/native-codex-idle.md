# completed native codex turns can stay unknown

at 18:06:13 utc on 2026-12-08, all four gateways answered. four of eight native codex panes reported `unknown/none/partial`, two idle and two working. the two managed codex sessions also reported idle.

- on desktop with skid v0.40.2 and codex 0.174.0, the foreground processes for `t-d706e7031b3aa6f5` and `t-abf05e0ef8e012fc` held primary thread logs recording `task_complete` at 17:54:15 and 18:04:12 utc. their next turns started at 18:06:40 and 18:07:05, after the unknown readings.
- on a subsequent turn of `t-d706e7031b3aa6f5`, skid recognized working at 18:10:08. the pane then matched `codex.activity.prompt_pending` both five seconds before and 48 seconds after the primary thread recorded `task_complete` at 18:12:16. the hub returned fresh data with no pending ready for that session at 18:13:47.
- on macbook, two 80×24 panes reopened earlier conversations and showed an answer below a sticky prompt. both matched `codex.activity.prompt_pending`. two other 80×24 panes had the same empty composer and warning, plus a visible completion label. both matched `codex.activity.idle`. the gateway screens establish the difference. the desktop turn logs supply the independent lifecycle check.

skid scans upward from the composer. a completion label establishes idle. a prompt reached first leaves activity unknown, even with an answer on screen. codex can fold intermediate work, move the completion label to the original prompt and then show only the prompt text in the sticky header. an unfinished reply can show the same cues. the notifier arms on observed work or a request and needs clean idle on the same foreground to post ready. an unknown sample leaves the armed episode waiting. [activity classifier](../../internal/agentcontrol/codex.go) · [readiness transition](../../internal/notifier/transitions.go) · [codex turn folding](https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/tui/src/transcript_view/turn_details.rs) · [sticky header](https://github.com/openai/codex/blob/rust-v0.174.0/codex-rs/tui/src/transcript_view/prompt_header.rs)

reproduce by reopening a completed tool-using conversation in an 80×24 pane with its completion label out of view. run `skid info HANDLE --explain --json=screen/1` and compare the reading with the same thread's turn record.

close the issue when reopening the folded pane shows `idle` quietly, a streaming answer shows `working`, and completing an observed turn in the same foreground produces one existing ready alert. repeat the idle read and verify that it stays the same episode. [repair plan](../codex-readiness.md)

the repair passed the isolated macbook reproduction on the branch `fix/codex-native-idle` with its companion tmux pin. this rehearsal did not update the fleet. keep this issue open until the hard cut and an installed disposable-pane check confirm the repair. [qualification](../codex-readiness.md#qualification)
