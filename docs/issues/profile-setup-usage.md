# profile setup and phone account visibility

status: usability proposal from the [workspace review](workspace-coherence.md).

problem: multiple native profile commands already work and desktop usage already
exists, but configuring and checking those profiles remains a manual task. a launch profile is not proof of the foreground account.

impact: choosing a subscription requires remembering commands, host setup and
account attribution. hiding uncertainty could cause the wrong account to be used
or suggest allowance that was never observed.

evidence: `internal/hostconfig/config.go`, `internal/agentruntime/profile.go`
(`ResolveProfiles`, `MatchProfile`, `AccountScope`), `internal/sessions/create.go`,
`internal/quota/quota.go`, `internal/gateway/usage.go`,
`internal/sessionui/usage.go` and phone `ForgeSheet.kt`. forge reads usage for the selected machine and
profile. `accountScope` identifies the configured provider and canonical home.
sharing a codex balance across profiles requires a verified user and workspace.
