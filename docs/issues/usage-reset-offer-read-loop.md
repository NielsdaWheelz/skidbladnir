# a host that disagrees with itself makes the usage page read in a loop

problem: on the usage page's quota view the cursor's codex account is read two
ways: the profile read and the reset prepare. when the host's two answers
disagree about that account, the page keeps reading. it predates the page:
the screen it replaced re-read after every prepare and dropped the offer the
same way.

- state or count differs: each prepare is followed by one extra profile read,
  about once a minute. the offer stays shown and nothing blinks.
- account labels differ, or the profile's count is newer and different: the
  profile read withdraws the offer and clears the wait, so the page prepares
  again at once. prepare and profile read then alternate back to back, and
  the reset lines cycle through `› reading reset details…`, nothing and
  `reset details unavailable`.

impact: extra reads against the local gateway, and in the second case a
flickering reset list that cannot be spent. no wrong spend: a reset is
selectable only while both answers agree, and `y` checks again.

evidence: source reading only, not reproduced against a host.
`prepareQuotaDetails` and `acceptQuotaPreparation` in
`internal/sessionui/usage_quota.go` (the trailing read on a difference);
`acceptUsage` in `internal/sessionui/usage.go` (the withdrawal). a lasting
disagreement needs one host's two projections to differ repeatedly, which has
not been observed.

resolved when the host's two answers are shown to agree by construction, or
the page stops preparing again after a repeated disagreement and says so once.
