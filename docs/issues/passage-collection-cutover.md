# passage cutover across the fleet

the live conversation release changes the gateway routes, worker protocol and
phone editor. an offline phone can return with an old outbox. an old managed
worker can still submit from its tty on its own.

before enabling the new feature on any fleet host, stop old passage clients and
quiesce old managed worker writers. let unrelated jobs finish under their
existing owners. an already-contacted provider may finish its action. never
drain a retired passage queue or replay an old action. preserve provider
journals and ordinary workspace state.

with the old gateway and passage writers stopped, move `reviews.json`, the
`desktop-drafts` directory and the old worker passage receipts out of runtime
lookup into a private quarantine on the same filesystem. leave ordinary job
state in place. retire phone passage drafts and outboxes on the first launch of
the new app. verify a rollback starts with an empty legacy passage namespace.

install the verified worker pin and gateway on the declared hosts. each
destination should advertise the new gateway and worker protocol. update
desktop and phone from the same release. a stale phone and a reachable old
worker must each stop before a reservation, with an update message naming the
component. the new action store is `passage-actions.json`.

macbook and the paired phone were staged locally on december 1. the follow-up
gateway `a3f2f73b` and worker `c21b6a9` include the native launch and initial
prompt fixes. both clients report `0.35.0`. the installed gateway answered
inventory for 14 sessions after restart. tmux kept its process and launch
configuration. the mac had no old passage paths to quarantine.
invoke the installer with the saved terminal service environment to avoid
turning a shell path difference into a runtime replacement. other hosts still
need their coordinated cutover.

close after a detached upgrade rehearsal and both physical client journeys
pass. record the named revisions, cleanup and receipt hash separately. see the
[implementation spec](../terminal-passages.md#hard-cut-and-proof).
