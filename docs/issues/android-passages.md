# android passages: open items

the android half of [terminal passages](../terminal-passages.md) is built and green on a temporary jvm journey (`android/app/src/test/.../PassageJourneyTest.kt`, fake gateway). nothing below has run on a phone.

| item | impact | proves it resolved |
| --- | --- | --- |
| touch save on release rides compose's toolbar request (`LocalTextContextMenuToolbarProvider`), which compose 1.11.3 issues after a long press lifts and after a handle drag ends. a parent pointer modifier sees the long-press lift but not handle drags, because handles live in popup windows. | if a device skips the request after a handle drag, the adjusted range is never saved | paired phone: long-press, drag both handles, release; one shelf row with the adjusted words, copy still in the menu. if it fails, the owner picks an explicit **save** item instead |
| a touch selection spans blocks only within one loaded window | cross-window passages need two saves | owner accepts, or a window merge lands |
| unsent child questions and the open form live in memory | process death loses the question; the private draft journal does not cover it | journal the question beside the note, then kill the app mid-question |
| each draft keystroke fsyncs the private journal on the main thread | possible typing jank on slow storage | gboard typing at speed on the paired phone shows no dropped frames |
| a freshly launched child is linked only once the inventory lists it | "child opened" can lack its link until the next inventory read | open a child; its terminal opens directly |
| native literal insert keeps no outbox | process death after reservation leaves the receipt readable only on the host | owner accepts, or the receipt is journaled |
| models are typed free-form | no model discovery on the phone | a discovery route lands and the form lists its models |
| bindings decode either a bare array or `{bindings: [...]}` from `POST /v1/review-bindings` | none once the gateway's shape is fixed | the gateway's response type is pinned and the lenient branch is deleted |

physical acceptance (gboard and a hardware keyboard, rotation with the keyboard up, child round trip, process death, worker restart) is the spec's journey table and still outstanding. delete the jvm journey after those pass on final code.
