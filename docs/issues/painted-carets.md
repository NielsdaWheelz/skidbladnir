# text fields outside the composer paint their own caret

the [composer design](../managed-composer.md) gives the chat draft the terminal's real cursor. the action forms, find, thread and workspace pickers and the new-session form still paint an inverse cell.

impact: two caret styles in one interface, though never on screen together. dictation and input methods anchor to the terminal cursor, so they land correctly only in the composer.

evidence: `caret` fields in `internal/sessionui/passages_action_form.go`, `passage_region.go`, `passages_thread_references.go` and `passages_native_commands.go`; the single cursor conduit at `view.go:419` is fed by the chat stage alone.

resolved when every editable field reports its caret cell through that conduit, no field paints an inverse caret, and a dictated sentence lands in a form field in ghostty.
