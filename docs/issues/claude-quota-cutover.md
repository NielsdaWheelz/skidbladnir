# claude quota fleet cutover

the release changes the two [quota routes](../architecture.md#account-quota-and-usage)
and the private store to `state/quota/claude/`. the prior binaries cannot
represent a cleared deadline. a mixed fleet skips quota exchange between
releases. each release reads its own store. the old files stay available for
rollback, and skid-only history in them is absent from the new displays until
a provider or a current peer supplies a reading.

install the same release on the enrolled gateways and desktop clients when
the rollout is approved. the managed formatter uses the local
`skid claude-usage` helper. the phone reads profile usage. jarvis uses neither route.
