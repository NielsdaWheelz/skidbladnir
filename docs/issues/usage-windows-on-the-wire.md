# allowance windows are projected by each client

problem: the gateway sends each profile's readings in their provider's
shape, `api.QuotaProfileView`: codex `FiveHour`, `SevenDay` and `Meters`,
claude `ClaudeUsage`, antigravity buckets. each client turns them into
windows itself. the desktop usage page's `pageWindows`
(`internal/sessionui/usage.go`) is the only normalised form. the `u` band
builds its own three windows (`usageRows`, `claudeWindow`), the `/usage`
report its own lines (`internal/sessionui/usage_report.go`) and android its
own (`ForgeQuota.kt`, `ForgeQuotaScreen.kt`).

impact: the phone cannot draw the page's rows and the report cannot read
them. a provider change is made once per client, and the clients can
disagree on which windows exist. the page leaves out a `codex` meter that
restates the own windows, where the report drops only repeated lines; the
page keeps a claude window whose refill was cleared and whose amount is
unread, which the band drops.

evidence: source reading at `3c0449d8`. the usage page's plan kept the wire,
the gateway and android out of its scope.

resolved when the gateway sends normalised windows (meter, length, balance,
usable share, refill, age) and the page, the band, the report and android
draw from them.
