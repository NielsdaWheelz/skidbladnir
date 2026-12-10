# a failed reset offer's issue outlives the banked resets

problem: when the cursor's codex account fails to prepare, its offer is
failed and the status row carries `error · reset details unavailable`. if the
account's banked count then falls to zero, the page stops preparing it but
nothing clears the failed offer, so the issue stays while `quota` shows,
until the cursor moves to another account or the page closes. `ctrl-r` does
not clear it.

impact: rare and cosmetic. the issue names details the block no longer
offers; nothing can be spent.

evidence: in `internal/sessionui/usage_quota.go` at `3c0449d8`,
`prepareQuotaDetails` returns before touching the offer at a count of zero
and only a cursor move or close replaces it; `acceptUsage`
(`internal/sessionui/usage.go`) withdraws only a ready offer; the issue in
`internal/sessionui/status_sources.go` holds while the offer is failed on the
quota view. source reading; not reproduced.

resolved when the issue leaves once the account has no banked reset.
