# the managed reader scrolls past the bottom

the desktop reader paints the live tail with its last row at the bottom of the viewport. scrolling allows that same row to move all the way to the top. reaching the last full screen by scrolling down also leaves live follow off. [scroll calculation](../../internal/sessionui/passage_region.go) · [reader contract](../managed-terminal-controls.md)

reproduced against release `v0.40.2` (`75380f80`) and main `d32dd685` with the production reader, synthetic numbered lines and a 20-row viewport. at the bottom, lines 80 through 99 were visible. six wheel-downs moved the first visible line through 83, 86, 89, 92, 95 and 98. the seventh put line 80 back at the top. from there, one wheel-up and one wheel-down restored the same screen with follow off.

on both revisions, accepting an older page placed its last line at the top. page-up then moved just one line because its step comes from the number of rows actually painted. [page keys](../../internal/sessionui/passages_view.go)

close when scrolling and painting agree on the last full screen at each viewport height. downward input at the live bottom should leave the display and follow intact. one notch up and back should restore follow. crossing a page seam should fill the screen and spend only the requested movement across it. page-up should move by the viewport height less the overlap. [accepted seam behavior](../managed-reader-scrolling.md)
