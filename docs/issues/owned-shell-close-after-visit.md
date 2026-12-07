# closing a visited child shell can report an identity mismatch

on 2026-12-07, v0.38.0 created a child using `skid start NAME --machine macbook --terminal --parent HANDLE`. a foreground process was running when the viewer detached. inventory still showed the same pane and generation. `skid close HANDLE --machine macbook --json` returned `SessionIdentityMismatch` with `not_sent`. the fixture needed native tmux cleanup. the cause is open.

recheck with a disposable child, a foreground process, and a detached viewer. closure should retire the confirmed child while its parent survives. replacing the child between confirmation and close must still refuse.
