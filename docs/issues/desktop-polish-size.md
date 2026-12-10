# desktop polish grew the shared ui package

the implementation consolidates private key handling. the shared geometry, selection, undo, and owner adapters increase the source size. at `81c4311e` against integration base `e4a7ced4`, product go files add 1,724 net lines in `internal/sessionui` and 875 in `internal/textedit`. changed product files in both packages have 404 more branch sites by the same go ast count. tests are excluded.

the older spec baseline `2b141af9` includes unrelated later desktop changes. against it, `internal/sessionui` grew by 1,197 lines. the matched measurements, ownership groups, and function diff names are in `~/.local/state/dev-server/evidence/desktop-polish-size-20261210/` on the desktop.

the o18 integration adds 1,713 product lines to `internal/sessionui` over cut 10, plus the same 875-line shared core. it keeps the deleted browser folds deleted. the browser deltas are retained editor ownership, one real caret, and exact pointer hit routing. it still misses g5.

resolved when a smaller implementation meets the same field, routing, custody, and paint journeys and the ui is smaller than the integration base without moving its responsibilities to another package.
