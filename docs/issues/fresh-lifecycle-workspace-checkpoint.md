# fresh lifecycle hosts cannot read their own workspace checkpoint

a new lifecycle host can write a checkpoint that it rejects on its next gateway start. recovery becomes `broken` at `checkpoint_read` even though the terminal service and live sessions survived. this leaves the workspace without normal recovery if the terminal service later dies. the installer’s drained-workspace check shares the same reader, so it can also refuse an otherwise valid checkpoint. close itself continued to work in the rehearsal.

`serve` bootstraps sqlite and installs it as the recovery authority. `sessions.StartRecovery` then skips initialization of the old branch store. `readCheckpointWith` still requires that store’s `session-branches-<machine>.json.format` marker containing `2\n`. the supported fresh-install code does not publish that marker. an existing converted installation may carry it from the preceding release. macbook had the exact `2\n` marker when inspected read-only on 2026-12-08.

to reproduce, use a private clean host with a running terminal service, open a shell, let the gateway write a checkpoint, then restart only the gateway. do not seed the old marker. the macbook family rehearsal logged `checkpoint_read` / `invalid` on restart without the marker. with the marker present, the same clean-room sequence accepted the checkpoint. the negative run’s family behavior passed and its early socket assertion failed in fixture teardown. the runner removed that checkout. the follow-up passed both the family check and verified teardown of the four fixture terminal processes.

evidence on macbook under `~/.local/state/dev-server/evidence/`:

- `skid-session-close-family-live-20261208-b/family.txt` sha256 `057a718f25914c636f7bfe296ccdf6959016ba92ebeb5d0dad0e3fc60eba4240`
- `skid-session-close-family-live-20261208-c/gateway-root.txt` sha256 `788523fc61952260904b7033a6fbdf7d2a1172ad802c1df214dd53d8f2d5f07b`

done when a new host can write and read its checkpoint across a gateway restart, recover after terminal-service loss, and pass the drained-workspace check without creating an old branch-store marker. preserve verified predecessor conversion and reject invalid checkpoints.
