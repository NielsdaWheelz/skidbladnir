# automatic session names repeat the bare account label

problem: an unnamed managed session takes the profile label as its automatic
name until a title arrives (`internal/sessions/managed_process.go:214`,
`internal/sessions/lifecycle_visit.go:86`; [architecture](../architecture.md#naming)
item 5). provider identity makes labels bare account names (`work`, `work 2`),
so an untitled codex `work` and an untitled claude `work` are both named `work`,
and the row reads `work   ✻ work`. the plan's non-goal covers only names derived
from profile keys (`LifecycleActions.kt:367`), not these.

impact: until the first title, two untitled sessions on different providers
share a name, and the name lane repeats the profile lane without the provider.
codex titles arrive after the first admitted input; claude writes its own.

evidence: 2026-12-10, review of provider identity pr 1 (`marks/1-contract`).
`docs/settled-shelf.md:25` shows today's form, a row named `Codex · Personal`,
from the label `Codex · Personal`.

resolved when: the owner chooses the fallback (the key, the identity owner's
words form, or no name until a title), the two sites follow it, and
architecture's naming item says so.
