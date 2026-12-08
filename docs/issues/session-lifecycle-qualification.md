# qualify lifecycle performance and confirm implementation invariants

the branch is an implementation checkpoint. the 400 ms release gate applies to meaningful feedback on all paths and to actual completion under the predeclared warm local fixture.

| checked path | observation |
|---|---|
| macbook native host journey | thirty samples across zero, seven and 1,000 retired native writer records at `16fbfaac`. maxima 95.8 ms to an openable receipt, 54.3 ms to terminal bytes, and 49.6 ms to exact close plus indexed row read. |
| macbook cli | ten ordinary shell starts and exact closes through the command dispatcher. maxima 86.9 ms for start and 42.9 ms for close. |
| macbook desktop compositor | ten consecutive key-to-first-draw samples, median 69.1 ms and maximum 87.4 ms. exact input reached the selected pane. each run used one terminal websocket and zero predecessor inventory calls. |
| macbook native close | ten authenticated samples through row removal, median 45.5 ms and maximum 54.9 ms. used live owned panes, raw processes and a seeded exact store binding. |
| macbook real managed codex | two authenticated, zero-turn launches reached openable receipts in 2,971–3,539 ms. first host replies at 653–689 ms. the later run returned `dispatching` after the wrapper started and opened on the same key. exact review pages took 5.5–7.4 ms. close refused before effect with `native_drain_unverified`; this installed image lacks a qualified retirement contract. |
| android | compiled kotlin transport passed seven loopback requests, including a lost close reply observed by the same key. physical rendering and touch-to-frame timing are pending. the handset was absent at the final device check. |
| formal models | ten guarded configurations passed in a detached rehearsal. sixteen checked-in weakened configurations produced counterexamples. the design evidence also covers four generated weakenings. |

### implementation and model boundaries

- reserve, arm and finish in the launch service persist immutable operations, one dispatch and the resulting receipt. an identical armed or settled request observes its receipt. an unarmed delegated request revalidates current admission. after restart a missing witness records unresolved with custody held. isolated tmux distinguished a consumed permit from a revoked one. the launch model's weakened recovery released the claim and violated the custody invariant.
- close decisions read every exact prepare receipt. the participant and terminal owners apply the root decision and runtime guard. sqlite and tmux journeys covered precommit and postcommit partitions and stale generation. a permanent partition can hold a prepared fence shut.
- the current snapshot, native admission and managed socket peer check bind publication and input to the selected route and epoch. the desktop fixture poisoned unrelated writer history. the managed socket fixture refused stale process and writer epochs.
- predecessor publication, installer locks and restore rotation are the authority transitions. the private authority fixture reopens and checks that the restore gate holds. it exercises the store and fleet file boundary.

finish the public CLI, desktop and physical android matrix for warm/cold, zero/seven/1,000 old writers, sleeping peers, blocked history, provider startup, loss and restart. collect monotonic gesture, feedback and presentation spans. run signed activation and restore qualification from the exact candidate. retain receipts and remove temporary journeys after their scoped evidence has been checked.

the release build recipe produced darwin arm64 and cgo-free linux amd64 binaries. the checkpoint binaries grew 18.2% and 18.0% relative to a586d754. linked dependency license files were reopened and hashed.

the 80% code reduction is a measurement target. the branch adds substantial handwritten state and adapter code and misses that target. final measurement needs the pinned replaced-function census, including moved and still-reachable predecessors.
