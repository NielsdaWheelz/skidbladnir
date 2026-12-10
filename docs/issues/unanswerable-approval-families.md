# unanswerable approval families

skid must be able to answer every approval a provider raises, with the choices the provider offers. some families reach the reader as cards that cannot be answered. others are refused, cancelled or narrowed in the worker before anyone sees them. on a dead card, enter does nothing (`internal/sessionui/passages_controls.go:401`).

cause: answerability comes from operation names in `managed/src/skid_managed/_worker_qualification.py` (`check`, L363 onward), with `permits()` at `worker.py:637`. that is a list of names someone remembered to add, not what the request offers. a family missing from it stays dead with no error.

the gaps, read from code at `2b141af9`:

| provider | family or choice | today | where |
| --- | --- | --- | --- |
| codex | `stdin`, `network`, `command-permissions`, `permissions` | card, never answerable | `_worker_codex.py:3199` `_answer_family`; no grant in `check` |
| codex | `humanCommand` command approval | shown with no answer (empty family, empty operation); codex sends it only when skid declares `requiredHumanApproval`, which skid doesn't | `_worker_codex.py:3209`, `:2945` |
| codex | url-mode mcp elicitation, or a form with a field skid cannot enter | auto-cancelled with a note in the transcript | `_worker_codex.py:3027-3038` |
| codex | any request with no recognised family | shown as "needs its provider verification flow" | `_worker_codex.py:3039` |
| codex | `acceptForSession` on commands | stripped | `_worker_codex.py:3138` |
| codex | network `applyNetworkPolicyAmendment` deny, `decline` | not offered | `_codex_decisions.py:250` |
| codex | a decision shape skid doesn't recognise | skipped with no error | `_codex_decisions.py:255` |
| claude | note on any tool except bash | not offered unless the registry pins `bash.*.note` | `_worker_claude.py:466`; registry |
| claude | persistent rule suggestions (`localSettings`, `projectSettings`, `userSettings`) | rewritten to session | `_claude_permissions.py:31-38` |
| claude | `setMode` and `addDirectories` suggestions | dropped | `_claude_permissions.py:31-38` |
| claude | skid's app-iframe `mcp_call` (reserved id `toolu_mcp_call_…`) | denied | `_worker_claude.py:349-352` |
| claude | `ExitPlanMode` | always denied, plan captured | `_worker_claude.py:369-381` |
| claude | a whole-tool rule claude never offered | offered (synthesized by skid) | `_claude_permissions.py:39-47` |
| antigravity | `allow_always`; `interaction_` questions; forms | dropped; questions auto-cancelled; forms refused | `_worker_antigravity.py:660,677-683` |

the table comes from a read-only code map and an adversarial review, spot-checked at the cited lines. codex approvals have no native note, so the missing codex note is not a gap. antigravity 1.5.26 never sends `reject_always`.

resolved when each family above can be answered from the tui, the phone and `skid answer` with every choice the native request offers, labelled with its real scope. a real or fixture-provider request of each family is answered once, and its native effect is observed. a request whose family skid does not recognise is shown with the provider's own offered choices, never dropped.

plan: [approvals and reader focus](../approvals-and-reader-focus.md).
