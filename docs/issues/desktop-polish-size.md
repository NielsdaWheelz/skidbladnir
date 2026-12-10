# desktop polish grew the shared ui package

the implementation consolidates private key handling. the shared geometry, selection, undo, and owner adapters increase the source size. at `81c4311e` against integration base `e4a7ced4`, product go files add 1,724 net lines in `internal/sessionui` and 875 in `internal/textedit`. changed product files in both packages have 404 more branch sites by the same go ast count. tests are excluded.

the older spec baseline `2b141af9` includes unrelated later desktop changes. against it, `internal/sessionui` grew by 1,197 lines.

resolved when a smaller implementation meets the same field, routing, custody, and paint journeys and the ui is smaller than the integration base without moving its responsibilities to another package.
