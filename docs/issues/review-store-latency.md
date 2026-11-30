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

a second macbook fixture included an accepted delivery, sealed result, source
attestation, launching aside and deleted-mark fence. at 16,384 marks (75.84 mb),
five cold store opens and result reads had a median of 670 ms. a note edit took
842 ms. keeping the decoded document in memory brought a warm edit to 118 ms,
but reopening it still took 822 ms. a transactional index prototype took
0.11 ms to reopen and read the result and 10.45 ms to edit a note. at 256
marks (1.19 mb) corresponding cold reads were 5.59 ms and 0.07 ms. these
store/process measurements used a warm filesystem cache.

the index occupied 155 mb and held that size through 128 further edits.
the prototype indexed individual marks and destination claims. before any
cutover, qualify ordered pages with deleted marks, mixed delivery and aside
histories, exact action retries, stopped-host upgrades and restoring answer
files with their matching claims. stage and validate the complete new store
before replacing the canonical private file. rollback must preserve actions
spent after conversion. an older reader treated the replaced file as invalid,
and a current-state export restored its post-cut note and sealed answer.

close when immediate reads, one-note edits and concurrent list reads on this
workload stay under 400 ms across repeated runs, and restarting between writes
preserves action uniqueness, stale-cursor rejection, sealed answers and the
contents of existing stores.
