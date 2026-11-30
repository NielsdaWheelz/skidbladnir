# typed results at the fleet client boundary

at `98ff95ce`, 53 call sites asserted a concrete type on
`fleetclient.Result.Value` across the darwin/arm64 and linux/amd64 builds.
a change to an operation’s returned type can compile and then panic in its
consumer. the two account reads now return a typed observation. this removes one of
the 53 assertions and a second assertion on the decoder’s local result.
the remaining 52 include inventory and command consumers. [opening transport](https://github.com/NielsdaWheelz/skidbladnir/blob/98ff95ce/internal/fleetclient/client.go#L454)

close when each remaining assertion is either covered by a typed producer and
consumer or has an explicit runtime check with a verified failure outcome.
preserve each operation’s wire shape and dispatch semantics.
