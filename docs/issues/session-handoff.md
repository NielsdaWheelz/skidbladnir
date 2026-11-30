# exact-session handoff between devices

status: exploratory product proposal from the
[workspace review](workspace-coherence.md), not an existing deep-link capability.

problem: work can be opened from enrolled devices, but there is no explicit
user-facing handoff that carries the exact selected session to another client.
the owner must find it again and verify that it is the same work.

impact: continuity across laptop and phone is interrupted by navigation and
identity reconstruction, even though execution need not move.

evidence: existing target/reference types in `internal/fleetclient/request.go`,
`terminalclient`, phone `SessionTarget` / `SkidbladnirController.kt`, and the
notification entry path. this issue proposes reusing identities, not copying
terminal content, provider transcripts or authorization.
