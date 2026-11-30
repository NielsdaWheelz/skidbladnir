# passage reader pointer selection

the desktop passage reader records the block number and text offsets painted in
its last frame. it later interprets them against the currently open reading. a
page change between those two events can select unrelated text or close the
reader unexpectedly.

the page hit in `internal/sessionui/review_screen.go` carries a `blockSpan`.
the pointer handler in `review_keys.go` passes that span to the current book.
the span identifies a position only within the reading that produced it.

resolve when a click or drag can change the selection only in the reading whose
words the user saw. verify ordinary selection, switching between a retained
passage and a live capture, and resizing the same reading.
