# a held terminal fit can outlive a too-small viewport

while review is open, a fitted grid is held. a later too-small measurement
updates the viewport but leaves that held grid intact. closing review restores
the superseded grid, resizes the shared tmux window and can re-enable input
before the page fits again.

reproduced in `completion-v1-before-device/gaps.json` and
`completion-v1-after-device/gaps.json` on api 36. start connected at 76 × 22,
open review, publish an 82 × 27 fit, publish too-small, then close review.
the viewport becomes fitted and the socket sends 82 × 27.

resolved when closing review after this sequence leaves input disabled and
sends no resize until the page reports a subsequent valid fit.
