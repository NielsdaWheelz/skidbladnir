# one segmented codex thread hides the saved list

[implementation spec and release checks](../saved-chat-catalog.md)

on desktop on 2026-12-07, skid v0.38.0 returned http 503 for the active work2 picker, which skips the closed-chat foreground check. reproduce with `skid saved-conversations --machine-id mh-0db0e55e598bd04af6ec28231b854bf9 --profile work2 --json`.

codex 0.174.0 returned 14 rows for 13 distinct thread ids on one active list request. two rollout files for `01a2247e-9c71-77d1-92c0-8aae06f1bcf6` have different contents. the newer file declares a history base ending at ordinal 103 in that same thread. the native metadata-only `thread/read` and its sqlite index agree on the newer file. the installed worker's `codex_rows` treats the repeated id as `source_conflict` and abandons the page.

in a diagnostic run, selecting the segment identified by `thread/read` in memory let the installed worker return all 14 distinct active chats across source types in 0.65 seconds. the two rollout files stayed in place. this verifies the cause on this profile.

on dec 7, the v0.38.0 reader raised the same `source_conflict` in the active and recent paths for dev-server's `work` and `work2` and all three macbook codex profiles. dev-server's `personal` returned a page in both modes. the diagnostic recent reads exercised the metadata worker directly, omitting foreground exclusions. their rows establish readability only.

on dev-server, the first duplicate in `work` had three paths. on `work2` a native page contained five files for one id and the path selected by `thread/read` was on another page. matching across pages in memory recovered 60 recent rows in 4.12 seconds. of 223 ids checked, 24 had additional paths. on macbook both files for the first `work2` duplicate lacked a `history_base` header. a repeated id alone cannot establish lineage. preserve all history files.

on macbook, choosing the native current path within a page recovered 60 active rows each for `work` and `work2`. one `personal` page had nine paths for one id and the current path was absent. all three recent reads still failed with page-local selection. full recovery of the macbook recent picker remains unverified.

resolve when both segments are preserved, the logical thread appears once with verified current metadata, and the other threads remain available. distinguish a verified continuation from a genuine conflict before offering any action on that thread. also check the normal recent picker with the [independent live-pane defect](native-codex-closed-catalog.md) addressed.

the candidate passed the ordinary picker, chronological history, closed-only continuation, search and exact selection on a disposable copy of macbook work2. it contained 2,017 rollout files for 1,989 logical ids, including 25 segmented threads. the cold active picker returned 60 verified rows with `catalog_read_incomplete` after 5.31 s. refresh returned 60 with proven lookahead in 4.23 s. both ordinary and closed-only history returned two distinct pages. the selected segmented chat's original and copied files retained the same hashes.

the incident stays open for installed verification. after rollout, use the desktop browser on each affected host and profile. confirm a known segmented chat appears once, has its current preview, and leaves a healthy sibling visible.
