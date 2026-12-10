# spend retries old gateways without `at`

problem: the usage page's spend view asks each machine for history ending at
the viewer's clock (`at`). when a gateway answers `InvalidRequest`,
`loadSpend` (`internal/sessionui/usage_spend_sources.go`) asks it
again without `at`, for a gateway that predates the parameter. the owner
ruled on 2026-12-09 that the retry stays until every host is current.

impact: a branch kept for old hosts, and one extra request per read to a
gateway that refuses the first. it may serve no release: the history route
(`ac534bac`) and `at` (`909913a7`) both first shipped in v0.38.0, and a
v0.37.0 gateway answers any unknown route `InvalidRequest`, so its retry is
refused too. only a build between those two commits answers it.

evidence: the `failure.Code == "InvalidRequest"` branch in
`loadSpend` (named `loadUsageHistory` at `3c0449d8`). `git tag --contains` names v0.38.0 first
for both commits. v0.37.0's `internal/gateway/gateway.go` routes `/` to
`errorInvalidRequest`. huawei last reported v0.32.1 on 2026-12-01
([huawei quota cutover](global-profile-usage.md)).

resolved when every host runs v0.38.0 or later and the retry is deleted.
