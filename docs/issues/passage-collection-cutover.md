# passage collection wire cutover

collection pages now return each mark and its delivery state together. a reader
can reuse the exact mark revisions it offered with that page request.
v0.34.0 readers expect separate summaries and individual reads. mixing a reader
and home gateway across these versions can lose the collection display.

for the release carrying this change, close passage readers and update all home
gateways, desktop readers and the phone together. the stored marks, receipts and
private drafts use their existing formats. reopen a retained collection on both
clients and verify its words, note, order and delivery state against the same
home. close this record when the installed clients and home gateways pass that
check. [lockstep cutovers](../architecture.md#lockstep-cutovers)
