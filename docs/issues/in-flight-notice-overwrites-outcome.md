# A key refused in flight overwrites an outcome

Problem: while a write is in flight every key is refused with `operation in
flight; delivery will be reported` (`onKey`, `internal/sessionui/keys.go`).
That notice replaces whatever notice was drawn, including a visit's outcome
that arrived during the write.

Impact: rare. If a visit ends while a close is in flight and a key is then
pressed before the close lands, the visit's outcome sentence is gone and is
not shown again. Other writes replace the notice with their own result
anyway.

Evidence: 140x40 beside a session, a close held in flight, the stage ends its
visit (`… the host ended the terminal connection; work may continue`), then
`j`: the line becomes the in-flight notice, and once the close lands no notice
is drawn. With the key pressed before the visit ends, the outcome survives.

Resolved when: an outcome that arrives during a write is still drawn after the
write lands, whichever came first, and a refused key still says why it did
nothing. The choice between keeping the outcome and showing the refusal is the
owner's.
