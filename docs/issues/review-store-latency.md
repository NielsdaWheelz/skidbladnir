# unrelated retained passages slow one-result reads

an immediate result read loads the whole private `reviews.json` to admit one
execution claim. a one-mark edit loads and replaces the same document.
the review store holds its writer lock during document decoding and replacement.

on macbook, a loopback gateway served a sealed 16-byte answer in 6 ms with
256 retained 4 kib passages (1.17 mb), 80 ms with 4,096 (18.66 mb), and
401 ms with 16,384 (74.64 mb). at the largest size a collection list took
297–340 ms during a held result read. these synthetic sizes measure growth.
the installed collection size is unknown.

one action lookup needs its claim and acknowledgement. it has no dependency
on other collections' text. a mark edit needs its expected revision and the
affected collection and list revisions. reservation must atomically bind the
action id, exact passage revisions or private draft key, frozen input and
delivery state. deletion must preserve completed action and mark fences.
an execution acknowledgement must commit its exact fingerprint before unlink.

close when immediate reads, one-note edits and concurrent list reads on this
workload stay under 400 ms across repeated runs, and restarting between writes
preserves action uniqueness, stale-cursor rejection, sealed answers and the
contents of existing stores.
