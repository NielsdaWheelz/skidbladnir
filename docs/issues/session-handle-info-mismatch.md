# skid info rejects the session handle from skid list

on 2026-12-10 the owner reported three consecutive sessions for which
`skid info <s2c… handle>`, using the terminal value printed by `skid list`,
returned `SessionIdentityMismatch (not_sent)` and
`the terminal changed. refresh before trying again.` this occurred on
installed v0.41.3 and on the provider identity stack. `skid info t-…` worked.

`internal/agentcli/run.go:1896` calls `RequireLiveTarget` for the live handle
and reports the mismatch at line 1899 on error.

impact is that a user or script cannot inspect a session using the handle
the list provides and must obtain its `t-…` target separately.

resolved when a regression check copies each stable session's `s2c…` terminal
value from `skid list` and verifies that `skid info` returns the same session
as its `t-…` target.
