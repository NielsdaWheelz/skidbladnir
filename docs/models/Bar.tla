--------------------------------- MODULE Bar ---------------------------------
\* The bar asks one question at a time in the three bottom rows the browser
\* pane owns. A question opens from the list or from a stage chord. An enter
\* performs only if the frame written whole when the input was read carries
\* the current version and no enter latch is armed; then the question retires at once and the
\* browser keeps the keys. The version is global and monotone, so equal
\* versions mean equal painted text. Every enter the browser reads arms
\* the latch; another key or a quiet interval disarms it. A held enter never
\* performs a question and never spills into the list or a guest. Bytes typed
\* after a chord suffix never reach the guest. Keys return only to a live owner.
\*
\* Environment assumption, weakened by BarSlowRepeatWeak: the keyboard's
\* delay before its first autorepeat is shorter than the quiet interval, so
\* the latch cannot disarm while enter is still held.
EXTENDS Integers
CONSTANTS Weak, MaxQ, MaxVer, MaxEdits

None == <<>>

VARIABLES
    phase,     \* "idle" | "chord" | "asking"
    origin,    \* "list" | "stage": where cancel returns the keys
    live,      \* a stage visit is live
    keys,      \* "list" | "stage" | "bar": where typed bytes go
    wire,      \* the stage reader: "work" | "held" (suffix sent, input paused)
    queued,    \* bytes typed after the suffix wait in the stage's input
    leaked,    \* a byte typed after a chord suffix reached the guest
    qid,       \* ghost: identity of the current question
    edits,     \* ghost: changes to the current question's text
    refused,   \* the current question refuses, including when its text is clipped
    ver,       \* code: the version compared at enter
    rendering, \* <<ver, qid, edits>> of the frame being written, or None
    written,   \* <<ver, qid, edits>> of the last frame written whole, or None
    ingress,   \* <<frame>> saved with an enter waiting for Update, or None
    holding,   \* ghost: enter is physically held down
    latch,     \* code: enters are ignored until another key or quiet
    effects,   \* performs of the current question
    seen,      \* at the last perform, the ingress frame showed the current text
    fresh,     \* at the last perform, the enter was a new press
    spilled    \* a held enter reached the list or a guest after a perform

vars == <<phase, origin, live, keys, wire, queued, leaked, qid, edits, refused, ver,
          rendering, written, ingress, holding, latch, effects, seen, fresh, spilled>>

Init ==
    /\ phase = "idle"
    /\ live \in BOOLEAN
    /\ keys \in IF live THEN {"list", "stage"} ELSE {"list"}
    /\ origin = keys
    /\ wire = "work" /\ queued = FALSE /\ leaked = FALSE
    /\ qid = 0 /\ edits = 0 /\ refused = FALSE /\ ver = 0
    /\ rendering = None /\ written = None /\ ingress = None
    /\ holding = FALSE /\ latch = FALSE
    /\ effects = 0 /\ seen = TRUE /\ fresh = TRUE /\ spilled = FALSE

\* A new question. The previous question's frames stay in flight.
Ask(byEnter) ==
    /\ qid < MaxQ /\ ver < MaxVer
    /\ phase' = "asking" /\ keys' = "bar"
    /\ qid' = qid + 1 /\ edits' = 0 /\ refused' \in BOOLEAN
    /\ ver' = IF Weak = "resetVersion" THEN 0 ELSE ver + 1
    /\ latch' = byEnter
    /\ holding' \in IF byEnter THEN BOOLEAN ELSE {FALSE}
    /\ effects' = 0 /\ seen' = TRUE /\ fresh' = TRUE

\* Cancel returns the keys to the origin, if it is still live.
CancelHome ==
    /\ phase' = "idle"
    /\ keys' = IF origin = "stage" /\ (live \/ Weak = "deadOrigin")
                 THEN "stage" ELSE "list"

\* A session is shown. Keys stay where they are.
Visit ==
    /\ phase = "idle" /\ ~live
    /\ live' = TRUE
    /\ UNCHANGED <<phase, origin, keys, wire, queued, leaked, qid, edits, refused, ver,
                   rendering, written, ingress, holding, latch, effects, seen, fresh,
                   spilled>>

\* The user hands the keys to the shown stage with a non-enter key.
EnterStage ==
    /\ phase = "idle" /\ live /\ keys = "list"
    /\ keys' = "stage" /\ holding' = FALSE /\ latch' = FALSE
    /\ UNCHANGED <<phase, origin, live, wire, queued, leaked, qid, edits, refused, ver,
                   rendering, written, ingress, effects, seen, fresh, spilled>>

OpenFromList ==
    /\ phase = "idle" /\ keys = "list"
    /\ \E byEnter \in BOOLEAN :
         /\ (byEnter => ~latch)
         /\ Ask(byEnter)
    /\ origin' = "list"
    /\ UNCHANGED <<live, wire, queued, leaked, rendering, written, ingress, spilled>>

