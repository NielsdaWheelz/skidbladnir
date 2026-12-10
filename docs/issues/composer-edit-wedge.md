# one failed composer edit wedges the browser's draft

when one editor PUT fails, the browser keeps the draft locally and never sends it again. it polls the edit's receipt instead. the worker answers `absent` at the same revision, so the row reads `error · no editor receipt yet · edit this draft in a second reader to settle it`. typing goes on locally, but nothing reaches the host until a second reader edits the draft. that edit then fences the first, and the row becomes `draft changed elsewhere · use /restore-edit`.

impact: a gateway stall, a transport error or an inventory blip during one keystroke strands the draft. the owner sees text in the composer that the session does not have. the only remedy is a second client.

mechanism (`11c80b13`):
- `flushEditor` (`internal/sessionui/passages_editor.go:604-647`) sets `edit.unsent = false` before the PUT goes out. `unsent` is unexported, so the journal never stores it, and a reader rebuilt from the journal treats any pending edit as possibly sent.
- `settleEdit` (`:735-739`) answers any failure of a plain edit with `draft saved here · waiting for the session`. it does not look at `failure.Dispatch`, so an edit that provably never left (`not_sent`, e.g. `SessionObservationRequired` from `fleetclient/review.go` when the visit is not current) is treated like one that may have.
- the next flush observes instead of sending (`:604-605`): POST `.../receipt`. the worker's receipt is a pure read (`managed/src/skid_managed/worker.py:3786-3789`). it returns `absent` and fences nothing.
- `absent` at the expected revision ends in the wedge row (`:741-748`). its comment gives the reason: "the original request can still arrive while its compare-and-swap precondition holds. another writer's edit will fence it."

evidence:
- reviewer run, on the mac: `~/work/polish/evidence/review-fidelity-20261210/` (`gateway-run1-lost-edit.log`). `latency text:x -n 6` made 5 PUTs. no 6th PUT reached the gateway. the review-page polling slowed from 100 ms to about 2 s at 03:04:07.5. fast polling and receipt POSTs resumed at about 03:04:15.8. no browser log was kept, so the trigger is unknown. a non-current visit making the 6th edit fail `not_sent` fits the log, but is unproven.
- deterministic repro, in the rig, at 03:35 pst on december 10, 2026 (run `dev`, logs in `~/work/polish/rr/dev`, since overwritten by later runs). type `hello world` and let it settle. `kill -STOP` the run's `skid serve`, type `x`, wait 20 s, then `kill -CONT`. the PUT timed out client-side after 15 s (`unknown`), and the row read `draft saved here · waiting for the session`. on `CONT`, the kernel-queued PUT reached the gateway and was refused: `409 ReviewStale` in 11 ms. the edit never applied: the host stayed at revision 5, `hello world`. 126 receipt POSTs followed, all `absent`, and the wedge row stayed.

open question for the owner: should the browser resend? for a `not_sent` failure the answer is yes: no original is in flight, so the browser can mark the edit unsent again. for `unknown`, the original may still be in flight, which is why the product waits. a fencing receipt would settle both cases without a second reader. the receipt query would atomically tombstone the edit id at the worker, so a late original is refused. the browser could then resend the same change under a fresh id.

reproduce: as in the rig repro above, with any build of `11c80b13`.

resolved when that repro ends with the host draft equal to the browser's (`hello worldx`) and no `error ·` row, with no second reader involved.
