# history totality

the managed history omits records the providers expose. the omission happens in the worker's projection, where no reader can undo it, instead of in the client's folds. on 2026-12-08 the owner asked that everything codex, claude and agy expose be shown, with each item's details collapsed.

impact: a closed fold may hide a record or may hide that the record was dropped, so the history cannot stand as the account of a turn. agy work is invisible. the `progress`, `commands-live`, `tools-live` and `errors-live` rows in [capabilities](../managed-session-capabilities.md) stay blocked.

evidence, read at `cf61d3a8` under `managed/src/skid_managed/`:

- agy. `on_notification` returns for every update except `agent_message_chunk` (`_worker_antigravity.py:451`). tool calls, thoughts, plans, usage and mode changes produce no row. `page()` returns no blocks (`:201`), so a reopened conversation has no native history.
- claude. `content_blocks` skips any block kind it does not name (`_claude_history.py:365`), which includes every server tool result. a structured tool result contributes only edits and images. a bash exit code is not recorded. only `text_delta` streams. system messages outside five subtypes are dropped (`_worker_claude.py:2534`). turn usage exists live and is absent from journal pages.
- codex. all 19 item kinds are named and an unknown kind is labelled (`_worker_codex.py:3244`). `hookPrompt` yields no row (`:3166`). plan, usage, diff, error, warning, hook and goal notifications become pane prints with no type (`:2104`). `model/rerouted` only sets state (`:864`). a command's directory and duration are dropped.
- all three. an answered approval leaves no row. clients read provider item names to present a row (`internal/api/review_source.go:275`, `internal/sessionui/passage_entries.go:36`).

codex 0.174.0 declares 19 item kinds, 87 server notifications and 10 server requests (`codex app-server generate-json-schema --experimental`). the agy and claude findings came from a read-only agent pass. the cited lines were reopened by hand. no live provider session was run.

resolved when a recorded stream per provider, holding every record kind its pinned version can emit, projects with no record absent. each record is a typed row, is coalesced into a named row, or appears on a written exclusion list with its reason. an unknown kind renders as a labelled row that carries its raw record. each client presents every row kind without reading the provider's item name. child transfer and export each state which row kinds travel.

the [managed history design](../managed-history.md) is the remedy and records the owner's rulings of 2026-12-08: display becomes total, transfer and export keep today's exclusions, the agy worker records its rows in skid's app history, and worker-observed times are allowed.