\* The stage reads ctrl+] x, pauses its input and reports the suffix.
Chord ==
    /\ phase = "idle" /\ keys = "stage" /\ live /\ wire = "work"
    /\ phase' = "chord" /\ wire' = "held" /\ origin' = "stage"
    /\ holding' = FALSE
    /\ UNCHANGED <<live, keys, queued, leaked, qid, edits, refused, ver, rendering,
                   written, ingress, latch, effects, seen, fresh, spilled>>

\* The browser moves the keys without zooming, then replies.
TakeKeys ==
    /\ phase = "chord" /\ keys = "stage"
    /\ IF Weak = "replyFirst" THEN wire = "work" ELSE wire = "held"
    /\ Ask(FALSE)
    /\ UNCHANGED <<origin, live, wire, queued, leaked, rendering, written, ingress,
                   spilled>>

\* Resume with discard: the stage drops what was typed after the suffix.
Reply ==
    /\ wire = "held"
    /\ (Weak = "replyFirst" \/ keys = "bar")
    /\ wire' = "work" /\ queued' = FALSE
    /\ leaked' = (leaked \/ (Weak = "replayTail" /\ queued))
    /\ UNCHANGED <<phase, origin, live, keys, qid, edits, refused, ver, rendering,
                   written, ingress, holding, latch, effects, seen, fresh, spilled>>

\* One typed key that is not enter. It ends an enter hold and, when the
\* browser reads it, disarms the latch.
Type ==
    /\ \/ /\ keys = "stage" /\ wire = "work"
          /\ leaked' = (leaked \/ phase # "idle")
          /\ UNCHANGED <<queued, edits, ver>>
       \/ /\ keys = "stage" /\ wire = "held"
          /\ queued' = TRUE
          /\ UNCHANGED <<leaked, edits, ver>>
       \/ /\ keys = "bar" /\ phase = "asking"
          /\ edits < MaxEdits /\ ver < MaxVer
          /\ edits' = edits + 1 /\ ver' = ver + 1
          /\ UNCHANGED <<queued, leaked>>
       \/ /\ keys = "list"
          /\ UNCHANGED <<queued, leaked, edits, ver>>
    /\ holding' = FALSE
    /\ latch' = IF keys = "stage" THEN latch ELSE FALSE
    /\ UNCHANGED <<phase, origin, live, keys, wire, qid, refused, rendering, written, ingress,
                   effects, seen, fresh, spilled>>

\* The owner's facts change while asking: a plan, evidence, options.
Change ==
    /\ phase = "asking" /\ edits < MaxEdits /\ ver < MaxVer
    /\ edits' = edits + 1 /\ ver' = ver + 1 /\ refused' \in BOOLEAN
    /\ UNCHANGED <<phase, origin, live, keys, wire, queued, leaked, qid,
                   rendering, written, ingress, holding, latch, effects, seen, fresh,
                   spilled>>

Render ==
    /\ phase = "asking"
    /\ rendering' = <<ver, qid, edits>>
    /\ UNCHANGED <<phase, origin, live, keys, wire, queued, leaked, qid,
                   edits, refused, ver, written, ingress, holding, latch, effects, seen, fresh,
                   spilled>>

Write ==
    /\ rendering # None
    /\ written' = rendering /\ rendering' = None
    /\ UNCHANGED <<phase, origin, live, keys, wire, queued, leaked, qid,
                   edits, refused, ver, ingress, holding, latch, effects, seen, fresh, spilled>>

Release ==
    /\ holding
    /\ holding' = FALSE
    /\ UNCHANGED <<phase, origin, live, keys, wire, queued, leaked, qid,
                   edits, refused, ver, rendering, written, ingress, latch, effects, seen,
                   fresh, spilled>>

\* No enter for the quiet interval.
Quiet ==
    /\ latch /\ (~holding \/ Weak = "slowRepeat")
    /\ latch' = FALSE
    /\ UNCHANGED <<phase, origin, live, keys, wire, queued, leaked, qid,
                   edits, refused, ver, rendering, written, ingress, holding, effects, seen,
                   fresh, spilled>>

\* The stage visit retires: small window, pane death, close, a page opening.
RetireVisit ==
    /\ live
    /\ live' = FALSE /\ wire' = "work" /\ queued' = FALSE
    /\ IF phase = "chord"
         THEN phase' = "idle" /\ keys' = "list"
         ELSE /\ keys' = IF keys = "stage" THEN "list" ELSE keys
              /\ UNCHANGED phase
    /\ UNCHANGED <<origin, leaked, qid, edits, refused, ver, rendering, written, ingress,
                   holding, latch, effects, seen, fresh, spilled>>

\* The tty stamps an enter before the event loop sees it. Write and Type
\* may intervene. One waiting enter is enough to exercise that boundary.
ReadEnter ==
    /\ ingress = None /\ keys # "stage"
    /\ ingress' = <<written>>
    /\ UNCHANGED <<phase, origin, live, keys, wire, queued, leaked, qid, edits,
                   refused, ver, rendering, written, holding, latch, effects,
                   seen, fresh, spilled>>

ReadFrame == IF ingress = None THEN None ELSE ingress[1]
Current(frame) == IF frame = None THEN FALSE ELSE frame[1] = ver

