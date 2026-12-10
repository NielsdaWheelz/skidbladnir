# provider is untyped and spelled two ways

problem: the provider is a plain string. go and the wire use title case
(`agentruntime.Provider`, roughly 30 `api` fields). config yaml, python's
internals, several hashes and `writer_claim` use lowercase. android tolerates
unknown values as `Unsupported`. each boundary repairs the spelling by hand, with
46 `EqualFold` and 23 `ToLower` in go. for example,
`sessions/agent_conversations.go:431,444` case-folds python's lowercase descriptor
and respells it title case.

impact: no live defect is known. every new boundary must repeat the repair, and a
missed one mismatches silently.

shelved 2026-12-09 by the owner, after two adversarial reviews held the migration.
the plan typed the provider in go, kotlin and python, gave it one lowercase
spelling on every wire, store and hash input, rehashed every derived id, and
migrated each host's state with a one-shot script. the earlier decisions came with
it: strict decoding; automatic discard of what can't be rehashed; phone stores
discarded after settling; the script never shipped. a revival should put them to
the owner again rather than assume them.

what the reviews found, which a revival must answer:

- the cost is in rehashing, not respelling. derived ids are computed from
  in-memory provider values: account scope (`agentruntime/profile.go:218,231`),
  `launchRouteDigest` (`sessions/agent_launch.go:103`), and the writer path
  (`sessions/agent_writer.go:72`).
- if those hashes keep today's input bytes through one tag function, no id
  changes. no cross-host account maps are needed, and lowercasing stored fields
  becomes idempotent, so hosts can cut over in any order. the cost is that three
  capitalized constants live forever.
- a full rehash leaves old account scopes inside transcripts (worker
  `conversation-*.sqlite3` command output) and `lifecycle-before-*`. it loses
  scopes that no profile produces (`ObservedAccountScope`, `profile.go:188`) and
  needs every host's map, including offline ones.
- host-to-host calls carry no protocol header (`fleet/peer.go:60-90`). a
  cutover needs one, or a migrated host hands new-form data to an unmigrated one.
- native agy hooks write the state directory directly, outside the gateway
  (`cmd/skidbladnir/main.go:48-52`), and survive a service stop.
- the installer refuses any managed worker generation it doesn't name
  (`install/predecessor.go:78-104`), so bumping `managed-orchestration` needs a
  new case. the release manifest fence (`release-v4.json`) is real.
- sqlite checks (`CHECK(format=4)`, `lower(provider)` in `recovery_session`)
  need table rebuilds with foreign keys off. `predecessor_family_unresolved`
  cascades on delete.
- any version of this stops managed work fleet-wide until each host installs.
  cross-host workflows and notifications stay down until the last host cuts
  over.

known blockers: `scripts/rehearse-worktree`, which the owner's rules name for
rehearsals, is not in the dev-server checkout. huawei was offline at v0.32.1
(observed 2026-12-02, not rechecked).

resolved when: the provider is one closed type in go, kotlin and python; an
unknown spelling fails decoding; no case-folding repair remains; and persisted
state was migrated or discarded by an owner decision, with evidence.
