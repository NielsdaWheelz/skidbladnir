# profile labels can read as another identity

problem: the hub keys a profile on its provider and `cases.Fold(label)`, and
reserves only `terminal` for a provider-less label and `unknown` and
`unverified` for any (`internal/hostconfig/config.go` `validateProfiles`). labels
that read alike still pass:

- labels that print alike: `work` beside `work ` (quoted), `work` with u+00a0,
  fullwidth `ｗｏｒｋ`, or `work` followed by u+2060, u+fe0e or u+034f.
- a label that spells an account state's words form: a codex label
  `account unknown` prints `codex · account unknown`, the unknown state's words.
- a provider-less label that spells another identity: `claude · work` prints
  the words form of a claude `work`, and `✻ work` its mark form.
- a label equal to its own provider's word: a codex key `codex` with no label
  prints `⬡ codex` and `codex · codex`, which names the provider twice.
- a reserved word with padding: a codex label `unknown ` prints `⬡ unknown`,
  the unknown state's mark form, and a provider-less `terminal ` prints as the
  create strip's plain `terminal`. the reserved comparisons fold case only.
- a label with no visible glyph: the blank check refuses only whitespace and
  format characters, so a label of only u+034f, u+fe0f, u+3164 or u+2800
  passes and prints an empty account slot (`⬡ `).

the same family exists for group labels
([group labels admit invisible characters](group-label-invisible-characters.md)).

impact: two profiles, or a profile and an account state, can print alike in
the browser, `skid list` and the phone. only the owner's yaml can cause it, and
the label guide (name the account, never the provider) already forbids most
of these. today's fleet keys (`personal`, `work`, `work2`, `claude-work`,
`claude-work2`) and the planned labels hit none of them.

evidence: 2026-12-10, review rounds 2 and 3 of provider identity pr 1
(`marks/1-contract`): `Parse` accepted each case above on the mac. d5 in
`docs/provider-identity.md` reserves only `terminal`, `unknown` and
`unverified`; a wider set was reverted because no owner decision covers it.

resolved when: the owner decides whether labels canonicalize before comparing
(nfkc and space collapse, say), for the reserved words as well as between
profiles, which further labels the hub refuses (its own provider's word, ` · `
in a provider-less label, the account state words forms, labels with no
visible glyph), and the hub refuses exactly those with a path-named error; or
the owner accepts the risk and this record is deleted.