IgnoredEnter ==
    /\ phase = "asking" /\ keys = "bar" /\ ingress # None
    /\ (~Current(ReadFrame) \/ refused \/ latch)
    /\ ingress' = None
    /\ holding' = TRUE
    /\ latch' = IF Weak = "ignoreWithoutLatch" THEN latch ELSE TRUE
    /\ UNCHANGED <<phase, origin, live, keys, wire, queued, leaked, qid, edits,
                   refused, ver, rendering, written, effects, seen, fresh, spilled>>

DiscardEnter ==
    /\ phase # "asking" /\ ingress # None
    /\ ingress' = None
    /\ UNCHANGED <<phase, origin, live, keys, wire, queued, leaked, qid, edits,
                   refused, ver, rendering, written, holding, latch, effects,
                   seen, fresh, spilled>>

Granted ==
    /\ ingress # None /\ ~refused
    /\ (Weak = "noLatch" \/ ~latch)
    /\ CASE Weak = "staleGrant"    -> ReadFrame # None
         [] Weak = "renderGrant"   -> Current(rendering) \/ Current(ReadFrame)
         [] Weak = "dispatchGrant" -> Current(written)
         [] OTHER                  -> Current(ReadFrame) /\ Current(written)

\* "held" is autorepeat; "fresh" is a new press, which may itself be held.
\* After a perform the browser keeps the keys; the owner moves them when
\* the effect settles (close: the list; create: the new session's opening).
Enter(kind) ==
    /\ phase = "asking" /\ keys = "bar" /\ Granted
    /\ IF kind = "held" THEN holding ELSE ~holding
    /\ (origin = "list" \/ wire = "work")
    /\ effects' = effects + 1 /\ ingress' = None
    /\ seen' = (ReadFrame # None /\ ReadFrame[2] = qid /\ ReadFrame[3] = edits)
    /\ fresh' = (kind = "fresh")
    /\ latch' = TRUE
    /\ holding' \in IF kind = "held" THEN {TRUE} ELSE BOOLEAN
    /\ IF Weak = "lateRetire"
         THEN UNCHANGED <<phase, keys>>
         ELSE /\ phase' = "idle"
              /\ keys' = IF Weak = "returnOnPerform" /\ origin = "stage" /\ live
                           THEN "stage" ELSE "list"
    /\ UNCHANGED <<origin, live, wire, queued, leaked, qid, edits, refused, ver,
                   rendering, written, spilled>>

\* An autorepeated enter while no question holds the keys.
StrayEnter ==
    /\ phase = "idle" /\ holding
    /\ \/ /\ keys = "stage"
          /\ spilled' = TRUE
       \/ /\ keys = "list"
          /\ spilled' = (spilled \/ ~latch \/ Weak = "noLatch")
    /\ UNCHANGED <<phase, origin, live, keys, wire, queued, leaked, qid,
                   edits, refused, ver, rendering, written, ingress, holding, latch, effects,
                   seen, fresh>>

\* esc, focus loss, subject loss, a place opening, f2. esc ends a hold.
Cancel ==
    /\ phase = "asking"
    /\ (origin = "list" \/ wire = "work")
    /\ CancelHome
    /\ holding' = FALSE /\ latch' = FALSE
    /\ UNCHANGED <<origin, live, wire, queued, leaked, qid, edits, refused, ver,
                   rendering, written, ingress, effects, seen, fresh, spilled>>

Next ==
    \/ Visit \/ EnterStage \/ OpenFromList \/ Chord \/ TakeKeys \/ Reply
    \/ Type \/ Change \/ Render \/ Write \/ Release \/ Quiet \/ RetireVisit
    \/ ReadEnter \/ IgnoredEnter \/ DiscardEnter \/ StrayEnter \/ Cancel
    \/ \E kind \in {"held", "fresh"} : Enter(kind)

Spec == Init /\ [][Next]_vars

Frame == {None} \cup ((0..MaxVer) \X (0..MaxQ) \X (0..MaxEdits))

TypeOK ==
    /\ phase \in {"idle", "chord", "asking"}
    /\ origin \in {"list", "stage"}
    /\ keys \in {"list", "stage", "bar"}
    /\ wire \in {"work", "held"}
    /\ {live, queued, leaked, refused, holding, latch, seen, fresh, spilled}
           \subseteq BOOLEAN
    /\ qid \in 0..MaxQ /\ edits \in 0..MaxEdits /\ ver \in 0..MaxVer
    /\ rendering \in Frame /\ written \in Frame
    /\ ingress \in {None} \cup {<<f>> : f \in Frame}
    /\ effects \in Nat

AffirmSeen == seen
FreshOnly == fresh
AtMostOnce == effects <= 1
NoLeak == ~leaked
NoSpill == ~spilled
KeysOwned == phase = "asking" => keys = "bar"
KeysLive == keys = "stage" => live

\* Witnesses, expected to fail: a stage chord question can perform, and a
\* list question can perform beside a live stage.
NoStagePerform == ~(origin = "stage" /\ effects = 1 /\ phase = "idle")
NoBesidePerform == ~(origin = "list" /\ live /\ effects = 1 /\ phase = "idle")
=============================================================================
