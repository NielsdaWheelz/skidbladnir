------------------------- MODULE ComposerProjection -------------------------
(* Ready fast samples and full pages share a worker sequence. A closed or
   failed exact read revokes that authority without revoking the transcript. *)
EXTENDS Naturals

CONSTANTS Bindings, First, MaxSeq, MaxFence, OrderedPage, ExactScope, FenceReplies, FailureBase, KeepEditor

VARIABLES binding, stamp, fence, wire, controls, editor, transcript, expected
vars == <<binding, stamp, fence, wire, controls, editor, transcript, expected>>
Paths == {"fast", "page"}
Roots == {"idle", "running"}
Editors == 0..2
Sequences == 0..MaxSeq
Fences == 0..MaxFence
Control == [scope : Bindings, epochFence : Fences, seq : Sequences, root : Roots, ready : BOOLEAN]
Wire == [scope : Bindings, epochFence : Fences, base : Sequences, seq : Sequences,
         root : Roots, editor : Editors, phase : {"empty", "requested", "ready", "failed"}]
Empty == [scope |-> First, epochFence |-> 0, base |-> 0, seq |-> 0,
          root |-> "idle", editor |-> 0, phase |-> "empty"]
Baseline(b) == [scope |-> b, epochFence |-> 0, seq |-> 1, root |-> "idle", ready |-> TRUE]

Init == /\ binding = First /\ stamp = 1 /\ fence = 0
        /\ wire = [p \in Paths |-> Empty]
        /\ controls = Baseline(First) /\ editor = 0 /\ transcript = 1
        /\ expected = [controls |-> Baseline(First), editor |-> 0]

(* The first exact full page authenticates a new writer. Old physical
   responses may still arrive, but cannot keep their authority. *)
Bind(b) == /\ binding = First /\ b # First
           /\ binding' = b /\ stamp' = 1 /\ fence' = 0
           /\ controls' = Baseline(b) /\ editor' = 0 /\ transcript' = 1
           /\ expected' = [controls |-> Baseline(b), editor |-> 0]
           /\ UNCHANGED wire

Request(p) ==
    /\ wire[p].phase = "empty"
    /\ wire' = [wire EXCEPT ![p] =
        [Empty EXCEPT !.scope = binding, !.epochFence = fence, !.base = controls.seq, !.phase = "requested"]]
    /\ UNCHANGED <<binding, stamp, fence, controls, editor, transcript, expected>>

Sample(p, r, e) ==
    /\ wire[p].phase = "requested" /\ wire[p].scope = binding /\ stamp < MaxSeq
    /\ stamp' = stamp + 1
    /\ wire' = [wire EXCEPT ![p].phase = "ready", ![p].seq = stamp', ![p].root = r, ![p].editor = e]
    /\ UNCHANGED <<binding, fence, controls, editor, transcript, expected>>

Fail(p) ==
    /\ wire[p].phase = "requested"
    /\ wire' = [wire EXCEPT ![p].phase = "failed"]
    /\ UNCHANGED <<binding, stamp, fence, controls, editor, transcript, expected>>

Greatest(a,b) == IF a >= b THEN a ELSE b

Apply(p) ==
    LET msg == wire[p]
        exact == msg.scope = binding /\ msg.epochFence = fence
        accepts == msg.phase = "ready" /\ (~ExactScope \/ msg.scope = binding)
                   /\ (~FenceReplies \/ msg.epochFence = fence)
                   /\ (msg.seq > controls.seq \/ (~OrderedPage /\ p = "page"))
        correct == msg.phase = "ready" /\ exact /\ msg.seq > expected.controls.seq
        failure == msg.phase = "failed" /\ exact /\ fence < MaxFence
        revokes == failure /\ (~FailureBase \/ msg.base = controls.seq)
        correctRevocation == failure /\ msg.base = expected.controls.seq
        observed == [scope |-> msg.scope, epochFence |-> msg.epochFence, seq |-> msg.seq,
                     root |-> msg.root, ready |-> TRUE]
    IN
    /\ msg.phase \in {"ready", "failed"}
    /\ wire' = [wire EXCEPT ![p] = Empty]
    /\ fence' = IF revokes THEN fence + 1 ELSE fence
    /\ controls' = IF accepts THEN observed
                     ELSE IF revokes THEN [controls EXCEPT !.ready = FALSE] ELSE controls
    /\ editor' = IF accepts THEN (IF KeepEditor THEN Greatest(editor,msg.editor) ELSE msg.editor) ELSE editor
    /\ transcript' = IF p = "page" /\ msg.phase = "ready" /\ msg.scope = binding
                      THEN Greatest(transcript,msg.seq) ELSE transcript
    /\ expected' = IF correct THEN [controls |-> observed, editor |-> Greatest(expected.editor,msg.editor)]
                     ELSE IF correctRevocation THEN [expected EXCEPT !.controls.ready = FALSE] ELSE expected
    /\ UNCHANGED <<binding, stamp>>

(* A local editor acknowledgement may already have advanced the revision of
   an older sampled page. The sample must not roll that authority back. *)
Edited(e) == /\ e > editor
             /\ editor' = e
             /\ expected' = [expected EXCEPT !.editor = Greatest(@, e)]
             /\ UNCHANGED <<binding, stamp, fence, wire, controls, transcript>>

Close == /\ controls.ready /\ fence < MaxFence
         /\ fence' = fence + 1
         /\ controls' = [controls EXCEPT !.ready = FALSE]
         /\ expected' = [expected EXCEPT !.controls.ready = FALSE]
         /\ UNCHANGED <<binding, stamp, wire, editor, transcript>>

Next == Close \/ (\E b \in Bindings : Bind(b)) \/ (\E e \in Editors : Edited(e)) \/
        (\E p \in Paths : Request(p) \/ Fail(p) \/ Apply(p) \/
                           (\E r \in Roots, e \in Editors : Sample(p,r,e)))

Spec == Init /\ [][Next]_vars
TypeOK == /\ binding \in Bindings /\ stamp \in Sequences /\ fence \in Fences
          /\ wire \in [Paths -> Wire] /\ controls \in Control /\ editor \in Editors
          /\ transcript \in Sequences /\ expected \in [controls : Control, editor : Editors]
ExactAuthority == controls.ready => controls.scope = binding /\ controls.epochFence = fence
NoRewind == controls = expected.controls
EditorFloor == editor = expected.editor
=============================================================================
