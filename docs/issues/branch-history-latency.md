# long branch histories delay inventory and edits

every session inventory reads and validates all retained branch decisions under the host mutation gate. an offline member can still ask for any exact disposition. a repaired private document takes effect on the next read.

on a macbook with two private tmux sessions and 16,384 assigned-parent receipts, the 14.8 mb format-2 document took 579 ms for the first served inventory after recovery startup, 611 ms for a parent clear and 488 ms for the following inventory. a changed private document took 778 ms on its first read. these are synthetic history counts and single-run timings. at 32 receipts each of those operations took under 50 ms.

removing the duplicate edit from each grant-backed receipt would save 6.3 mb in that fixture. removing one copy makes the current reader report unresolved membership and an unresolved disposition. changing storage requires an explicit cutover and restore path for existing decisions.

with 32,768 assignments and the same number of completed reservations, the compiled human cli reported its wait at 87 ms and showed both sessions at 1.78 s. redirected json arrived at 1.76 s. a compact json trial still took 496–591 ms on a smaller assignment-only history. a transactional index returned both sessions in 31 ms, at a cost of 339 added implementation lines and 152.4 mb instead of 61.2 mb. it required stopping the gateway to export, edit and reimport json. an unread historical record could be damaged without withdrawing the active inventory. the current format retains live repair and whole-document validation.

reusing exact field declarations within one json read reduced allocation volume for a 15.4 mb, 16,384-receipt edit-status request from 368 mib to 201 mib. a two-session inventory and clear still exceeded 400 ms on a macbook under heavy load. an indented history also reached the gateway's five-second inventory deadline.

resolve by measuring the first inventory after startup, a real parent edit, its next inventory, an exact historical receipt and a valid external repair against that history. keep each served operation under 400 ms. verify that a corrupt unrelated receipt still holds membership, an uncertain write retains its durability fence and a member returning after restore can still retrieve its original disposition.
