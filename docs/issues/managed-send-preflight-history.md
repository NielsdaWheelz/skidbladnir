# cli send still waits for transcript history before a new write

the terminal composer reads current controls independently of the transcript. the authenticated cli's `send` still uses the whole latest page to qualify a new write. under a deliberately held transcript read it returned `TerminalTargetChanged` with `not_sent`, even though the exact managed writer was unchanged. a direct authenticated delivery to the same verified writer still worked.

macbook evidence is in `skid-managed-composer-resume-20261209/latency-held` and `latency-held-2`. the first reaches the cli preflight failure and no native start. the second uses the public delivery operation for that independent writer and verifies the native turn and the terminal's own queued reply. this does not identify the cause of the earlier unconfirmed side-chat input.

resolve by reading only the current writer and the actual capabilities needed for the requested cli send. with the archive held, the exact live writer should accept the original write once. a changed writer must still refuse it before dispatch. retain prior-delivery observation and never infer permission from a lost write reply.
