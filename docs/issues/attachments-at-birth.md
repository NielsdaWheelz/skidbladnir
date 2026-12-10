# attachments and messages at birth

the desktop create form no longer carries a first message, attachments, window captures, model fan-out or a base branch ([desktop bar](../desktop-bar.md) O2, cut 5). a session is born empty, and its first message goes from the chat after birth.

that is two steps where there was one. files and window captures go through the chat's attach question once the session exists. starting one prompt on several models, each in its own worktree at one chosen base, is gone from the desktop. the cli still starts each one, text only: `skid start --worktree --base-ref REF --model M --stdin`. a desktop new worktree now always starts at the host's default base. the per-launch model and effort override (`ctrl-e`, "this launch") survives until cut 9.

evidence: at `172e204e`, `internal/sessionui/create_prompt.go`, `captureInitialWindow` in `window_capture.go`, `internal/fleetclient/draft_input.go` and `PrepareInitialAttachment` in `fleetclient/attachment_intake.go` carried this; cut 5 deleted them and the post-birth send in `create_background.go`. the host's fan-out gate (`RequireGitProject`, `AgentWorktreesRequest.InspectBaseRef`) lost its only producer and went in the same cut. a launch journal saved by an earlier build whose session was born but whose first message was still unsent now recovers as created: the message is dropped and its `files/` copy stays on disk. cut 6 replaces that journal.

this is resolved when the owner either accepts post-birth sending as final (delete this file), or names a replacement: a create slot that queues one message with attachments under the launch key, with a journey showing the message and files arrive exactly once after a client restart between the put and the send.
