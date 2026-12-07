# native codex panes hide closed chats

[implementation spec and release checks](../saved-chat-catalog.md)

on desktop on 2026-12-07, skid v0.38.0 returned http 503 in 15 ms for the first `recent` page of `work2`. the same endpoint returned 200 for `work`. eight native codex foregrounds used the work2 home. one suffices.

at 17:39 utc the browser's actual request to dev-server and macbook (`POST /v1/agent-conversations`, `closedOnly=true`, `shelf=recent`) returned 503 for `personal`, `work` and `work2` on both hosts in 0.12–0.14 seconds. dev-server had 1, 2 and 1 native codex panes in those profiles. macbook had 4, 7 and 4. the two claude profiles returned 42 and 8 rows on dev-server and 60 each on macbook. dev-server's ordinary active picker returned 60 personal codex rows while its closed picker refused the same profile.

open a native codex pane and request recent chats for its profile with shift+r. in `internal/sessions/closed_conversations.go`, the gateway must identify the live threads before it calls the catalog. for a native pane it calls `NativeProcessThread`, whose only implemented provider is claude. the empty result rejects the whole page. the resulting `AgentConversationsUnavailable` hides which check failed.

one native process can hold several threads. on desktop, seven codex processes held 22 thread writer locks in the work2 home. the proposed repair is to use the held thread ids within the account alongside skid's managed writers. codex can leave lock files on disk after release. verify actual ownership against the installed provider's locking contract on both operating systems. [codex 0.174.0 writer ownership](https://github.com/openai/codex/blob/2d42293d1d32079068f1e4ed8aa70fdbf146ec01/codex-rs/rollout/src/writer_lock.rs#L41-L109)

resolve when the picker can show verified closed chats alongside a live native codex pane in the same account, excludes its occupied threads, and identifies ownership uncertainty when proof is unavailable. exercise a process with multiple loaded threads and a thread switch during the read. resuming must still recheck ownership before opening a writer. the [separate catalog reader failure](segmented-codex-catalog.md) also affects work2.

the candidate separates ordinary history from writer inspection. the detached macbook rehearsal exercised an independent stock codex process with several held threads, a released lock file, a pending launch, an alias and an unqualified writer. competing opens ran on macos and a full amd64 linux kernel. macos could establish that a thread was held but could not attribute its lock to the launching pid. skid keeps that native receipt unconfirmed. read-only history and preview remain available.

the incident stays open for installed verification. after rollout, repeat the original desktop journey against dev-server and macbook with the native panes open. record which known free and occupied chats appear with the filter off and on.
