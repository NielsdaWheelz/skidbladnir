# typed commands read as ordinary sends

a draft holding `/side`, `/btw`, `/clear`, `/usage-limits`, `/goal …`, `/compact` or a codex feedback phrase does something other than send. the composer's hint still says `enter send`.

evidence: `internal/sessionui/passages_editor.go` `submit` intercepts each command separately, before the mode gates. `/goal` and `/compact` are classified again in `supportsDelivery` (`fresh_context.go`) and `returnCompaction` (`return_compaction.go`). `deliveryHints` consults none of the interceptions.

planned fix: lane 1 of the [composer design](../managed-composer.md). one draft command feeds the send contract, which gives each command its own effect and words.

resolved when that lane lands and journey J1 shows verb and outcome agree for every command on each provider that has it, including `/btw` during a pending approval.
