# qualify lifecycle performance and confirm implementation invariants

the 400 ms prototype release gate covers meaningful feedback on supported paths and actual completion under the predeclared warm local fixture.

| checked path | observation |
|---|---|
| macbook native host journey | thirty samples across zero, seven and 1,000 retired native writer records at `7886aed6`. maxima 91.9 ms to an openable receipt, 55.5 ms to terminal bytes, and 69.6 ms to exact close plus indexed row read. the host fixture excludes client paint. |
| macbook cli | ten ordinary shell starts and exact closes through the command dispatcher. maxima 166.0 ms for start and 50.1 ms for close at `7886aed6`. the named branch refused a different root, resumed the original confirmed attempt and observed parent cleanup. |
| macbook desktop compositor | ten consecutive key-to-first-draw samples, median 69.1 ms and maximum 87.4 ms. exact input reached the selected pane. each run used one terminal websocket and zero predecessor inventory calls. |
| macbook native close | ten authenticated samples through row removal, median 45.5 ms and maximum 54.9 ms. used live owned panes, raw processes and a seeded exact store binding. |
| macbook real managed codex | two authenticated, zero-turn launches reached openable receipts in 2,971–3,539 ms. first host replies at 653–689 ms. the later run returned `dispatching` after the wrapper started and opened on the same key. exact review pages took 5.5–7.4 ms. close refused before effect with `native_drain_unverified`; this installed image lacks a qualified retirement contract. |
| macbook real managed agy | ten paired HTTP launches reached first replies in 579–817 ms and openable receipts in 2,865–3,545 ms at `5d6e15b0`. exact review pages took 22–51 ms. idle close and row removal took 290–327 ms. cold resume used the same stock thread at a fresh epoch and left the replacement live after replaying the old close. the fixture isolates app data and uses the login home for stock keychain lookup. it measures host replies and row reads. evidence `skid-agy-parity-retirement/final-gateway-fixture`. |
| android over usb | `9154812a` on the samsung sm-s906w. from touch release, eleven starts drew terminal output in 257–355 ms (median 278), ten warm attaches in 248–330 ms (median 287), and eleven exact leaf closes drew the dashboard in 200–303 ms (median 240). maximum feedback was 199 ms on warm attach, 154 ms on start and 220 ms on close. cold attach drew native feedback in 240 ms and terminal output in 760 ms. both client and gateway ran the candidate in an isolated transport. see `device-overlap-final/summary.json`. |
| formal models | sixteen strong configurations exhausted their state bounds. all 24 negative controls failed on their expected invariant or action property. `models-release-checkpoint` contains the pinned inputs and reopened log hashes. |

### implementation and model boundaries

- reserve, arm and finish in the launch service persist immutable operations, one dispatch and the resulting receipt. an identical armed or settled request observes its receipt. an unarmed delegated request revalidates current admission. after restart a missing witness records unresolved with custody held. isolated tmux distinguished a consumed permit from a revoked one. the launch model's weakened recovery released the claim and violated the custody invariant.
- close decisions read every exact prepare receipt. the participant and terminal owners apply the root decision and runtime guard. sqlite and tmux journeys covered precommit and postcommit partitions and stale generation. a permanent partition can hold a prepared fence shut.
- the current snapshot, native admission and managed socket peer check bind publication and input to the selected route and epoch. the desktop fixture poisoned unrelated writer history. the managed socket fixture refused stale process and writer epochs.
- predecessor publication, installer locks and restore rotation are the authority transitions. the private authority fixture reopens and checks that the restore gate holds. it exercises the store and fleet file boundary.

the owner deferred abrupt darwin power-loss tests, the remaining public journeys and safe codex shutdown qualification beyond the prototype release. follow-up verification covers slow history, sleeping peers, managed first input, managed attach and close, notification-to-attach and two-host handset families. skid continues to refuse operations that require unverified codex shutdown. existing cutover and restore evidence is recorded separately. [codex shutdown issue](managed-codex-session-close.md) · [cutover evidence](session-lifecycle-authority.md)

the release build recipe produced darwin arm64 and linux amd64 binaries on macbook. the isolated signed fixture uses its own signing key. artifacts and notices were reopened and hashed separately from cleanup.

the 80% removal target was missed. the whole-changed-go-file census is reported separately from the required replaced-symbol census. the latter was not pinned before implementation, so its ratio cannot be certified. the measured 174 changed production go files went from 39,603 to 50,922 nonblank lines and 12,891 to 16,164 decision nodes. this scope includes new storage and reconciliation code and the removed predecessor paths.
