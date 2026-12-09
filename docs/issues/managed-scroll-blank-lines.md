# blank lines can trap the transcript wheel

reproduced on `v0.40.2` and `d32dd685` using a reply containing `before`, eight newline characters and `after`, with 100 numbered lines on either side. wheel up from the live bottom in a 20-row viewport. on both revisions every tick from 39 through 50 left row 108 at the top, with the entire first hundred lines still above it. the layout uses the preceding source offset for several rendered rows, and the reverse lookup always picks the last row at that address. [row construction and lookup](../../internal/sessionui/passage_region.go)

close when a wheel can traverse these blank rows in both directions, including in the middle of a transcript longer than the viewport. a visual row must be distinguishable while the layout is stable. selections and citations must retain their original source byte ranges.
