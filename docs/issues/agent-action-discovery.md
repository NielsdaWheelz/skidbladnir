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

## managed orchestration

on december 8 the installed v0.40.2 automation guide illustrated a send followed
by a screen read and a wait for idle. at `8cc0acb1` the managed send already
returns an input receipt. a queued input can still be pending when an earlier
turn finishes. the status sample cannot identify the answer owed to that input.
the existing managed delegation path already returns a child's result to its
recorded parent. ordinary peer messages still carry the return address in prose.
[cli examples](../../internal/agentcli/run.go) · [status wait](../../internal/fleetclient/wait.go) · [delegated return](../../internal/gateway/agent_delegation.go)

the proposed change lets an ordinary managed caller wait on the input or task
receipt, resume that wait from another process, and read scoped conversation
items by cursor. show the current receipt, an attributable question, or the
verified outcome. keep raw screen observation explicit. for independent work
use the existing queue and result binding. for steering, identify the shared
turn. route peer responses by their originating input when a response is wanted.

resolved when two callers can submit identical briefs, lose one submit reply,
and recover each answer from its own reference while unrelated work finishes.
the waiting caller can answer an intervening question by its id and resume the
same wait. a delegate returns to the recorded parent after reconnecting. these
journeys should work using only the documented public commands.

## implementation contract

[managed orchestration](../managed-orchestration.md) specifies the coordinated hard cut, including independent send defaults, return custody, exact stop scope, nested joins and live acceptance. opus 5.5 passed the exact design at sha256 `ed6bcf995807c0ac04327005980839241e802d7cbce1bc4b998eae1b4140324b` after rereview. the issue stays open until the public journeys pass on the deployed contract.
