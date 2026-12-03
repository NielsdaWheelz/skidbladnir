# edit a selected earlier prompt

stable t3 returns the selected prompt and its attachments to the composer after rewinding the chat. an eligible private worktree also offers file restoration under separate confirmation. its reference implementations are `ChatOverlayHosts.tsx` and `CheckpointRollbackService.ts` at `bc0f04da94f64b5e487c598761a43b4cf06b2ac9`.

at `08e7d3f7` skid's codex rewind form takes a turn id and calls `thread/revert`. claude exposes its native checkpoint forms. there is no verified shared client action that restores the selected prompt and files under the reference's worktree rules.

close after signed sessions on both providers return the exact draft and attachments once. test chat-only rewind, confirmed file restoration in an isolated checkout, refusal of file restoration in a shared checkout, and the visible result when only one part succeeds. [scope](../managed-session-references.md#input-and-history)
