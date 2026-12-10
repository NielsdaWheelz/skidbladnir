# closers drop text

esc closes a surface and discards whatever was typed into it.
- **answer.** esc runs `answerKey(alt+i)` (`passages_view.go:1134-1136`), which empties `answerText` (`passages_controls.go:300`). the text survives only when the question accepts attachments: `saveQuestion` runs only then (`passages_controls.go:242`).
- **work confirm.** esc drops `panel.confirm` along with its form values (`passages_work.go:192-195`).
- **new-session form.** esc resets to `createDraft{}` and releases staged files (`create.go:536-542`).

impact: one esc loses typed text and, in the new-session form, staged files. undo cannot help, because each field's undo memory dies with its surface.

the [desktop polish](../desktop-polish.md) plan keeps ctrl+c away from these closers: ctrl+c never closes a surface that still holds text. that plan leaves esc unchanged.

evidence: code read at `2a3f1370` during the plan's adversarial review (2026-12-09).

resolved when esc on an answer, a work confirm or the new-session form either keeps the typed text for the next open, as the lost-draft park does for rename (`action_details.go:106-114`), or asks before discarding it.
