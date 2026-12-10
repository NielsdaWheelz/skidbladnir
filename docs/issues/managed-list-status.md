# managed list drops the worker's status

on december 10, 2026, all five managed desktop rows on skid v0.41.4 showed `native_unobserved` in `skid list --machine desktop --json=screen/1`. direct `skid info HANDLE --machine desktop --explain --json=screen/1` calls reported `worker.status` and `idle/none` for all five. a second list still reported unknown. the sample covered the work profile.

the gateway asks the bound worker for status, keeps its selection, and publishes agent identity and selection. when the current row has neither a display nor a status, the list decoder substitutes `native_unobserved`. the text list rendered a managed codex row as `terminal · native agy` because the presenter gives that label to the native source. [worker read](../../internal/agentcontrol/enrich.go) · [publication](../../internal/gateway/lifecycle_visit.go) · [decoder](../../internal/fleetclient/current.go) · [presenter](../../internal/api/status.go)

resolved when a stable bound worker reports the same activity, interaction and notice in list and direct inspection at idle, at work and while waiting, and an unavailable or replaced writer cannot lend a stale status to the row.

candidate 24085de4 passed the live managed codex worker, direct inspect and list checks. the installed fleet still serves the earlier protocol. [rehearsal evidence](../session-status.md#rehearsal-and-fleet-evidence)

real managed codex and claude rehearsals agreed on pending decisions. the separate status sweep reported working and idle within 109 ms of the matching worker reading. physical phone and installed gateway delivery remain open.
