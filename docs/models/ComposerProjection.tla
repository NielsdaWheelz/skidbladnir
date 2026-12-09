------------------------- MODULE ComposerProjection -------------------------
(* Ready fast samples, full pages and editor receipts share a worker sequence.
   The receipt settles its edit independently of editor observation. *)
EXTENDS Naturals

CONSTANTS Bindings, First, MaxSeq, MaxFence, OrderedPage, ExactScope, FenceReplies, FailureBase, KeepEditor

VARIABLES binding, stamp, written, fence, wire, controls, editor, transcript, expected
vars == <<binding, stamp, written, fence, wire, controls, editor, transcript, expected>>
Paths == {"fast", "page", "edit"}
Roots == {"idle", "running"}
Revisions == 0..2
Sequences == 0..MaxSeq
Fences == 0..MaxFence
Control == [scope : Bindings, epochFence : Fences, seq : Sequences, root : Roots, ready : BOOLEAN]
Editor == [seq : Sequences, revision : Revisions, claimed : BOOLEAN]
Wire == [scope : Bindings, epochFence : Fences, base : Sequences, seq : Sequences,
         root : Roots, editor : Editor, phase : {"empty", "requested", "ready", "failed"}]
EmptyEditor == [seq |-> 0, revision |-> 0, claimed |-> FALSE]
InitialEditor == [EmptyEditor EXCEPT !.seq = 1]
Empty == [scope |-> First, epochFence |-> 0, base |-> 0, seq |-> 0,
          root |-> "idle", editor |-> EmptyEditor, phase |-> "empty"]
Baseline(b) == [scope |-> b, epochFence |-> 0, seq |-> 1, root |-> "idle", ready |-> TRUE]

Init == /\ binding = First /\ stamp = 1 /\ written = 0 /\ fence = 0
        /\ wire = [p \in Paths |-> Empty]
        /\ controls = Baseline(First) /\ editor = InitialEditor /\ transcript = 1
        /\ expected = [controls |-> Baseline(First), editor |-> InitialEditor]

(* The first exact full page authenticates a new writer. Old physical
   responses may still arrive, but cannot keep their authority. *)
Bind(b) == /\ binding = First /\ b # First
           /\ binding' = b /\ stamp' = 1 /\ written' = 0 /\ fence' = 0
           /\ controls' = Baseline(b) /\ editor' = InitialEditor /\ transcript' = 1
           /\ expected' = [controls |-> Baseline(b), editor |-> InitialEditor]
           /\ UNCHANGED wire

Request(p) ==
    /\ wire[p].phase = "empty"
    /\ wire' = [wire EXCEPT ![p] =
        [Empty EXCEPT !.scope = binding, !.epochFence = fence, !.base = controls.seq, !.phase = "requested"]]
    /\ UNCHANGED <<binding, stamp, written, fence, controls, editor, transcript, expected>>

(* A send can gain or lose custody without changing the revision. *)
Sample(p, r, revision, claimed) ==
    /\ wire[p].phase = "requested" /\ wire[p].scope = binding /\ stamp < MaxSeq
    /\ revision >= written /\ (p = "edit" => r = "idle")
    /\ stamp' = stamp + 1 /\ written' = revision
    /\ wire' = [wire EXCEPT ![p].phase = "ready", ![p].seq = stamp', ![p].root = r,
                 ![p].editor = [seq |-> stamp', revision |-> revision, claimed |-> claimed]]
    /\ UNCHANGED <<binding, fence, controls, editor, transcript, expected>>

Fail(p) ==
    /\ p # "edit" /\ wire[p].phase = "requested"
    /\ wire' = [wire EXCEPT ![p].phase = "failed"]
    /\ UNCHANGED <<binding, stamp, written, fence, controls, editor, transcript, expected>>

(* Crossing the interactive latency budget changes no observed authority. *)
Timeout == /\ wire["fast"].phase = "requested"
           /\ wire' = [wire EXCEPT !["fast"] = Empty]
           /\ UNCHANGED <<binding, stamp, written, fence, controls, editor, transcript, expected>>

Greatest(a,b) == IF a >= b THEN a ELSE b
Newest(a,b) == IF a.seq >= b.seq THEN a ELSE b

Apply(p) ==
    LET msg == wire[p]
        exact == msg.scope = binding /\ msg.epochFence = fence
        accepts == p # "edit" /\ msg.phase = "ready" /\ (~ExactScope \/ msg.scope = binding)
                   /\ (~FenceReplies \/ msg.epochFence = fence)
                   /\ (msg.seq > controls.seq \/ (~OrderedPage /\ p = "page"))
        correct == p # "edit" /\ msg.phase = "ready" /\ exact /\ msg.seq > expected.controls.seq
        receipt == p = "edit" /\ msg.phase = "ready" /\ msg.scope = binding
        failure == msg.phase = "failed" /\ exact /\ fence < MaxFence
        revokes == failure /\ controls.ready /\ (~FailureBase \/ msg.base = controls.seq)
        correctRevocation == failure /\ expected.controls.ready /\ msg.base = expected.controls.seq
        observed == [scope |-> msg.scope, epochFence |-> msg.epochFence, seq |-> msg.seq,
                     root |-> msg.root, ready |-> TRUE]
    IN
    /\ msg.phase \in {"ready", "failed"}
    /\ wire' = [wire EXCEPT ![p] = Empty]
    /\ fence' = IF revokes THEN fence + 1 ELSE fence
    /\ controls' = IF accepts THEN observed
                     ELSE IF revokes THEN [controls EXCEPT !.ready = FALSE] ELSE controls
    /\ editor' = IF ~(accepts \/ receipt) THEN editor
                 ELSE IF KeepEditor THEN Newest(editor,msg.editor)
                 ELSE IF editor.revision > msg.editor.revision THEN editor ELSE msg.editor
    /\ transcript' = IF p = "page" /\ msg.phase = "ready" /\ msg.scope = binding
                      THEN Greatest(transcript,msg.seq) ELSE transcript
    /\ expected' = [controls |-> IF correct THEN observed
                                 ELSE IF correctRevocation THEN [expected.controls EXCEPT !.ready = FALSE]
                                 ELSE expected.controls,
                     editor |-> IF correct \/ receipt THEN Newest(expected.editor,msg.editor) ELSE expected.editor]
    /\ UNCHANGED <<binding, stamp, written>>

Close == /\ controls.ready /\ fence < MaxFence
         /\ fence' = fence + 1
         /\ controls' = [controls EXCEPT !.ready = FALSE]
         /\ expected' = [expected EXCEPT !.controls.ready = FALSE]
         /\ UNCHANGED <<binding, stamp, written, wire, editor, transcript>>

Next == Close \/ Timeout \/ (\E b \in Bindings : Bind(b)) \/
        (\E p \in Paths : Request(p) \/ Fail(p) \/ Apply(p) \/
                           (\E r \in Roots, revision \in Revisions, claimed \in BOOLEAN : Sample(p,r,revision,claimed)))

Spec == Init /\ [][Next]_vars
TypeOK == /\ binding \in Bindings /\ stamp \in Sequences /\ written \in Revisions /\ fence \in Fences
          /\ wire \in [Paths -> Wire] /\ controls \in Control /\ editor \in Editor
          /\ transcript \in Sequences /\ expected \in [controls : Control, editor : Editor]
ExactAuthority == controls.ready => controls.scope = binding /\ controls.epochFence = fence
NoRewind == controls = expected.controls
EditorOrder == editor.seq = expected.editor.seq
EditorFloor == editor.revision = expected.editor.revision
EditorCustody == editor.claimed = expected.editor.claimed
=============================================================================
