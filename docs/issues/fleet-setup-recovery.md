# make fleet setup and recovery intelligible

status: product improvement proposal from the
[workspace review](workspace-coherence.md), not a diagnosed pairing failure.

problem: the reviews value setup that makes several computers feel like one place
to work. skid already has stable identity, invitations, enrollment and direct
access, but those mechanisms need a coherent user journey with stage-specific
recovery. a vague connection error cannot tell the owner what to repair.

impact: the owner may repeat pairing or change healthy configuration when the
actual failure is network reachability, authentication, version or hub availability.

evidence: `cmd/skidbladnir/fleet_cli.go`, `internal/fleet/{fleet,hub,member}.go`,
`internal/fleetclient/config.go`, phone `FleetClient.kt`, `FleetInvite.kt`,
`MachineStore.kt`, and fleet/trust contracts.
no current setup journey or competitor runtime was exercised.
