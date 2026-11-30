# Every release asks the phone to update

Problem: computers and the phone ship from one release, and the user docs keep
them on the same one: install updates each computer,
then the phone; phone installs the APK of the release the
computers run; contributing says they should match; the
security policy supports only the latest release. Releases
come often: nine from v0.23.0 (2026-10-26) to v0.27.0 (2026-11-19). Under the
architecture's lockstep rule, consumers
decode tolerantly, so only a lockstep cutover forces the phone to update with the
computers, but nothing tells a reader which releases those are.

Impact: a stranger sideloads a new APK every few days, by hand or through
Obtainium, or lets the phone drift without knowing whether the drift matters.

Evidence: the release tags and their dates (`git tag --sort=creatordate`); the
release notes `scripts/release` writes list merged pull requests and signers,
and say nothing about the phone. The publication campaign left this open before
its close (`git show b0dd12a:docs/publication.md`).

Deferred decision: the owner chooses a policy, for example release notes that
say whether the phone must update, a stated compatibility range, fewer releases
that touch the phone, or accepting the cost.
