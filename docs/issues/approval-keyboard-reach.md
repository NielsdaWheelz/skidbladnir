# approval keyboard reach

the owner, in ghostty, could not navigate or select a pending approval in the managed reader. nothing on screen showed how. the reader leaves focus in the draft when a request arrives, and `option+i` is the only key that leaves the draft for the request (`internal/sessionui/passages_shortcuts.go:341`). the focus rule in [managed terminal controls §3](../managed-terminal-controls.md) was an agent's choice, not the owner's.

impact: the agent stays blocked until the owner finds the mouse or the palette entry. keys meant for the card act on the draft instead. `1` is typed into the draft, and `tab` then queues it, so the agent receives a literal "1" (`passages_contract.go:368`).

evidence, read from code at `2b141af9`. go is absent on the linux host, so nothing ran through `passageView.Update`.

- with focus in the draft, ↑ moves the caret or cycles prompt history (`passages_editor.go:1209`). digits are typed. enter is refused with `dialog` because neither provider steers during an approval (`managed/src/skid_managed/worker.py:1668`). double escape is disabled while a request is pending (`passages_view.go:1195`).
- the row's only hint is `option+i review`. terminal.app with "use option as meta key" off and iterm2's "normal" option send it as the circumflex dead key. ghostty treats option as alt by default on us layouts.
- `option+i` opens the ledger inspector (`passages_ledger_detail.go:52`). there ↑↓ scroll. enter opens the card and a digit answers.
- the transcript route, `ctrl+↑`, is taken by mission control on default macos. the working palette path is `/` or `ctrl+g`, then `waiting`, enter, a digit. nothing names it.
- `internal/sessionui` has no test fixture with a pending approval.

resolved when, in ghostty and in terminal.app with default settings, a real claude approval and a real codex approval are each answered with keys the screen itself names (`shift+tab`, then a digit or enter):

- once from an empty draft, and once mid-draft with the draft byte-identical afterwards.
- no key acts on a card before that card was painted.
- a key-script test in `internal/sessionui` covering reach, typeahead and draft conservation ran green. the owner chose to delete it afterwards.

plan: [approvals and reader focus](../approvals-and-reader-focus.md).

related: [unanswerable approval families](unanswerable-approval-families.md), [approval identity by equality](approval-identity-equality.md).
