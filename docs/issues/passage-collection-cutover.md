# passage collection wire cutover

collection pages now return each mark and its delivery state together. a reader
can reuse the exact mark revisions it offered with that page request.
v0.34.0 readers expect separate summaries and individual reads. mixing a reader
and home gateway across these versions can lose the collection display.

private draft reservations now carry the rendered text and draft revision.
older homes expect the editor segments and caret. stored marks, receipts and
editable drafts survive the cut. a pending action keeps its original id.

close passage readers and update the home gateways, desktop readers and phone
together. reopen a retained collection on both clients and check its words,
note, order and delivery state. send a private quote from each client and check
the exact text at its destination. if an earlier action is pending, reopen it
by its original id and verify its receipt before resuming it. close this record
when the installed clients and home gateways pass these checks. [lockstep cutovers](../architecture.md#lockstep-cutovers)
