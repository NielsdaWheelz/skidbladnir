# make existing agent controls discoverable

status: documentation/product proposal from the
[workspace review](workspace-coherence.md).

problem: the comparison can suggest skid lacks cross-agent or cross-machine
communication, although its cli already exposes the relevant terminal primitives.
agents may invent fragile tmux/name targeting or ad hoc transports when they do
not understand the existing surface and its receipt semantics.

impact: needless parallel mechanisms, unsafe retries after a nonzero exit, and
confusion between waiting for idle and receiving a task result.

evidence: `internal/agentcli/run.go` owns `skid --help`, automation guidance,
structured envelopes and examples including cross-machine replies.
`internal/fleetclient/{client,request,start,wait}.go` owns routing and compositions.
`--ref` is an exact captured target; display handles resolve once per invocation
and can follow the session's current pane. the gateway owns terminal checks.
