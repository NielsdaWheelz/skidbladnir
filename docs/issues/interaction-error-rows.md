# interaction surfaces show error rows when nothing failed

the desktop-polish rig fails a step on any `error ·` row. three rows show on the interaction surfaces at `11c80b13`:

- option+i on a pending approval (`rig:approve`) or question (`rig:ask` in plan mode) opens the inspect view, and the status row reads `error · conversation changed` at once. it stays there until the answer form opens. nothing changed: the conversation and epoch are the same, and the answer then succeeds. the text comes from `passageView.detailProblem` (`internal/sessionui/passages_detail.go:91-103`). one of its terms differs on open, and which one is unknown.
- after an answer goes through, the row reads `error · answer recorded · full response unconfirmed` until esc. the provider got the answer: the model's next request quotes it. it may be an artifact of the rig's fake model. that is untested.
- a png with one stray byte after its pixel data (`~/work/polish/evidence/rig-image.png`, 15 raw bytes where a 2x2 rgb image needs 14) comes off the clipboard as `pasted-image.png · file only`. the question picker accepts it. sending the answer then fails with `error · could not attach pasted-image.png · The request is not valid.`: `PUT /v1/review-input/{a}/attachments/{index}` returns 400 `InvalidRequest`. the picker offers what the upload refuses. a well-formed png attaches, and its bytes arrive intact.

impact: the first two make every journey step on these surfaces allow named error rows, which weakens the rig's guard there. an owner looking at the browser sees a failure that did not happen. the third strands an answer that the picker said it would send.

reproduce in the rig (see its `USAGE.md`): `up`, then `edit 0 end rig:approve`, enter, option+i (`keys hex:1b69`), and read `grid`. for the question, run `mode plan` first and send `rig:ask` instead. for the png, run `image evidence/rig-image.png` and attach it with option+f, `paste clipboard image`.

resolved when those steps show no `error ·` row, and the picker either sends or refuses the file-only png up front.

the candidate pins ledger inspection to the exact conversation, epoch, and writer. decoded-reader checks passed for a current request, a replaced pane, and a stale answer. an acknowledged answer now reports its receipt as information. the mac callback test passed for a real png prepared as file-only, including snapshot cleanup and an unchanged answer. the real pasteboard and provider round trip still need verification.
