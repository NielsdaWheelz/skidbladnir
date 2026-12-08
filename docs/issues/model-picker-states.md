# the model picker's state is six fields

`passageModelPicker` in `internal/sessionui/passages_model.go` encodes its state in `waiting`, `priorRead`, `stale`, `dismissed`, `receipt` and `applied`. most combinations are unreachable. nothing states which are legal, so every handler re-derives it.

impact: none on behaviour today. changes to the picker are hard to review. a first attempt to name the states for the [composer design](../managed-composer.md) lost two reachable ones, so that design leaves the encoding alone.

evidence, the reachable set as read from the code on `f72c422b`:

- choosing: no receipt, not waiting, not stale. `applied` is set after claude's model step and locks left/right.
- awaiting: a receipt is outstanding. `dismissed` may be set. `stale` may also be set: `refreshModel` marks a changed writer before it checks the receipt, `r` still checks the action, and the outcome is reported as the original writer's.
- reading efforts: `waiting`, no receipt, `applied` set, `priorRead` once.
- stale with no receipt: only esc and reopening act.

a faithful shape: `choosing{model, effort}`, `awaiting{receipt, dismissed, orphaned}`, `readingEfforts{priorRead}`, `stale{reason}`, with `applied` kept as data beside them.

resolved when the picker holds one such value, a tla+ model of its transitions passes with the claude two-step, a lost receipt and a writer change under an outstanding action, and a live journey shows each of those unchanged.
