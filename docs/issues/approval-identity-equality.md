# approval identity by equality

clients decide that a request is still "the same one" by comparing whole structs: `reflect.DeepEqual` over `api.ReviewInteraction` in the tui (`internal/sessionui/passages_controls.go:88,393`, `passages_activity.go:188`, `passages_view.go:1317`), and data-class `==` on android. that struct carries presentation that the worker recomputes on every projection, namely `answerUnavailableReason` and `allowsNote`, which follow `permits()` at `managed/src/skid_managed/worker.py:637`.

impact: if model, effort, permission mode or mcp sign-in changes while a card is open, the card says "reconnect to the live conversation to answer". enter then fails with "request changed · review it again", although the native request did not change. the tui and android also map receipts and key their journals differently: the tui keys by action id, android by interaction id.

resolved when clients compare a request by its worker-minted handle alone, and no presentation field can refuse an answer. a handle's content never changes: a changed native request gets a new handle. a test changes model, effort and mode under an open card, and the answer still lands on the original request.

plan: [approvals and reader focus](../approvals-and-reader-focus.md).
